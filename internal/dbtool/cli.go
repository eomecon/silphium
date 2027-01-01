package dbtool

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"
)

// newClient is swapped in tests to point the CLI at a fake gateway.
var newClient = NewGatewayClient

// Streams carries the process I/O available to the db tool.
type Streams struct {
	In  io.Reader
	Out io.Writer
	Err io.Writer
}

const usageText = `db 参数:
  list [--q X] [--status active|retired|all] [--limit N] [--json]
      列出 CMDB 的 database CI：引擎、目标、库名、用户名、密钥是否已配置、是否就绪
  query <ci-key> --sql <SQL> [--timeout-sec N] [--json]
      按 CMDB database CI 执行一条语句；只读直通，写与破坏语句需人工审批
      （在 /ui/access 或 silphium access approve <session_key> 批准，最长 5 分钟）
  help 显示帮助

客户端身份可用环境变量 SILPHIUM_ACTOR（与内置 MCP 相同）传入，缺省 silphium-db-cli。
`

// Run executes `silphium tool db` with the arguments after `db`.
func Run(ctx context.Context, args []string, streams Streams) error {
	if streams.Out == nil {
		streams.Out = io.Discard
	}
	if streams.Err == nil {
		streams.Err = io.Discard
	}
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		_, _ = fmt.Fprint(streams.Err, usageText)
		return nil
	}
	switch args[0] {
	case "list":
		return runList(ctx, args[1:], streams)
	case "query":
		return runQuery(ctx, args[1:], streams)
	default:
		return fmt.Errorf("未知 db 子命令 %q；用法: silphium tool db <list|query|help>", args[0])
	}
}

func runList(ctx context.Context, args []string, streams Streams) error {
	fs := flag.NewFlagSet("tool db list", flag.ContinueOnError)
	fs.SetOutput(streams.Err)
	q := fs.String("q", "", "对 CI key / 名称 / 引擎做小写子串过滤")
	status := fs.String("status", "", "active（缺省）| retired | all")
	limit := fs.Int("limit", 0, "最多返回条数（缺省 50，最大 200）")
	jsonOut := fs.Bool("json", false, "输出网关原样 JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("list 不接受位置参数: %s", strings.Join(fs.Args(), " "))
	}
	client, err := newClient("", TraceFromEnv(ActorCLI))
	if err != nil {
		return err
	}
	raw, list, err := client.List(ctx, *q, *status, *limit)
	if err != nil {
		return formatQueryError(err)
	}
	if *jsonOut {
		_, _ = fmt.Fprintln(streams.Out, strings.TrimSpace(string(raw)))
		return nil
	}
	tw := tabwriter.NewWriter(streams.Out, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "CI\t名称\t引擎\t目标\t库\t用户名\t密钥\t状态")
	for _, item := range list.Items {
		secret := "无"
		if item.SecretConfigured {
			secret = "已配置"
		}
		state := "就绪"
		if !item.Ready {
			state = "问题：" + item.Problem
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			oneLine(item.CIKey), oneLine(item.Name), oneLine(item.Engine), oneLine(item.Target),
			oneLine(item.Database), oneLine(item.Username), secret, oneLine(state))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if len(list.Items) == 0 {
		_, _ = fmt.Fprintln(streams.Out, "未找到 database CI")
	} else if list.Truncated {
		_, _ = fmt.Fprintln(streams.Out, "（结果已截断，可缩小 --q 或调大 --limit）")
	}
	return nil
}

func runQuery(ctx context.Context, args []string, streams Streams) error {
	ciKey := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		ciKey = strings.TrimSpace(args[0])
		args = args[1:]
	}
	fs := flag.NewFlagSet("tool db query", flag.ContinueOnError)
	fs.SetOutput(streams.Err)
	sqlText := fs.String("sql", "", "要执行的一条语句")
	timeoutSec := fs.Int("timeout-sec", 0, "超时秒数（0 用网关缺省）")
	jsonOut := fs.Bool("json", false, "输出网关原样 JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("query 不接受多余参数: %s", strings.Join(fs.Args(), " "))
	}
	if ciKey == "" {
		return errors.New("缺少 CI key；用法: silphium tool db query <ci-key> --sql <SQL>")
	}
	if strings.TrimSpace(*sqlText) == "" {
		return errors.New("缺少 --sql")
	}
	if *timeoutSec < 0 {
		return errors.New("--timeout-sec 不能为负")
	}
	client, err := newClient("", TraceFromEnv(ActorCLI))
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintln(streams.Err, "若语句需要审批，将在 /ui/access 等待批准（最长 5 分钟）")
	raw, res, err := client.Query(ctx, ciKey, *sqlText, *timeoutSec)
	if err != nil {
		return formatQueryError(err)
	}
	if *jsonOut {
		_, _ = fmt.Fprintln(streams.Out, strings.TrimSpace(string(raw)))
		return nil
	}
	return renderQueryResult(streams.Out, res)
}

// formatQueryError turns a gateway failure into the CLI's error/kind lines
// (with the session when the gateway returned one).
func formatQueryError(err error) error {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		lines := []string{"error: " + apiErr.Message}
		if apiErr.Kind != "" {
			lines = append(lines, "kind: "+apiErr.Kind)
		}
		if apiErr.Session != nil && apiErr.Session.Key != "" {
			lines = append(lines, fmt.Sprintf("session: %s (status %s)", apiErr.Session.Key, apiErr.Session.Status))
		}
		return errors.New(strings.Join(lines, "\n"))
	}
	return errors.New("error: " + err.Error())
}

// renderQueryResult prints rows as a table (or the affected row count) and a
// summary line with row counts, duration and session key.
func renderQueryResult(out io.Writer, res ExecResult) error {
	key := res.Session.Key
	db := res.DB
	if db == nil {
		_, _ = fmt.Fprintf(out, "session %s · 状态 %s · 退出码 %d\n", key, res.Session.Status, res.ExitCode)
		if strings.TrimSpace(res.Stderr) != "" {
			_, _ = fmt.Fprintln(out, strings.TrimSpace(res.Stderr))
		}
		return nil
	}
	affected := len(db.Columns) == 0 && db.Rows == nil
	if !affected {
		tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		if len(db.Columns) > 0 {
			_, _ = fmt.Fprintln(tw, strings.Join(db.Columns, "\t"))
		}
		for _, row := range db.Rows {
			cells := make([]string, len(row))
			for i, cell := range row {
				cells[i] = cellText(cell)
			}
			_, _ = fmt.Fprintln(tw, strings.Join(cells, "\t"))
		}
		if err := tw.Flush(); err != nil {
			return err
		}
	}
	elapsed := sessionDurationMS(res.Session)
	switch {
	case affected:
		_, _ = fmt.Fprintf(out, "影响 %d 行 · session %s\n", db.AffectedRows, key)
	default:
		suffix := ""
		if db.Truncated {
			suffix = "（已截断）"
		}
		_, _ = fmt.Fprintf(out, "%d 行（共 %d 行）· 耗时 %d ms · session %s%s\n", len(db.Rows), db.RowCount, elapsed, key, suffix)
	}
	return nil
}

func cellText(cell any) string {
	if cell == nil {
		return "NULL"
	}
	switch v := cell.(type) {
	case string:
		return v
	case json.Number:
		return v.String()
	case float64, bool:
		return fmt.Sprint(v)
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			return fmt.Sprint(v)
		}
		return string(raw)
	}
}

func sessionDurationMS(s Session) int64 {
	start, err1 := time.Parse(time.RFC3339Nano, s.StartedAt)
	end, err2 := time.Parse(time.RFC3339Nano, s.EndedAt)
	if err1 != nil || err2 != nil || end.Before(start) {
		return 0
	}
	return end.Sub(start).Milliseconds()
}

func oneLine(v string) string {
	v = strings.ReplaceAll(v, "\n", " ")
	v = strings.ReplaceAll(v, "\r", " ")
	v = strings.ReplaceAll(v, "\t", " ")
	return strings.TrimSpace(v)
}
