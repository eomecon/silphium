package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/eomecon/silphium/internal/repomap"
)

const repoUsageText = `silphium repo 用法（只读仓库地图与符号查询）:

  map     [path] [--focus TEXT] [--tokens N] [--format text|json] [--root DIR]
  outline <file> [--tokens N] [--root DIR] [--json]
  symbols <query> [--kind K] [--refs] [--limit N] [--path DIR] [--root DIR] [--json]
  help

说明:
  --root DIR   固定仓库根；不给时根 = 当前目录。
  map 的 path、outline 的 file、symbols 的 --path 默认相对 --root（或当前目录）解析，
  必须落在根内；越界路径会被拒绝。
  等价 MCP 工具: repo_map / repo_outline / repo_search_symbol（silphium mcp repo）。
`

func runRepo(args []string) error {
	if len(args) == 0 {
		_, _ = fmt.Fprint(os.Stderr, repoUsageText)
		return nil
	}
	switch args[0] {
	case "help", "-h", "--help":
		_, _ = fmt.Fprint(os.Stderr, repoUsageText)
		return nil
	case "map":
		return runRepoMap(args[1:])
	case "outline":
		return runRepoOutline(args[1:])
	case "symbols":
		return runRepoSymbols(args[1:])
	default:
		return fmt.Errorf("未知 repo 子命令: %s（可用: map | outline | symbols）", args[0])
	}
}

// splitRepoArgs separates flags (with values or boolean) from positional
// arguments so flags may appear before or after positionals.
func splitRepoArgs(args []string, boolFlags map[string]bool) (flagArgs []string, pos []string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if len(a) < 2 || !strings.HasPrefix(a, "-") {
			pos = append(pos, a)
			continue
		}
		name := strings.TrimLeft(a, "-")
		if eq := strings.IndexByte(name, '='); eq >= 0 {
			flagArgs = append(flagArgs, "-"+name)
			continue
		}
		if boolFlags[name] {
			flagArgs = append(flagArgs, "-"+name)
			continue
		}
		flagArgs = append(flagArgs, "-"+name)
		if i+1 < len(args) {
			i++
			flagArgs = append(flagArgs, args[i])
		}
	}
	return flagArgs, pos
}

func printRepoJSON(v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Println(string(data))
	return err
}

func runRepoMap(args []string) error {
	fs := newFlagSet("repo map")
	root := fs.String("root", "", "仓库根（默认当前目录）")
	focus := fs.String("focus", "", "任务关键词 / 文件名 / 标识符，用于排序加权")
	tokens := fs.Int("tokens", 0, "token 预算（200–8000，默认 1024）")
	format := fs.String("format", "text", "输出格式: text|json")
	help := fs.Bool("help", false, "显示帮助")
	flagArgs, pos := splitRepoArgs(args, map[string]bool{"help": true})
	if err := fs.Parse(flagArgs); err != nil {
		return err
	}
	if *help {
		_, _ = fmt.Fprint(os.Stderr, repoUsageText)
		return nil
	}
	if len(pos) > 1 {
		return fmt.Errorf("用法: silphium repo map [path] [--focus TEXT] [--tokens N] [--format text|json] [--root DIR]")
	}
	if *format != "text" && *format != "json" {
		return fmt.Errorf("--format 只能是 text 或 json（收到 %q）", *format)
	}
	pathArg := ""
	if len(pos) == 1 {
		pathArg = pos[0]
	}
	rootDir, _, target, err := repomap.ResolveRoot(*root, pathArg)
	if err != nil {
		return repoError(err, *root, "repo_map")
	}
	ctx := context.Background()
	res, err := repomap.Build(ctx, repomap.Options{Root: rootDir, Path: target, Focus: *focus, Tokens: *tokens})
	if err != nil {
		return repoError(err, rootDir, "repo_map")
	}
	if *format == "json" {
		return printRepoJSON(res)
	}
	_, err = fmt.Print(res.Map)
	return err
}

func runRepoOutline(args []string) error {
	fs := newFlagSet("repo outline")
	root := fs.String("root", "", "仓库根（默认当前目录）")
	tokens := fs.Int("tokens", 0, "token 预算（200–8000，默认 1024）")
	jsonOut := fs.Bool("json", false, "输出 JSON")
	help := fs.Bool("help", false, "显示帮助")
	flagArgs, pos := splitRepoArgs(args, map[string]bool{"json": true, "help": true})
	if err := fs.Parse(flagArgs); err != nil {
		return err
	}
	if *help {
		_, _ = fmt.Fprint(os.Stderr, repoUsageText)
		return nil
	}
	if len(pos) != 1 {
		return fmt.Errorf("用法: silphium repo outline <file> [--tokens N] [--root DIR] [--json]")
	}
	rootDir, _, target, err := repomap.ResolveRoot(*root, pos[0])
	if err != nil {
		return repoError(err, rootDir, "repo_outline")
	}
	out, err := repomap.OutlineFile(context.Background(), rootDir, target, *tokens)
	if err != nil {
		return repoError(err, rootDir, "repo_outline")
	}
	if *jsonOut {
		return printRepoJSON(out)
	}
	_, err = fmt.Print(out.Text)
	return err
}

func runRepoSymbols(args []string) error {
	fs := newFlagSet("repo symbols")
	root := fs.String("root", "", "仓库根（默认当前目录）")
	kind := fs.String("kind", "", "只保留该种类（function/method/class/interface/type/struct/enum/const/var/module）")
	refs := fs.Bool("refs", false, "附引用位置")
	limit := fs.Int("limit", 0, "最多返回条数（1–100，默认 20）")
	pathFlag := fs.String("path", "", "搜索范围：根或根内子目录")
	jsonOut := fs.Bool("json", false, "输出 JSON")
	help := fs.Bool("help", false, "显示帮助")
	flagArgs, pos := splitRepoArgs(args, map[string]bool{"refs": true, "json": true, "help": true})
	if err := fs.Parse(flagArgs); err != nil {
		return err
	}
	if *help {
		_, _ = fmt.Fprint(os.Stderr, repoUsageText)
		return nil
	}
	if len(pos) != 1 {
		return fmt.Errorf("用法: silphium repo symbols <query> [--kind K] [--refs] [--limit N] [--path DIR] [--root DIR] [--json]")
	}
	if strings.TrimSpace(*pathFlag) != "" {
		// The search scope is relative to the root; reject escapes early.
		if _, _, _, err := repomap.ResolveRoot(*root, *pathFlag); err != nil {
			return repoError(err, *root, "repo_search_symbol")
		}
	}
	rootDir, _, _, err := repomap.ResolveRoot(*root, "")
	if err != nil {
		return repoError(err, *root, "repo_search_symbol")
	}
	res, err := repomap.Search(context.Background(), repomap.SearchOptions{
		Root:        rootDir,
		Scope:       *pathFlag,
		Query:       pos[0],
		Kind:        *kind,
		IncludeRefs: *refs,
		Limit:       *limit,
	})
	if err != nil {
		return repoError(err, rootDir, "repo_search_symbol")
	}
	if *jsonOut {
		return printRepoJSON(res)
	}
	_, err = fmt.Print(res.Text)
	return err
}

// repoError maps package sentinel errors to the shared CLI/MCP wording.
func repoError(err error, root, tool string) error {
	return errors.New(repoErrorText(err, root, tool))
}

// repoErrorText turns a repomap error into the user-facing Chinese message
// (without the leading "错误: ").
func repoErrorText(err error, root, tool string) string {
	switch {
	case errors.Is(err, repomap.ErrOutsideRoot):
		return fmt.Sprintf("路径超出仓库根（root=%s）", root)
	case errors.Is(err, repomap.ErrNoPath):
		msg := err.Error()
		if !strings.Contains(msg, "根是") && root != "" {
			msg += fmt.Sprintf("（根是 %s）", root)
		}
		return msg
	case errors.Is(err, repomap.ErrNotDir):
		if tool == "repo_outline" {
			return "路径不存在或不是文件（根是 " + root + "）"
		}
		return "path 必须是目录；要看单个文件的大纲请调用 repo_outline"
	case errors.Is(err, repomap.ErrNotFile):
		return "path 必须是文件；要看整个目录请调用 repo_map"
	case errors.Is(err, repomap.ErrTimeout):
		return "索引超时（15s）；请用 path 缩小到子目录，或调大范围前先 repo_search_symbol"
	case errors.Is(err, repomap.ErrBadTokens):
		return fmt.Sprintf("tokens 必须是 %d–%d 的整数", repomap.MinTokens, repomap.MaxTokens)
	}
	return err.Error()
}
