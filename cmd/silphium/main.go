// Command silphium is the single binary: chat and doctor for now.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/store"
	"github.com/eomecon/silphium/internal/transport/cli"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "错误: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		usage()
		return errors.New("缺少子命令")
	}

	switch args[0] {
	case "doctor":
		return runDoctor(args[1:])
	case "chat":
		return runChat(args[1:])
	case "help", "-h", "--help":
		usage()
		return nil
	default:
		usage()
		return fmt.Errorf("未知子命令 %q", args[0])
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `silphium 用法:

  silphium doctor   检查数据库连通性与 schema 是否已应用
  silphium chat     交互式对话

chat 参数:
  --resume   续最近一个会话
  --new      开新会话（默认）
  --echo-delay  每块之间的延迟（如 20ms），用来手工验证中断；接模型后无用

数据库参数（doctor 与 chat 都接受）:
  --endpoint  SurrealDB 地址，默认 ws://127.0.0.1:8000
  --user      用户名，默认 root
  --pass      密码，默认 root
  --ns        namespace，默认 silphium
  --db        database，默认 main

也可以用环境变量 SILPHIUM_ENDPOINT / SILPHIUM_USER / SILPHIUM_PASS /
SILPHIUM_NAMESPACE / SILPHIUM_DATABASE 覆盖默认值。
`)
}

// dbFlags holds the connection flags shared by every subcommand.
type dbFlags struct {
	endpoint  string
	username  string
	password  string
	namespace string
	database  string
}

func registerDBFlags(fs *flag.FlagSet) *dbFlags {
	d := &dbFlags{}
	fs.StringVar(&d.endpoint, "endpoint", envOr("SILPHIUM_ENDPOINT", "ws://127.0.0.1:8000"), "SurrealDB 地址")
	fs.StringVar(&d.username, "user", envOr("SILPHIUM_USER", "root"), "数据库用户名")
	fs.StringVar(&d.password, "pass", envOr("SILPHIUM_PASS", "root"), "数据库密码")
	fs.StringVar(&d.namespace, "ns", envOr("SILPHIUM_NAMESPACE", "silphium"), "namespace")
	fs.StringVar(&d.database, "db", envOr("SILPHIUM_DATABASE", "main"), "database")
	return d
}

func (d *dbFlags) config() store.Config {
	return store.Config{
		Endpoint:  d.endpoint,
		Username:  d.username,
		Password:  d.password,
		Namespace: d.namespace,
		Database:  d.database,
	}
}

func runDoctor(args []string) error {
	fs := newFlagSet("doctor")
	db := registerDBFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	s, err := store.Open(ctx, db.config())
	if err != nil {
		return err
	}
	defer func() { _ = s.Close(ctx) }()

	app := &cli.App{Store: s, In: os.Stdin, Out: os.Stdout}
	return app.Doctor(ctx)
}

func runChat(args []string) error {
	fs := newFlagSet("chat")
	db := registerDBFlags(fs)
	resume := fs.Bool("resume", false, "续最近一个会话")
	fresh := fs.Bool("new", false, "开一个新会话（默认行为）")
	echoDelay := fs.Duration("echo-delay", 0, "echo core 每块之间的延迟，用来手工验证中断，接模型后无用")
	if err := fs.Parse(args); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	s, err := store.Open(ctx, db.config())
	if err != nil {
		return err
	}
	defer func() { _ = s.Close(ctx) }()

	status, err := s.SchemaStatus(ctx)
	if err != nil {
		return err
	}
	if !status.Ready() {
		return cli.ErrSchemaMissing
	}

	echo := core.NewEcho()
	echo.Delay = *echoDelay
	app := &cli.App{
		Store: s,
		Core:  echo,
		In:    os.Stdin,
		Out:   os.Stdout,
	}
	return app.Chat(ctx, cli.ChatOptions{Resume: *resume, New: *fresh})
}

func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "用法: silphium %s [参数]\n\n参数:\n", name)
		fs.PrintDefaults()
	}
	return fs
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
