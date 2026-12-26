// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package agent

import (
	"context"
	"fmt"

	"github.com/eomecon/silphium/internal/ocr/config/rules"
	"github.com/eomecon/silphium/internal/ocr/diff"
	"github.com/eomecon/silphium/internal/ocr/gitcmd"
	"github.com/eomecon/silphium/internal/ocr/model"
)

type ExcludeReason = model.ExcludeReason
type DiffPreview = model.Preview
type DiffPreviewEntry = model.PreviewEntry

const (
	ExcludeNone              = model.ExcludeNone
	ExcludeUserRule          = model.ExcludeUserRule
	ExcludeExtension         = model.ExcludeExtension
	ExcludeDefaultPath       = model.ExcludeDefaultPath
	ExcludeSecret            = model.ExcludeSecret
	ExcludeProviderDirectory = model.ExcludeProviderDirectory
	ExcludeGitignore         = model.ExcludeGitignore
	ExcludeDeleted           = model.ExcludeDeleted
	ExcludeBinary            = model.ExcludeBinary
	ExcludeTooLarge          = model.ExcludeTooLarge
	ExcludeSnapshotSize      = model.ExcludeSnapshotSize
)

// Args describes a preview request.
type Args struct {
	RepoDir           string
	From              string
	To                string
	Commit            string
	FileFilter        *rules.FileFilter
	GitRunner         *gitcmd.Runner
	WorkspaceSnapshot *diff.WorkspaceSnapshot
	SealedInput       *diff.InputResolution
}

func resolveCommitHead(ctx context.Context, args Args, ref string) (string, error) {
	head := diff.NewCommitProvider(args.RepoDir, ref, args.GitRunner).ResolveInput(ctx).ResolvedHead
	if head == "" {
		return "", fmt.Errorf("resolve commit %q", ref)
	}
	return head, nil
}

// ResolveComparisonInput turns every moving head ref into an immutable commit
// before loading the diff.
func ResolveComparisonInput(ctx context.Context, args Args) (*diff.InputResolution, error) {
	switch {
	case args.Commit != "":
		resolution, err := diff.NewCommitProvider(args.RepoDir, args.Commit, args.GitRunner).ResolveCommitComparison(ctx)
		if err != nil {
			return nil, err
		}
		return &resolution, nil
	case args.From != "" && args.To != "":
		from, err := resolveCommitHead(ctx, args, args.From)
		if err != nil {
			return nil, err
		}
		head, err := resolveCommitHead(ctx, args, args.To)
		if err != nil {
			return nil, err
		}
		resolved := diff.NewProvider(args.RepoDir, from, head, args.GitRunner).ResolveInput(ctx)
		if resolved.ResolvedBase == "" {
			return nil, fmt.Errorf("resolve merge-base between %q and %q", args.From, args.To)
		}
		return &resolved, nil
	default:
		resolution, err := diff.NewWorkspaceProvider(args.RepoDir, args.GitRunner).ResolveWorkspaceComparison(ctx)
		if err != nil {
			return nil, err
		}
		return &resolution, nil
	}
}

func newDiffProvider(args Args) *diff.Provider {
	from, to, commit := args.From, args.To, args.Commit
	if s := args.SealedInput; s != nil && s.ResolvedHead != "" {
		switch {
		case commit != "":
			commit = s.ResolvedHead
		case s.ResolvedBase != "":
			from, to = s.ResolvedBase, s.ResolvedHead
		}
	}

	switch {
	case commit != "":
		return diff.NewCommitProvider(args.RepoDir, commit, args.GitRunner)
	case from != "" && to != "":
		return diff.NewProvider(args.RepoDir, from, to, args.GitRunner)
	default:
		if args.SealedInput != nil {
			return diff.NewWorkspaceProviderWithBase(args.RepoDir, *args.SealedInput, args.GitRunner)
		}
		return diff.NewWorkspaceProvider(args.RepoDir, args.GitRunner)
	}
}

// Preview loads diffs and applies the same selection the real run applies
// before dispatch, returning structured preview data without dispatching any
// calls.
func Preview(ctx context.Context, args Args) (*DiffPreview, error) {
	if args.Commit != "" && args.SealedInput == nil {
		resolution, err := ResolveComparisonInput(ctx, args)
		if err != nil {
			return nil, err
		}
		args.SealedInput = resolution
	}
	return preview(ctx, args)
}

func preview(ctx context.Context, args Args) (*DiffPreview, error) {
	set, err := loadPreviewDiffs(ctx, args)
	if err != nil {
		return nil, fmt.Errorf("load diffs: %w", err)
	}

	var totalInsertions, totalDeletions int64
	for _, d := range set.Included {
		totalInsertions += d.Insertions
		totalDeletions += d.Deletions
	}

	result := &DiffPreview{
		TotalInsertions: totalInsertions,
		TotalDeletions:  totalDeletions,
		TotalFiles:      len(set.Included) + len(set.Excluded),
		Entries:         make([]DiffPreviewEntry, 0, len(set.Included)+len(set.Excluded)),
	}

	decisions := selectFiles(set.Included, args)
	next := 0
	set.ForEachInOrder(func(d model.Diff, providerReason model.ExcludeReason) {
		if providerReason != model.ExcludeNone {
			result.TotalInsertions += d.Insertions
			result.TotalDeletions += d.Deletions
			result.ExcludedCount++
			result.Entries = append(result.Entries, DiffPreviewEntry{
				Path:          effectivePath(d),
				Insertions:    d.Insertions,
				Deletions:     d.Deletions,
				Status:        diffStatus(d),
				ExcludeReason: providerReason,
			})
			return
		}
		dec := decisions[next]
		next++
		entry := DiffPreviewEntry{
			Path:          effectivePath(dec.Diff),
			Insertions:    dec.Diff.Insertions,
			Deletions:     dec.Diff.Deletions,
			Status:        diffStatus(dec.Diff),
			WillReview:    dec.selected(),
			ExcludeReason: dec.Reason,
		}
		if entry.WillReview {
			result.ReviewableCount++
		} else {
			result.ExcludedCount++
		}
		result.Entries = append(result.Entries, entry)
	})

	return result, nil
}

func loadPreviewDiffs(ctx context.Context, args Args) (diff.DiffSet, error) {
	var set diff.DiffSet
	var err error
	if snapshot := args.WorkspaceSnapshot; snapshot != nil {
		if err := ctx.Err(); err != nil {
			return diff.DiffSet{}, err
		}
		set, err = snapshot.PreviewDiffs(), ctx.Err()
	} else {
		set, err = newDiffProvider(args).GetDiffSet(ctx)
	}
	if err != nil {
		return diff.DiffSet{}, err
	}
	return set, nil
}

func effectivePath(d model.Diff) string {
	if d.NewPath == "/dev/null" {
		return d.OldPath
	}
	return d.NewPath
}

func diffStatus(d model.Diff) string {
	switch {
	case d.IsBinary:
		return "binary"
	case d.IsNew:
		return "added"
	case d.IsDeleted:
		return "deleted"
	case d.IsRenamed:
		return "renamed"
	case d.OldPath != d.NewPath && d.OldPath != "" && d.OldPath != "/dev/null":
		return "renamed"
	default:
		return "modified"
	}
}
