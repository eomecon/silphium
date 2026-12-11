// Package cli is the terminal transport. It owns every user-facing line and
// every prompt; core and store never write to stdout.
package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/store"
)

// ErrSchemaMissing means the database is reachable but the schema is not there.
var ErrSchemaMissing = errors.New("schema 未应用，先运行 make schema")

// App wires one store and one core to a terminal.
type App struct {
	Store *store.Store
	Core  core.Core
	In    io.Reader
	Out   io.Writer
}

// Doctor checks connectivity and whether the schema has been applied.
func (a *App) Doctor(ctx context.Context) error {
	cfg := a.Store.Config()
	fmt.Fprintf(a.Out, "地址: %s (ns=%s db=%s)\n", cfg.Endpoint, cfg.Namespace, cfg.Database)

	if err := a.Store.Health(ctx); err != nil {
		return fmt.Errorf("数据库未连通: %w", err)
	}
	fmt.Fprintln(a.Out, "连通性: OK")

	if version, err := a.Store.Version(ctx); err == nil {
		fmt.Fprintf(a.Out, "服务端版本: %s\n", version)
	}

	status, err := a.Store.SchemaStatus(ctx)
	if err != nil {
		return err
	}
	if !status.Ready() {
		if len(status.MissingTables) > 0 {
			fmt.Fprintf(a.Out, "缺少表: %s\n", strings.Join(status.MissingTables, ", "))
		}
		if len(status.MissingAnalyzers) > 0 {
			fmt.Fprintf(a.Out, "缺少 analyzer: %s\n", strings.Join(status.MissingAnalyzers, ", "))
		}
		if len(status.MissingIndexes) > 0 {
			fmt.Fprintf(a.Out, "缺少索引: %s\n", strings.Join(status.MissingIndexes, ", "))
		}
		fmt.Fprintln(a.Out, "schema: 未应用")
		return ErrSchemaMissing
	}

	fmt.Fprintln(a.Out, "schema: 已应用")
	return nil
}

// ChatOptions controls how a chat session starts.
type ChatOptions struct {
	Resume bool
	New    bool
}

// Chat runs the interactive loop until EOF or /exit.
func (a *App) Chat(ctx context.Context, opts ChatOptions) error {
	if opts.Resume && opts.New {
		return errors.New("--resume 和 --new 只能选一个")
	}

	session, resumed, err := a.openSession(ctx, opts)
	if err != nil {
		return err
	}

	if resumed {
		turns, err := a.Store.Turns(ctx, session.ID)
		if err != nil {
			return err
		}
		fmt.Fprintf(a.Out, "续会话 %s，已存 %d 轮，最近几条：\n", session.ID, len(turns))
		for _, turn := range tail(turns, 6) {
			fmt.Fprintf(a.Out, "%s: %s\n", roleLabel(turn.Role), ellipsis(turn.Content, 200))
		}
	} else {
		fmt.Fprintf(a.Out, "新会话 %s\n", session.ID)
	}
	fmt.Fprintln(a.Out, "输入内容回车发送，/exit 退出")

	scanner := bufio.NewScanner(a.In)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	for {
		fmt.Fprint(a.Out, "你> ")
		if !scanner.Scan() {
			fmt.Fprintln(a.Out)
			if err := scanner.Err(); err != nil {
				return fmt.Errorf("读取输入失败: %w", err)
			}
			return nil
		}

		line := strings.TrimSpace(scanner.Text())
		switch line {
		case "":
			continue
		case "/exit", "/quit":
			return nil
		}

		if err := a.turn(ctx, session.ID, line); err != nil {
			fmt.Fprintf(a.Out, "出错: %v\n", err)
		}
	}
}

func (a *App) openSession(ctx context.Context, opts ChatOptions) (store.Session, bool, error) {
	if opts.Resume {
		session, err := a.Store.LatestSession(ctx)
		if errors.Is(err, store.ErrNoSession) {
			session, err = a.Store.CreateSession(ctx, "")
			return session, false, err
		}
		return session, err == nil, err
	}
	session, err := a.Store.CreateSession(ctx, "")
	return session, false, err
}

// turn writes the user turn, streams the core reply, and writes it back.
func (a *App) turn(ctx context.Context, sessionID, text string) error {
	if _, err := a.Store.AppendTurn(ctx, sessionID, "user", text); err != nil {
		return err
	}

	history, err := a.Store.RecentTurns(ctx, sessionID, 20)
	if err != nil {
		return err
	}
	if len(history) > 0 {
		// The newest turn is the user line just written; it travels as Text.
		history = history[:len(history)-1]
	}

	in := core.Input{
		SessionID: sessionID,
		Text:      text,
		History:   messages(history),
	}
	events, err := a.Core.Run(ctx, in)
	if err != nil {
		return err
	}

	var (
		reply  strings.Builder
		failed bool
	)
	for ev := range events {
		switch ev.Type {
		case core.EventTextDelta:
			reply.WriteString(ev.Text)
			fmt.Fprint(a.Out, ev.Text)
		case core.EventError:
			failed = true
			fmt.Fprintf(a.Out, "\n[错误事件] %v\n", ev.Err)
		case core.EventRunEnd:
			if ev.State != core.RunDone && ev.State != core.RunAborted {
				failed = true
			}
		}
	}
	fmt.Fprintln(a.Out)

	if reply.Len() == 0 {
		return errors.New("core 没有返回任何内容")
	}
	if failed {
		return errors.New("run 没有正常结束，回复未落库")
	}

	_, err = a.Store.AppendTurn(ctx, sessionID, "assistant", reply.String())
	return err
}

func messages(turns []store.Turn) []core.Message {
	out := make([]core.Message, 0, len(turns))
	for _, turn := range turns {
		out = append(out, core.Message{Role: turn.Role, Content: turn.Content})
	}
	return out
}

func tail(turns []store.Turn, n int) []store.Turn {
	if len(turns) <= n {
		return turns
	}
	return turns[len(turns)-n:]
}

func roleLabel(role string) string {
	switch role {
	case "user":
		return "你"
	case "assistant":
		return "silphium"
	default:
		return role
	}
}

func ellipsis(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n]) + "…"
}
