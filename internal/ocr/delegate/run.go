// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package delegate

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"unicode"

	"github.com/eomecon/silphium/internal/ocr/agent"
	"github.com/eomecon/silphium/internal/ocr/config/rules"
	"github.com/eomecon/silphium/internal/ocr/diff"
	"github.com/eomecon/silphium/internal/ocr/gitcmd"
	"github.com/eomecon/silphium/internal/ocr/pathutil"
)

// Streams carries the process I/O used by a delegate invocation.
type Streams struct {
	In  io.Reader
	Out io.Writer
	Err io.Writer
}

type delegateOptions struct {
	repoDir        string
	from           string
	to             string
	commit         string
	excludes       string
	rulePath       string
	background     string
	backgroundFile string
	maxGitProcs    int
	format         string
}

const delegateUsage = `用法:
  silphium tool ocr delegate preview [flags]
  silphium tool ocr delegate rule [flags] <path...>

子命令:
  preview    预览可审查文件与 diff 边界（不调用模型）
  rule       按规则内容分组输出指定路径的审查规则

参数:
  --repo <dir>                    仓库目录（默认当前目录）
  --from <ref>                    范围审查的基准 ref
  --to <ref>                      范围审查的目标 ref（仅指定 --from 时默认 HEAD）
  -c, --commit <ref>              审查指定 commit
  --exclude <patterns>            逗号分隔的排除 glob
  --rule <path>                   自定义规则 JSON 文件
  -b, --background <text>         审查背景文本
  -B, --background-file <path>    从文件读取审查背景（最大 1 MiB）
  --max-git-procs <n>             最大并发 git 子进程数（默认 16）
  -f, --format <fmt>              输出格式：text 或 json（默认 text）
`

const delegateSchemaVersion = "1"

var errHelp = errors.New("help requested")

// Run executes the OCR delegate command in-process.
func Run(ctx context.Context, args []string, streams Streams) error {
	if streams.Out == nil {
		streams.Out = os.Stdout
	}
	if streams.Err == nil {
		streams.Err = os.Stderr
	}
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		_, _ = io.WriteString(streams.Out, delegateUsage)
		return nil
	}
	switch args[0] {
	case "delegate", "d":
		return runDelegate(ctx, args[1:], streams)
	default:
		return fmt.Errorf("unknown command %q for \"ocr\"", args[0])
	}
}

func runDelegate(ctx context.Context, args []string, streams Streams) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		_, _ = io.WriteString(streams.Out, delegateUsage)
		return nil
	}
	switch args[0] {
	case "preview":
		opts := defaultDelegateOptions()
		positional, err := parseDelegateFlags(&opts, args[1:], false)
		if errors.Is(err, errHelp) {
			_, _ = io.WriteString(streams.Out, delegateUsage)
			return nil
		}
		if err != nil {
			return err
		}
		if len(positional) != 0 {
			return fmt.Errorf("preview does not accept positional arguments")
		}
		if err := validateDelegateOptions(&opts); err != nil {
			return err
		}
		return executeDelegatePreview(ctx, opts, streams)
	case "rule":
		opts := defaultDelegateOptions()
		paths, err := parseDelegateFlags(&opts, args[1:], true)
		if errors.Is(err, errHelp) {
			_, _ = io.WriteString(streams.Out, delegateUsage)
			return nil
		}
		if err != nil {
			return err
		}
		if len(paths) < 1 {
			return fmt.Errorf("rule requires at least 1 argument(s)")
		}
		if err := validateDelegateOptions(&opts); err != nil {
			return err
		}
		return executeDelegateRule(ctx, opts, paths, streams)
	default:
		return fmt.Errorf("unknown command %q for \"ocr delegate\"", args[0])
	}
}

func defaultDelegateOptions() delegateOptions {
	return delegateOptions{maxGitProcs: 16, format: "text"}
}

func parseDelegateFlags(opts *delegateOptions, args []string, allowPositional bool) ([]string, error) {
	fs := flag.NewFlagSet("delegate", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&opts.repoDir, "repo", opts.repoDir, "")
	fs.StringVar(&opts.from, "from", opts.from, "")
	fs.StringVar(&opts.to, "to", opts.to, "")
	fs.StringVar(&opts.commit, "commit", opts.commit, "")
	fs.StringVar(&opts.excludes, "exclude", opts.excludes, "")
	fs.StringVar(&opts.rulePath, "rule", opts.rulePath, "")
	fs.StringVar(&opts.background, "background", opts.background, "")
	fs.StringVar(&opts.backgroundFile, "background-file", opts.backgroundFile, "")
	fs.IntVar(&opts.maxGitProcs, "max-git-procs", opts.maxGitProcs, "")
	fs.StringVar(&opts.format, "format", opts.format, "")
	shorthands := map[string]string{
		"c": "commit",
		"b": "background",
		"B": "background-file",
		"f": "format",
	}

	var positional []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if arg == "-h" || arg == "--help" {
			return nil, errHelp
		}
		if len(arg) < 2 || arg[0] != '-' {
			if !allowPositional {
				return nil, fmt.Errorf("unexpected argument %q", arg)
			}
			positional = append(positional, arg)
			continue
		}

		var name, value string
		hasValue := false
		if strings.HasPrefix(arg, "--") {
			name, value, hasValue = strings.Cut(arg[2:], "=")
			if fs.Lookup(name) == nil {
				return nil, fmt.Errorf("flag provided but not defined: -%s", name)
			}
		} else {
			short := arg[1:2]
			mapped, ok := shorthands[short]
			if !ok {
				return nil, fmt.Errorf("flag provided but not defined: -%s", short)
			}
			name = mapped
			rest := arg[2:]
			if strings.HasPrefix(rest, "=") {
				value, hasValue = rest[1:], true
			} else if rest != "" {
				value, hasValue = rest, true
			}
		}

		f := fs.Lookup(name)
		if !hasValue {
			if boolFlag, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && boolFlag.IsBoolFlag() {
				value = "true"
			} else {
				if i+1 >= len(args) {
					return nil, fmt.Errorf("flag needs an argument: -%s", name)
				}
				i++
				value = args[i]
			}
		}
		if err := fs.Set(name, value); err != nil {
			return nil, fmt.Errorf("invalid value %q for flag -%s: %v", value, name, err)
		}
	}
	return positional, nil
}

func normalizeDiffTarget(from, to, commit string) string {
	if from != "" && to == "" && commit == "" {
		return "HEAD"
	}
	return to
}

func validateDiffMode(from, to, commit string) error {
	modeCount := 0
	if from != "" || to != "" {
		modeCount++
	}
	if commit != "" {
		modeCount++
	}
	if modeCount > 1 {
		return fmt.Errorf("only one review mode allowed (--from/--to or --commit)")
	}
	if from != "" && to == "" {
		return fmt.Errorf("--to is required when --from is specified")
	}
	if to != "" && from == "" {
		return fmt.Errorf("--from is required when --to is specified")
	}
	return nil
}

func validateDelegateOptions(opts *delegateOptions) error {
	opts.to = normalizeDiffTarget(opts.from, opts.to, opts.commit)
	if err := validateDiffMode(opts.from, opts.to, opts.commit); err != nil {
		return err
	}
	if opts.format != "text" && opts.format != "json" {
		return fmt.Errorf("invalid --format value %q: must be 'text' or 'json'", opts.format)
	}
	return nil
}

type delegateContext struct {
	repoDir    string
	resolver   rules.LoadedResolver
	fileFilter *rules.FileFilter
	runner     *gitcmd.Runner
	opts       delegateOptions
}

func loadDelegateContext(ctx context.Context, opts delegateOptions, streams Streams) (*delegateContext, error) {
	contentRef := ""
	switch {
	case opts.commit != "":
		contentRef = opts.commit
	case opts.from != "" && opts.to != "":
		contentRef = opts.to
	}

	repoDir, _, err := resolveWorkingDir(opts.repoDir, true)
	if err != nil {
		return nil, err
	}
	runner := gitcmd.New(opts.maxGitProcs)
	resolver, fileFilter, err := rules.NewResolver(repoDir, opts.rulePath, rules.ResolverOptions{
		Ref:    contentRef,
		Runner: runner,
	})
	if err != nil {
		return nil, fmt.Errorf("load rules: %w", err)
	}

	excludes := splitPaths(opts.excludes)
	if len(excludes) > 0 {
		pathutil.WarnPatternBackslashes(streams.Err, runtime.GOOS, "--exclude", excludes)
		if fileFilter == nil {
			fileFilter = &rules.FileFilter{}
		}
		fileFilter.Exclude = append(fileFilter.Exclude, excludes...)
	}

	if err := validateReviewRefs(ctx, repoDir, opts, runner); err != nil {
		return nil, err
	}
	background, err := resolveBackground(ctx, repoDir, opts.background, opts.backgroundFile, opts.commit, runner, streams.Err)
	if err != nil {
		return nil, err
	}
	opts.background = background

	return &delegateContext{
		repoDir:    repoDir,
		resolver:   resolver,
		fileFilter: fileFilter,
		runner:     runner,
		opts:       opts,
	}, nil
}

func (dc *delegateContext) reviewMode() string {
	switch {
	case dc.opts.commit != "":
		return "commit"
	case dc.opts.from != "" && dc.opts.to != "":
		return "range"
	default:
		return "workspace"
	}
}

func (dc *delegateContext) preview(ctx context.Context) (preview *agent.DiffPreview, retErr error) {
	args := agent.Args{
		RepoDir:    dc.repoDir,
		From:       dc.opts.from,
		To:         dc.opts.to,
		Commit:     dc.opts.commit,
		FileFilter: dc.fileFilter,
		GitRunner:  dc.runner,
	}
	if dc.reviewMode() == "workspace" {
		base, err := diff.NewWorkspaceProvider(dc.repoDir, dc.runner).ResolveWorkspaceComparison(ctx)
		if err != nil {
			return nil, err
		}
		snapshot, err := diff.CaptureWorkspacePreview(ctx, dc.repoDir, base, dc.runner)
		if err != nil {
			return nil, err
		}
		defer func() {
			retErr = errors.Join(retErr, snapshot.Close())
		}()
		dc.resolver = dc.resolver.WithWorkspaceSnapshot(snapshot.Head, snapshot.Runner)
		args.WorkspaceSnapshot = snapshot
		args.SealedInput = &base
	} else {
		resolution, err := agent.ResolveComparisonInput(ctx, args)
		if err != nil {
			return nil, err
		}
		args.SealedInput = resolution
	}
	return agent.Preview(ctx, args)
}

func (dc *delegateContext) mergeBase(ctx context.Context) string {
	if dc.opts.from == "" || dc.opts.to == "" {
		return ""
	}
	provider := diff.NewProvider(dc.repoDir, dc.opts.from, dc.opts.to, dc.runner)
	return provider.MergeBase(ctx)
}

type delegatePreviewFileJSON struct {
	Path          string `json:"path"`
	Status        string `json:"status"`
	Insertions    int64  `json:"insertions"`
	Deletions     int64  `json:"deletions"`
	ExcludeReason string `json:"exclude_reason,omitempty"`
}

type delegatePreviewJSON struct {
	SchemaVersion   string                    `json:"schema_version"`
	Mode            string                    `json:"mode"`
	Repository      string                    `json:"repository"`
	From            string                    `json:"from,omitempty"`
	To              string                    `json:"to,omitempty"`
	Commit          string                    `json:"commit,omitempty"`
	MergeBase       string                    `json:"merge_base,omitempty"`
	Background      string                    `json:"background,omitempty"`
	TotalFiles      int                       `json:"total_files"`
	ReviewableCount int                       `json:"reviewable_count"`
	ExcludedCount   int                       `json:"excluded_count"`
	TotalInsertions int64                     `json:"total_insertions"`
	TotalDeletions  int64                     `json:"total_deletions"`
	ReviewableFiles []delegatePreviewFileJSON `json:"reviewable_files"`
	ExcludedFiles   []delegatePreviewFileJSON `json:"excluded_files"`
}

type delegateRuleGroupJSON struct {
	GroupID int      `json:"group_id"`
	Source  string   `json:"source"`
	Pattern string   `json:"pattern"`
	Files   []string `json:"files"`
	Rule    string   `json:"rule"`
}

type delegateRulesJSON struct {
	SchemaVersion string                  `json:"schema_version"`
	Groups        []delegateRuleGroupJSON `json:"groups"`
}

func previewFiles(preview *agent.DiffPreview, reviewable bool) []delegatePreviewFileJSON {
	files := make([]delegatePreviewFileJSON, 0)
	for _, entry := range preview.Entries {
		if entry.WillReview != reviewable {
			continue
		}
		files = append(files, delegatePreviewFileJSON{
			Path:          entry.Path,
			Status:        entry.Status,
			Insertions:    entry.Insertions,
			Deletions:     entry.Deletions,
			ExcludeReason: string(entry.ExcludeReason),
		})
	}
	return files
}

func ruleGroupsJSON(groups []RuleGroup) []delegateRuleGroupJSON {
	out := make([]delegateRuleGroupJSON, 0, len(groups))
	for _, group := range groups {
		files := make([]string, 0, len(group.Files))
		files = append(files, group.Files...)
		out = append(out, delegateRuleGroupJSON{
			GroupID: group.ID,
			Source:  group.Source,
			Pattern: group.Pattern,
			Files:   files,
			Rule:    group.Text,
		})
	}
	return out
}

func writeDelegateJSON(w io.Writer, value any) error {
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)
	return encoder.Encode(value)
}

func executeDelegatePreview(ctx context.Context, opts delegateOptions, streams Streams) error {
	dc, err := loadDelegateContext(ctx, opts, streams)
	if err != nil {
		return err
	}

	preview, err := dc.preview(ctx)
	if err != nil {
		return fmt.Errorf("preview failed: %w", err)
	}
	mergeBase := dc.mergeBase(ctx)
	if opts.format == "json" {
		return writeDelegateJSON(streams.Out, delegatePreviewJSON{
			SchemaVersion:   delegateSchemaVersion,
			Mode:            dc.reviewMode(),
			Repository:      dc.repoDir,
			From:            dc.opts.from,
			To:              dc.opts.to,
			Commit:          dc.opts.commit,
			MergeBase:       mergeBase,
			Background:      dc.opts.background,
			TotalFiles:      preview.TotalFiles,
			ReviewableCount: preview.ReviewableCount,
			ExcludedCount:   preview.ExcludedCount,
			TotalInsertions: preview.TotalInsertions,
			TotalDeletions:  preview.TotalDeletions,
			ReviewableFiles: previewFiles(preview, true),
			ExcludedFiles:   previewFiles(preview, false),
		})
	}

	w := streams.Out
	_, _ = fmt.Fprintf(w, "# Files (%d reviewable / %d total)\n\n", preview.ReviewableCount, preview.TotalFiles)
	_, _ = fmt.Fprintf(w, "- mode: %s\n", dc.reviewMode())
	if dc.opts.from != "" {
		_, _ = fmt.Fprintf(w, "- from: %s\n", dc.opts.from)
	}
	if dc.opts.to != "" {
		_, _ = fmt.Fprintf(w, "- to: %s\n", dc.opts.to)
	}
	if dc.opts.commit != "" {
		_, _ = fmt.Fprintf(w, "- commit: %s\n", dc.opts.commit)
	}
	if mergeBase != "" {
		_, _ = fmt.Fprintf(w, "- merge_base: %s\n", mergeBase)
	}
	if dc.opts.background != "" {
		_, _ = fmt.Fprintf(w, "- background: %s\n", dc.opts.background)
	}
	_, _ = fmt.Fprintf(w, "- total_insertions: %d\n", preview.TotalInsertions)
	_, _ = fmt.Fprintf(w, "- total_deletions: %d\n\n", preview.TotalDeletions)

	for _, entry := range preview.Entries {
		marker := "  "
		if !entry.WillReview {
			marker = "~~"
		}
		_, _ = fmt.Fprintf(w, "%s- `%s` [%s] +%d/-%d", marker, entry.Path, entry.Status, entry.Insertions, entry.Deletions)
		if !entry.WillReview {
			_, _ = fmt.Fprintf(w, " (excluded: %s)", entry.ExcludeReason)
			_, _ = fmt.Fprint(w, "~~")
		}
		_, _ = fmt.Fprintln(w)
	}
	return nil
}

func executeDelegateRule(ctx context.Context, opts delegateOptions, paths []string, streams Streams) error {
	dc, err := loadDelegateContext(ctx, opts, streams)
	if err != nil {
		return err
	}

	groups := GroupRules(dc.resolver, paths)
	if opts.format == "json" {
		return writeDelegateJSON(streams.Out, delegateRulesJSON{
			SchemaVersion: delegateSchemaVersion,
			Groups:        ruleGroupsJSON(groups),
		})
	}
	_, err = io.WriteString(streams.Out, RuleGroupsMarkdown(groups))
	return err
}

func splitPaths(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func validateReviewRefs(ctx context.Context, repoDir string, opts delegateOptions, runner *gitcmd.Runner) error {
	refs := []struct {
		flag string
		ref  string
	}{
		{"--from", opts.from},
		{"--to", opts.to},
		{"--commit", opts.commit},
	}
	for _, item := range refs {
		if item.ref == "" {
			continue
		}
		if strings.HasPrefix(item.ref, "-") {
			return fmt.Errorf("%s value %q is not a valid git ref: refs must not start with '-'", item.flag, item.ref)
		}
		stdout, stderr, err := runner.RunSplit(ctx, repoDir, "rev-parse", "--verify", "--end-of-options", item.ref+"^{commit}")
		if err != nil {
			msg := strings.TrimSpace(stderr)
			if msg == "" {
				msg = strings.TrimSpace(stdout)
			}
			if msg != "" {
				return fmt.Errorf("%s value %q is not a valid commit ref: %s", item.flag, item.ref, msg)
			}
			return fmt.Errorf("%s value %q is not a valid commit ref", item.flag, item.ref)
		}
	}
	return nil
}

func absInputDir(input string) (string, error) {
	if input == "" {
		wd, err := os.Getwd()
		if err != nil {
			return "", fmt.Errorf("get working directory: %w", err)
		}
		input = wd
	}
	absPath, err := filepath.Abs(input)
	if err != nil {
		return "", fmt.Errorf("resolve absolute path: %w", err)
	}
	if _, statErr := os.Stat(absPath); statErr != nil {
		return "", fmt.Errorf("stat %s: %w", absPath, statErr)
	}
	return absPath, nil
}

func probeGitDir(absPath string) (bool, error) {
	cmd := exec.Command("git", "-C", absPath, "rev-parse", "--git-dir")
	cmd.Env = append(cmd.Environ(), "LC_ALL=C")
	out, err := cmd.CombinedOutput()
	if isNoGitRepoProbe(out, err) {
		return false, nil
	}
	if err != nil {
		reason := strings.TrimSpace(string(out))
		if reason == "" {
			reason = err.Error()
		}
		return false, fmt.Errorf("cannot determine whether %s is inside a git repository: %s", absPath, reason)
	}
	return len(out) > 0, nil
}

func isNoGitRepoProbe(out []byte, err error) bool {
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 128 {
		return false
	}
	for line := range strings.SplitSeq(string(out), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if !strings.HasPrefix(line, "fatal: ") {
			continue
		}
		return line == "fatal: not a git repository (or any of the parent directories): .git" ||
			strings.HasPrefix(line, "fatal: not a git repository (or any parent up to mount point ")
	}
	return false
}

func runGitCmdStdout(repoDir string, args ...string) ([]byte, error) {
	fullArgs := append([]string{"-C", repoDir}, args...)
	cmd := exec.Command("git", fullArgs...)
	return cmd.Output()
}

func resolveWorkingDir(input string, requireGit bool) (string, bool, error) {
	absPath, err := absInputDir(input)
	if err != nil {
		return "", false, err
	}
	isGit, err := probeGitDir(absPath)
	if err != nil {
		return "", false, err
	}
	if !isGit {
		if requireGit {
			return "", false, fmt.Errorf("%s is not a git repository", absPath)
		}
		return absPath, false, nil
	}
	if !requireGit {
		return absPath, true, nil
	}
	out, err := runGitCmdStdout(absPath, "rev-parse", "--show-toplevel")
	top := strings.TrimSpace(string(out))
	if err != nil {
		return "", false, fmt.Errorf("resolve repository root: %w", err)
	}
	if top == "" {
		return "", false, fmt.Errorf("resolve repository root: empty git toplevel for %s", absPath)
	}
	return top, true, nil
}

const (
	backgroundSoftLimit    = 2000
	backgroundHardLimit    = 8000
	backgroundOpenTag      = "<ocr_user_background>"
	backgroundCloseTag     = "</ocr_user_background>"
	maxBackgroundFileBytes = 1 << 20
)

var multiNewline = regexp.MustCompile(`\n{3,}`)

func resolveBackground(ctx context.Context, repoDir, inline, backgroundFile, commit string, runner *gitcmd.Runner, errOut io.Writer) (string, error) {
	if backgroundFile != "" {
		path := backgroundFile
		if !filepath.IsAbs(path) {
			path = filepath.Join(repoDir, path)
		}
		fromFile, err := loadBackgroundFile(path, errOut)
		if err != nil {
			return "", err
		}
		if inline != "" {
			_, _ = fmt.Fprintln(errOut,
				"[ocr] both --background and --background-file were provided; "+
					"--background-file takes precedence and --background is ignored")
		}
		return fromFile, nil
	}
	if inline == "" && commit != "" {
		if msg, err := getCommitMessage(ctx, repoDir, commit, runner); err == nil && msg != "" {
			return msg, nil
		}
	}
	return inline, nil
}

func getCommitMessage(ctx context.Context, repoDir, commit string, runner *gitcmd.Runner) (string, error) {
	out, err := runner.Output(ctx, repoDir, "log", "-1", "--no-show-signature", "--format=%B", "--end-of-options", commit)
	if err != nil {
		return "", fmt.Errorf("git log failed: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

func loadBackgroundFile(path string, errOut io.Writer) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("read background file %q: %w", path, err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("background file %q is a directory, not a file", path)
	}
	if info.Size() > maxBackgroundFileBytes {
		return "", fmt.Errorf(
			"background file %q is %d bytes, exceeding the maximum of %d bytes; please provide a smaller file",
			path, info.Size(), maxBackgroundFileBytes,
		)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read background file %q: %w", path, err)
	}

	cleaned := sanitizeMarkdown(string(raw))
	if cleaned == "" {
		return "", fmt.Errorf("background file %q is empty after sanitisation", path)
	}

	if strings.Contains(cleaned, backgroundOpenTag) || strings.Contains(cleaned, backgroundCloseTag) {
		return "", fmt.Errorf(
			"background file %q must not contain the reserved delimiters %q or %q",
			path, backgroundOpenTag, backgroundCloseTag,
		)
	}

	if n := len([]rune(cleaned)); n > backgroundHardLimit {
		return "", fmt.Errorf(
			"background content is %d characters, exceeding the hard limit of %d (aborting)",
			n, backgroundHardLimit,
		)
	} else if n > backgroundSoftLimit {
		_, _ = fmt.Fprintf(errOut,
			"[ocr] --background-file content is %d characters, exceeding the recommended %d (continuing but review quality might be impacted)\n",
			n, backgroundSoftLimit,
		)
	}

	return backgroundOpenTag + "\n" + cleaned + "\n" + backgroundCloseTag, nil
}

func sanitizeMarkdown(s string) string {
	var b strings.Builder
	b.Grow(len(s))

	for _, r := range s {
		switch r {
		case '\n', '\t':
			b.WriteRune(r)
			continue
		case '\r':
			continue
		}
		if isForbiddenChar(r) {
			continue
		}
		b.WriteRune(r)
	}

	collapsed := multiNewline.ReplaceAllString(b.String(), "\n\n")
	return strings.TrimSpace(collapsed)
}

func isForbiddenChar(r rune) bool {
	switch {
	case r <= 0x1F:
		return true
	case r >= 0x7F && r <= 0x9F:
		return true
	}
	switch r {
	case '\u200E', '\u200F', '\u2060', '\u00AD', '\uFEFF':
		return true
	}
	return unicode.Is(unicode.Cf, r)
}
