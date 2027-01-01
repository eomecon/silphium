package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"text/tabwriter"

	"github.com/eomecon/silphium/internal/tool"
)

const toolUsage = `tool 参数:
  list [--json]      列出内置工具
  ocr [参数...]      代码审查工具（delegate preview / rule）
  db [参数...]       数据库查询工具（list / query，按 CMDB database CI）
  help               显示帮助

内置工具直接运行，无需安装外部命令或手动配置。`

type toolRunner struct {
	registry *tool.Registry
	in       io.Reader
	out      io.Writer
	errOut   io.Writer
}

func defaultToolRunner() toolRunner {
	return toolRunner{
		registry: tool.DefaultRegistry(),
		in:       os.Stdin,
		out:      os.Stdout,
		errOut:   os.Stderr,
	}
}

func runTool(args []string) error {
	return defaultToolRunner().run(context.Background(), args)
}

func (r toolRunner) run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		_, _ = fmt.Fprintln(r.errOut, toolUsage)
		return errors.New("缺少 tool 子命令")
	}
	switch args[0] {
	case "list", "ls":
		return r.list(args[1:])
	case "help", "-h", "--help":
		if r.out == nil {
			r.out = os.Stdout
		}
		_, _ = fmt.Fprintln(r.out, toolUsage)
		return nil
	default:
		return r.invoke(ctx, args[0], args[1:])
	}
}

type toolListEntry struct {
	Name    string `json:"name"`
	Summary string `json:"summary"`
	Builtin bool   `json:"builtin"`
}

func (r toolRunner) list(args []string) error {
	if r.out == nil {
		r.out = os.Stdout
	}
	if r.errOut == nil {
		r.errOut = os.Stderr
	}
	fs := flag.NewFlagSet("tool list", flag.ContinueOnError)
	fs.SetOutput(r.errOut)
	asJSON := fs.Bool("json", false, "以 JSON 输出")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("usage: silphium tool list [--json]")
	}

	entries := make([]toolListEntry, 0, len(r.registry.List()))
	for _, spec := range r.registry.List() {
		entries = append(entries, toolListEntry{
			Name:    spec.Name,
			Summary: spec.Summary,
			Builtin: true,
		})
	}

	if *asJSON {
		encoder := json.NewEncoder(r.out)
		encoder.SetIndent("", "  ")
		encoder.SetEscapeHTML(false)
		return encoder.Encode(entries)
	}

	tw := tabwriter.NewWriter(r.out, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "TOOL\tSUMMARY\tSTATUS")
	for _, entry := range entries {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t内置可用\n", entry.Name, oneLine(entry.Summary))
	}
	return tw.Flush()
}

func (r toolRunner) invoke(ctx context.Context, name string, args []string) error {
	spec, ok := r.registry.Get(name)
	if !ok {
		if r.errOut == nil {
			r.errOut = os.Stderr
		}
		_, _ = fmt.Fprintln(r.errOut, toolUsage)
		return fmt.Errorf("未知 tool %q", name)
	}
	return spec.Run(ctx, args, tool.Streams{In: r.in, Out: r.out, Err: r.errOut})
}
