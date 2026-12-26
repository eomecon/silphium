// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package agent

import (
	"strings"

	allowedext "github.com/eomecon/silphium/internal/ocr/config/allowlist"
	"github.com/eomecon/silphium/internal/ocr/model"
)

// fileDecision is one changed file's pre-dispatch outcome: the diff and the
// reason it was excluded (ExcludeNone when it is selected for review).
type fileDecision struct {
	Diff   model.Diff
	Reason ExcludeReason
}

// selected reports whether the file enters the selected review set.
func (d fileDecision) selected() bool { return d.Reason == ExcludeNone }

// selectFiles returns one decision per diff in input order.
func selectFiles(diffs []model.Diff, args Args) []fileDecision {
	decisions := make([]fileDecision, 0, len(diffs))
	for _, d := range diffs {
		dec := fileDecision{Diff: d, Reason: whyExcluded(d, args)}
		if dec.Reason == ExcludeNone && d.IsDeleted {
			dec.Reason = ExcludeDeleted
		}
		decisions = append(decisions, dec)
	}
	return decisions
}

func whyExcluded(d model.Diff, args Args) ExcludeReason {
	if snapshot := args.WorkspaceSnapshot; snapshot != nil && snapshot.Omitted[d.NewPath] {
		return model.ExcludeSnapshotSize
	}
	return staticExclusion(d, args)
}

func staticExclusion(d model.Diff, args Args) ExcludeReason {
	if d.IsBinary {
		return ExcludeBinary
	}

	path := effectivePath(d)
	f := args.FileFilter

	// Ahead of both user rules: no include glob can admit a credential path,
	// and no user exclude can claim it under a different reason.
	if allowedext.IsSecretPath(d.OldPath) || allowedext.IsSecretPath(d.NewPath) {
		return ExcludeSecret
	}

	if f != nil && f.IsUserExcluded(path) {
		return ExcludeUserRule
	}

	if f != nil && f.HasInclude() && f.IsUserIncluded(path) {
		return ExcludeNone
	}

	ext := extFromPath(path)
	if ext != "" && !allowedext.IsAllowedExt(ext) {
		return ExcludeExtension
	}

	if allowedext.IsExcludedPath(path) {
		return ExcludeDefaultPath
	}

	return ExcludeNone
}

func extFromPath(path string) string {
	basename := path
	if idx := strings.LastIndex(path, "/"); idx >= 0 {
		basename = path[idx+1:]
	}
	dot := strings.LastIndex(basename, ".")
	if dot <= 0 {
		return ""
	}
	return strings.ToLower(basename[dot:])
}
