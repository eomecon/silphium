package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/eomecon/silphium/internal/access"
	"github.com/eomecon/silphium/internal/cmdb"
)

const cmdbCLIActor = "cli"

func newCMDBClient() (*accessGatewayClient, error) {
	return newAccessGatewayClient(access.TraceContext{Actor: cmdbCLIActor})
}

func cmdbDo(ctx context.Context, method, path string, query url.Values, body any) ([]byte, error) {
	client, err := newCMDBClient()
	if err != nil {
		return nil, err
	}
	return client.do(ctx, method, path, query, body)
}

func runCMDB(args []string) error {
	if len(args) == 0 {
		cmdbUsage()
		return nil
	}
	switch args[0] {
	case "help", "-h", "--help":
		cmdbUsage()
		return nil
	case "ci":
		return runCMDBCI(args[1:])
	case "rel":
		return runCMDBRel(args[1:])
	case "link":
		return runCMDBLink(args[1:])
	case "search":
		return runCMDBSearch(args[1:])
	case "neighbors":
		return runCMDBNeighbors(args[1:])
	case "context":
		return runCMDBContext(args[1:])
	case "events":
		return runCMDBEvents(args[1:])
	case "seed":
		return runCMDBSeed(args[1:])
	case "export":
		return runCMDBExport(args[1:])
	case "secret":
		return runCMDBSecret(args[1:])
	default:
		return fmt.Errorf("未知 cmdb 子命令: %s", args[0])
	}
}

func cmdbUsage() {
	_, _ = fmt.Fprint(os.Stderr, `silphium cmdb 用法:

  ci       list [--type <t>] [--project <p>] [--env <e>] [--owner <o>] [--status active|retired|all] [--json]
           show <key> [--json]
           add --key <key> --type <type> [--name <n>] [--project <p>] [--env <e>] [--owner <o>] [--label k=v]... [--attr k=v]...
           set <key> --rev <n> [--name <n>] [--project <p>] [--env <e>] [--owner <o>] [--label k=v]... [--attr k=v]...
           retire <key> --rev <n>
           restore <key> --rev <n>
  rel      add <from> <rel> <to> [--confidence <0..1>]
           list [--ci <key>] [--rel <rel>] [--limit <n>]
           rm <from> <rel> <to>
  link     add <ci> <access_target|doc> <ref> [--role <role>]
           list [--ci <key>] [--ref-kind <k>] [--ref <ref_key>]
           rm <ci> <ref_kind> <ref_key>
  search   <q> [--type <t>] [--project <p>] [--env <e>] [--owner <o>] [--label k:v] [--status active|retired|all] [--limit <n>] [--json]
  neighbors <key> [--depth 1|2] [--rel <rel>] [--limit <n>] [--json]
  context   <key> [--json]
  events    <key> [--limit 20] [--json]
  secret    set <ci-key> <name> [--kind password|token|ssh_key|kubeconfig] [--from-stdin]
            ls <ci-key> | rm <ci-key> <name>
  seed      [--apply] [--json]
  export    [--format json]

type:    service | host | database | kube_cluster | kube_namespace | workload | domain
rel:     runs_on | connects_to | depends_on | member_of | exposes
status:  active（默认）| retired | all

说明:
  - ci set 的 --label / --attr 是整表替换语义（不是增量合并）；set 之前先 "silphium cmdb ci show <key>" 查看当前值。
  - --attr 的值按 JSON 标量解析（如 8080 / true），否则按字符串处理；嵌套对象与数组不被接受。
  - 写操作带 --rev 乐观锁（取自 ci show 的 rev），rev 不匹配会返回冲突而不覆盖。
  - seed 默认 dry-run，只打印计划；加 --apply 才写入，可重复执行且不会覆盖已有 CI。
  - export 输出全部 CI（含 retired）、关系与绑定的 JSON，用于备份与迁移评估（不含事件）。
`)
}

// parseInterspersed parses flags that may appear before or after positional
// arguments (Go's flag package stops at the first positional argument). It
// returns the positional arguments in order.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		rest := fs.Args()
		if len(rest) == 0 {
			break
		}
		positional = append(positional, rest[0])
		args = rest[1:]
	}
	return positional, nil
}

// cmdbKVList collects repeatable --label k=v / --attr k=v flags.
type cmdbKVList struct {
	items []struct{ key, raw string }
}

func (l *cmdbKVList) String() string {
	parts := make([]string, 0, len(l.items))
	for _, it := range l.items {
		parts = append(parts, it.key+"="+it.raw)
	}
	return strings.Join(parts, ",")
}

func (l *cmdbKVList) Set(raw string) error {
	idx := strings.IndexAny(raw, "=:")
	if idx <= 0 {
		return fmt.Errorf("需要 key=value 形式: %q", raw)
	}
	l.items = append(l.items, struct{ key, raw string }{strings.TrimSpace(raw[:idx]), raw[idx+1:]})
	return nil
}

func (l *cmdbKVList) labels() map[string]string {
	out := make(map[string]string, len(l.items))
	for _, it := range l.items {
		out[it.key] = it.raw
	}
	return out
}

func (l *cmdbKVList) attrs() map[string]any {
	out := make(map[string]any, len(l.items))
	for _, it := range l.items {
		out[it.key] = parseCMDBAttrValue(it.raw)
	}
	return out
}

// parseCMDBAttrValue decodes JSON scalars (numbers, booleans, quoted strings)
// and falls back to the raw string for everything else.
func parseCMDBAttrValue(raw string) any {
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err == nil {
		switch v.(type) {
		case float64, bool, string:
			return v
		}
	}
	return raw
}

func cmdbEscapeKey(key string) string { return url.PathEscape(key) }

func cmdbPrintJSON(data []byte) error {
	var buf bytes.Buffer
	if err := json.Indent(&buf, bytes.TrimSpace(data), "", "  "); err != nil {
		fmt.Println(string(bytes.TrimSpace(data)))
		return nil
	}
	fmt.Println(buf.String())
	return nil
}

func cmdbWarning(warning string) {
	if warning != "" {
		fmt.Printf("warning: %s\n", warning)
	}
}

// cmdbCIResponse is the {ci, warning?} envelope used by write endpoints.
type cmdbCIResponse struct {
	CI      cmdb.CI `json:"ci"`
	Warning string  `json:"warning"`
}

func printCMDBTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.Format("2006-01-02 15:04:05")
}

func printCMDBDetail(detail map[string]any) string {
	if len(detail) == 0 {
		return "-"
	}
	raw, err := json.Marshal(detail)
	if err != nil {
		return fmt.Sprintf("%v", detail)
	}
	return string(raw)
}

func runCMDBCI(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("用法: silphium cmdb ci list|show|add|set|retire|restore")
	}
	switch args[0] {
	case "list":
		return runCMDBCIList(args[1:])
	case "show":
		return runCMDBCIShow(args[1:])
	case "add":
		return runCMDBCIAdd(args[1:])
	case "set":
		return runCMDBCISet(args[1:])
	case "retire":
		return runCMDBCIStatus("retire", args[1:])
	case "restore":
		return runCMDBCIStatus("restore", args[1:])
	default:
		return fmt.Errorf("未知 ci 子命令: %s", args[0])
	}
}

func runCMDBCIList(args []string) error {
	fs := newFlagSet("cmdb ci list")
	ciType := fs.String("type", "", "按 type 过滤")
	project := fs.String("project", "", "按 project 过滤")
	envName := fs.String("env", "", "按 env 过滤")
	owner := fs.String("owner", "", "按 owner 过滤")
	status := fs.String("status", "", "active|retired|all（默认 active）")
	limit := fs.Int("limit", 0, "返回条数上限（默认 20，最大 100）")
	jsonOut := fs.Bool("json", false, "输出原始 JSON")
	if _, err := parseInterspersed(fs, args); err != nil {
		return err
	}
	q := url.Values{}
	for k, v := range map[string]string{"type": *ciType, "project": *project, "env": *envName, "owner": *owner, "status": *status} {
		if strings.TrimSpace(v) != "" {
			q.Set(k, v)
		}
	}
	if *limit > 0 {
		q.Set("limit", strconv.Itoa(*limit))
	}
	data, err := cmdbDo(context.Background(), http.MethodGet, "/api/cmdb/cis", q, nil)
	if err != nil {
		return err
	}
	if *jsonOut {
		return cmdbPrintJSON(data)
	}
	var resp struct {
		Items     []cmdb.CISummary `json:"items"`
		Truncated bool             `json:"truncated"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return err
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "KEY\tTYPE\tNAME\tPROJECT\tENV\tOWNER\tSTATUS\tUPDATED")
	for _, c := range resp.Items {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			c.Key, c.Type, c.Name, c.Project, c.Env, c.Owner, c.Status, printCMDBTime(c.UpdatedAt))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if resp.Truncated {
		fmt.Println("（结果已截断，可缩小过滤范围或使用 --limit）")
	}
	return nil
}

func runCMDBCIShow(args []string) error {
	fs := newFlagSet("cmdb ci show")
	jsonOut := fs.Bool("json", false, "输出原始 JSON")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return fmt.Errorf("用法: silphium cmdb ci show <key>")
	}
	key := pos[0]
	data, err := cmdbDo(context.Background(), http.MethodGet, "/api/cmdb/cis/"+cmdbEscapeKey(key), nil, nil)
	if err != nil {
		return err
	}
	if *jsonOut {
		return cmdbPrintJSON(data)
	}
	var resp struct {
		CI    cmdb.CI     `json:"ci"`
		Links []cmdb.Link `json:"links"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return err
	}
	ci := resp.CI
	fmt.Printf("key:       %s\n", ci.Key)
	fmt.Printf("type:      %s\n", ci.Type)
	fmt.Printf("name:      %s\n", ci.Name)
	fmt.Printf("project:   %s\n", ci.Project)
	fmt.Printf("env:       %s\n", ci.Env)
	fmt.Printf("owner:     %s\n", ci.Owner)
	fmt.Printf("status:    %s\n", ci.Status)
	fmt.Printf("source:    %s\n", ci.Source)
	fmt.Printf("rev:       %d\n", ci.Rev)
	fmt.Printf("labels:    %s\n", printCMDBDetail(stringMapToAny(ci.Labels)))
	fmt.Printf("attrs:     %s\n", printCMDBDetail(ci.Attrs))
	fmt.Printf("created:   %s by %s\n", printCMDBTime(ci.CreatedAt), dashIfEmpty(ci.CreatedBy))
	fmt.Printf("updated:   %s by %s\n", printCMDBTime(ci.UpdatedAt), dashIfEmpty(ci.UpdatedBy))
	if len(resp.Links) > 0 {
		fmt.Println("LINKS")
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "REF_KIND\tREF_KEY\tROLE\tSOURCE")
		for _, l := range resp.Links {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", l.RefKind, l.RefKey, l.Role, l.Source)
		}
		if err := tw.Flush(); err != nil {
			return err
		}
	}
	return nil
}

func stringMapToAny(m map[string]string) map[string]any {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func dashIfEmpty(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func runCMDBCIAdd(args []string) error {
	fs := newFlagSet("cmdb ci add")
	key := fs.String("key", "", "CI key（2–64 字符，小写，如 service:payment-api）")
	ciType := fs.String("type", "", "CI 类型")
	name := fs.String("name", "", "显示名（默认取 key）")
	project := fs.String("project", "", "project")
	envName := fs.String("env", "", "env")
	owner := fs.String("owner", "", "owner")
	var labels, attrs cmdbKVList
	fs.Var(&labels, "label", "标签 k=v（可重复）")
	fs.Var(&attrs, "attr", "属性 k=v（可重复；值按 JSON 标量解析）")
	jsonOut := fs.Bool("json", false, "输出原始 JSON")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return fmt.Errorf("ci add 不接受位置参数: %v", pos)
	}
	if strings.TrimSpace(*key) == "" || strings.TrimSpace(*ciType) == "" {
		return fmt.Errorf("--key 与 --type 必填")
	}
	body := map[string]any{
		"key": *key, "type": *ciType, "name": *name, "project": *project,
		"env": *envName, "owner": *owner,
	}
	if len(labels.items) > 0 {
		body["labels"] = labels.labels()
	}
	if len(attrs.items) > 0 {
		body["attrs"] = attrs.attrs()
	}
	data, err := cmdbDo(context.Background(), http.MethodPost, "/api/cmdb/cis", nil, body)
	if err != nil {
		return err
	}
	if *jsonOut {
		return cmdbPrintJSON(data)
	}
	var resp cmdbCIResponse
	if err := json.Unmarshal(data, &resp); err != nil {
		return err
	}
	fmt.Printf("ci: %s type=%s rev=%d status=%s\n", resp.CI.Key, resp.CI.Type, resp.CI.Rev, resp.CI.Status)
	cmdbWarning(resp.Warning)
	return nil
}

func runCMDBCISet(args []string) error {
	fs := newFlagSet("cmdb ci set")
	rev := fs.Int("rev", 0, "当前 rev（乐观锁，必填）")
	name := fs.String("name", "", "显示名")
	project := fs.String("project", "", "project")
	envName := fs.String("env", "", "env")
	owner := fs.String("owner", "", "owner")
	var labels, attrs cmdbKVList
	fs.Var(&labels, "label", "标签 k=v（可重复；整表替换）")
	fs.Var(&attrs, "attr", "属性 k=v（可重复；整表替换）")
	jsonOut := fs.Bool("json", false, "输出原始 JSON")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return fmt.Errorf("用法: silphium cmdb ci set <key> --rev <n>（可选 --name / --project / --env / --owner / --label k=v / --attr k=v）")
	}
	if *rev < 1 {
		return fmt.Errorf("--rev 必填且 ≥ 1（先执行 silphium cmdb ci show <key> 查看当前 rev）")
	}
	provided := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { provided[f.Name] = true })
	patch := map[string]any{}
	if provided["name"] {
		patch["name"] = *name
	}
	if provided["project"] {
		patch["project"] = *project
	}
	if provided["env"] {
		patch["env"] = *envName
	}
	if provided["owner"] {
		patch["owner"] = *owner
	}
	if provided["label"] {
		// Whole-map replacement: only the --label flags given now survive.
		patch["labels"] = labels.labels()
	}
	if provided["attr"] {
		patch["attrs"] = attrs.attrs()
	}
	if len(patch) == 0 {
		return fmt.Errorf("没有要修改的字段（--name / --project / --env / --owner / --label / --attr）")
	}
	key := pos[0]
	data, err := cmdbDo(context.Background(), http.MethodPost, "/api/cmdb/cis/"+cmdbEscapeKey(key), nil, map[string]any{"rev": *rev, "patch": patch})
	if err != nil {
		return err
	}
	if *jsonOut {
		return cmdbPrintJSON(data)
	}
	var resp cmdbCIResponse
	if err := json.Unmarshal(data, &resp); err != nil {
		return err
	}
	fmt.Printf("ci: %s rev=%d status=%s\n", resp.CI.Key, resp.CI.Rev, resp.CI.Status)
	cmdbWarning(resp.Warning)
	return nil
}

func runCMDBCIStatus(action string, args []string) error {
	fs := newFlagSet("cmdb ci " + action)
	rev := fs.Int("rev", 0, "当前 rev（必填）")
	jsonOut := fs.Bool("json", false, "输出原始 JSON")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return fmt.Errorf("用法: silphium cmdb ci %s <key> --rev <n>", action)
	}
	if *rev < 1 {
		return fmt.Errorf("--rev 必填且 ≥ 1")
	}
	key := pos[0]
	data, err := cmdbDo(context.Background(), http.MethodPost, "/api/cmdb/cis/"+cmdbEscapeKey(key)+"/"+action, nil, map[string]any{"rev": *rev})
	if err != nil {
		return err
	}
	if *jsonOut {
		return cmdbPrintJSON(data)
	}
	var resp cmdbCIResponse
	if err := json.Unmarshal(data, &resp); err != nil {
		return err
	}
	fmt.Printf("ci: %s rev=%d status=%s\n", resp.CI.Key, resp.CI.Rev, resp.CI.Status)
	cmdbWarning(resp.Warning)
	return nil
}

func runCMDBRel(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("用法: silphium cmdb rel add|list|rm")
	}
	switch args[0] {
	case "add":
		fs := newFlagSet("cmdb rel add")
		confidence := fs.Float64("confidence", 1.0, "置信度 0..1")
		jsonOut := fs.Bool("json", false, "输出原始 JSON")
		pos, err := parseInterspersed(fs, args[1:])
		if err != nil {
			return err
		}
		if len(pos) != 3 {
			return fmt.Errorf("用法: silphium cmdb rel add <from> <rel> <to> [--confidence 0..1]")
		}
		provided := map[string]bool{}
		fs.Visit(func(f *flag.Flag) { provided[f.Name] = true })
		body := map[string]any{"from": pos[0], "rel": pos[1], "to": pos[2]}
		if provided["confidence"] {
			body["confidence"] = *confidence
		}
		data, err := cmdbDo(context.Background(), http.MethodPost, "/api/cmdb/rels", nil, body)
		if err != nil {
			return err
		}
		if *jsonOut {
			return cmdbPrintJSON(data)
		}
		var resp struct {
			Rel     cmdb.Rel `json:"rel"`
			Warning string   `json:"warning"`
		}
		if err := json.Unmarshal(data, &resp); err != nil {
			return err
		}
		fmt.Printf("rel: %s -%s-> %s confidence=%g\n", resp.Rel.FromKey, resp.Rel.Rel, resp.Rel.ToKey, resp.Rel.Confidence)
		cmdbWarning(resp.Warning)
		return nil
	case "list":
		fs := newFlagSet("cmdb rel list")
		ciKey := fs.String("ci", "", "按 CI 过滤（出边与入边）")
		rel := fs.String("rel", "", "按关系谓词过滤")
		limit := fs.Int("limit", 0, "返回条数上限")
		jsonOut := fs.Bool("json", false, "输出原始 JSON")
		pos, err := parseInterspersed(fs, args[1:])
		if err != nil {
			return err
		}
		if len(pos) > 0 {
			return fmt.Errorf("rel list 不接受位置参数: %v", pos)
		}
		q := url.Values{}
		if strings.TrimSpace(*ciKey) != "" {
			q.Set("ci", *ciKey)
		}
		if strings.TrimSpace(*rel) != "" {
			q.Set("rel", *rel)
		}
		if *limit > 0 {
			q.Set("limit", strconv.Itoa(*limit))
		}
		data, err := cmdbDo(context.Background(), http.MethodGet, "/api/cmdb/rels", q, nil)
		if err != nil {
			return err
		}
		if *jsonOut {
			return cmdbPrintJSON(data)
		}
		var resp struct {
			Items []cmdb.Rel `json:"items"`
		}
		if err := json.Unmarshal(data, &resp); err != nil {
			return err
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "FROM\tREL\tTO\tCONFIDENCE\tSOURCE\tUPDATED")
		for _, r := range resp.Items {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%g\t%s\t%s\n", r.FromKey, r.Rel, r.ToKey, r.Confidence, r.Source, printCMDBTime(r.UpdatedAt))
		}
		return tw.Flush()
	case "rm":
		fs := newFlagSet("cmdb rel rm")
		jsonOut := fs.Bool("json", false, "输出原始 JSON")
		pos, err := parseInterspersed(fs, args[1:])
		if err != nil {
			return err
		}
		if len(pos) != 3 {
			return fmt.Errorf("用法: silphium cmdb rel rm <from> <rel> <to>")
		}
		q := url.Values{"from": {pos[0]}, "rel": {pos[1]}, "to": {pos[2]}}
		data, err := cmdbDo(context.Background(), http.MethodDelete, "/api/cmdb/rels", q, nil)
		if err != nil {
			return err
		}
		if *jsonOut {
			return cmdbPrintJSON(data)
		}
		var resp struct {
			OK      bool   `json:"ok"`
			Warning string `json:"warning"`
		}
		if err := json.Unmarshal(data, &resp); err != nil {
			return err
		}
		fmt.Printf("removed: %s -%s-> %s\n", pos[0], pos[1], pos[2])
		cmdbWarning(resp.Warning)
		return nil
	default:
		return fmt.Errorf("未知 rel 子命令: %s", args[0])
	}
}

func runCMDBLink(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("用法: silphium cmdb link add|list|rm")
	}
	switch args[0] {
	case "add":
		fs := newFlagSet("cmdb link add")
		role := fs.String("role", "", "绑定角色（如 access / runbook / postmortem）")
		jsonOut := fs.Bool("json", false, "输出原始 JSON")
		pos, err := parseInterspersed(fs, args[1:])
		if err != nil {
			return err
		}
		if len(pos) != 3 {
			return fmt.Errorf("用法: silphium cmdb link add <ci> <access_target|doc> <ref> [--role <role>]")
		}
		body := map[string]any{"ci_key": pos[0], "ref_kind": pos[1], "ref_key": pos[2], "role": *role}
		data, err := cmdbDo(context.Background(), http.MethodPost, "/api/cmdb/links", nil, body)
		if err != nil {
			return err
		}
		if *jsonOut {
			return cmdbPrintJSON(data)
		}
		var resp struct {
			Link    cmdb.Link `json:"link"`
			Warning string    `json:"warning"`
		}
		if err := json.Unmarshal(data, &resp); err != nil {
			return err
		}
		fmt.Printf("link: %s -> %s:%s role=%s\n", resp.Link.CIKey, resp.Link.RefKind, resp.Link.RefKey, dashIfEmpty(resp.Link.Role))
		cmdbWarning(resp.Warning)
		return nil
	case "list":
		fs := newFlagSet("cmdb link list")
		ciKey := fs.String("ci", "", "按 CI 过滤")
		refKind := fs.String("ref-kind", "", "access_target|doc")
		ref := fs.String("ref", "", "按 ref_key 过滤")
		jsonOut := fs.Bool("json", false, "输出原始 JSON")
		pos, err := parseInterspersed(fs, args[1:])
		if err != nil {
			return err
		}
		if len(pos) > 0 {
			return fmt.Errorf("link list 不接受位置参数: %v", pos)
		}
		q := url.Values{}
		if strings.TrimSpace(*ciKey) != "" {
			q.Set("ci", *ciKey)
		}
		if strings.TrimSpace(*refKind) != "" {
			q.Set("ref_kind", *refKind)
		}
		if strings.TrimSpace(*ref) != "" {
			q.Set("ref_key", *ref)
		}
		data, err := cmdbDo(context.Background(), http.MethodGet, "/api/cmdb/links", q, nil)
		if err != nil {
			return err
		}
		if *jsonOut {
			return cmdbPrintJSON(data)
		}
		var resp struct {
			Items []cmdb.Link `json:"items"`
		}
		if err := json.Unmarshal(data, &resp); err != nil {
			return err
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "CI\tREF_KIND\tREF_KEY\tROLE\tSOURCE")
		for _, l := range resp.Items {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", l.CIKey, l.RefKind, l.RefKey, dashIfEmpty(l.Role), l.Source)
		}
		return tw.Flush()
	case "rm":
		fs := newFlagSet("cmdb link rm")
		jsonOut := fs.Bool("json", false, "输出原始 JSON")
		pos, err := parseInterspersed(fs, args[1:])
		if err != nil {
			return err
		}
		if len(pos) != 3 {
			return fmt.Errorf("用法: silphium cmdb link rm <ci> <ref_kind> <ref_key>")
		}
		q := url.Values{"ci_key": {pos[0]}, "ref_kind": {pos[1]}, "ref_key": {pos[2]}}
		data, err := cmdbDo(context.Background(), http.MethodDelete, "/api/cmdb/links", q, nil)
		if err != nil {
			return err
		}
		if *jsonOut {
			return cmdbPrintJSON(data)
		}
		var resp struct {
			OK      bool   `json:"ok"`
			Warning string `json:"warning"`
		}
		if err := json.Unmarshal(data, &resp); err != nil {
			return err
		}
		fmt.Printf("removed: %s -> %s:%s\n", pos[0], pos[1], pos[2])
		cmdbWarning(resp.Warning)
		return nil
	default:
		return fmt.Errorf("未知 link 子命令: %s", args[0])
	}
}

func runCMDBSearch(args []string) error {
	fs := newFlagSet("cmdb search")
	ciType := fs.String("type", "", "按 type 过滤")
	project := fs.String("project", "", "按 project 过滤")
	envName := fs.String("env", "", "按 env 过滤")
	owner := fs.String("owner", "", "按 owner 过滤")
	var labels cmdbKVList
	fs.Var(&labels, "label", "标签 k:v（可重复，仅一个生效）")
	status := fs.String("status", "", "active|retired|all（默认 active）")
	limit := fs.Int("limit", 0, "返回条数上限（默认 20，最大 100）")
	jsonOut := fs.Bool("json", false, "输出原始 JSON")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	needle := strings.Join(pos, " ")
	q := url.Values{}
	if strings.TrimSpace(needle) != "" {
		q.Set("q", needle)
	}
	for k, v := range map[string]string{"type": *ciType, "project": *project, "env": *envName, "owner": *owner, "status": *status} {
		if strings.TrimSpace(v) != "" {
			q.Set(k, v)
		}
	}
	if len(labels.items) > 0 {
		q.Set("label", labels.items[0].key+":"+labels.items[0].raw)
	}
	if *limit > 0 {
		q.Set("limit", strconv.Itoa(*limit))
	}
	data, err := cmdbDo(context.Background(), http.MethodGet, "/api/cmdb/cis", q, nil)
	if err != nil {
		return err
	}
	if *jsonOut {
		return cmdbPrintJSON(data)
	}
	var resp struct {
		Items     []cmdb.CISummary `json:"items"`
		Truncated bool             `json:"truncated"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return err
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "KEY\tTYPE\tNAME\tPROJECT\tENV\tOWNER\tSTATUS")
	for _, c := range resp.Items {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", c.Key, c.Type, c.Name, c.Project, c.Env, c.Owner, c.Status)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if resp.Truncated {
		fmt.Println("（结果已截断，可加 --limit 或缩小过滤范围）")
	}
	return nil
}

func runCMDBNeighbors(args []string) error {
	fs := newFlagSet("cmdb neighbors")
	depth := fs.Int("depth", 1, "跳数 1 或 2")
	rel := fs.String("rel", "", "按关系谓词过滤")
	limit := fs.Int("limit", 0, "节点上限（最大 200）")
	jsonOut := fs.Bool("json", false, "输出原始 JSON")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return fmt.Errorf("用法: silphium cmdb neighbors <key> [--depth 1|2] [--rel <rel>] [--json]")
	}
	q := url.Values{"depth": {strconv.Itoa(*depth)}}
	if strings.TrimSpace(*rel) != "" {
		q.Set("rel", *rel)
	}
	if *limit > 0 {
		q.Set("limit", strconv.Itoa(*limit))
	}
	data, err := cmdbDo(context.Background(), http.MethodGet, "/api/cmdb/cis/"+cmdbEscapeKey(pos[0])+"/neighbors", q, nil)
	if err != nil {
		return err
	}
	if *jsonOut {
		return cmdbPrintJSON(data)
	}
	var g cmdb.Graph
	if err := json.Unmarshal(data, &g); err != nil {
		return err
	}
	fmt.Printf("neighbors of %s: nodes=%d edges=%d truncated=%t\n", g.Root, len(g.Nodes), len(g.Edges), g.Truncated)
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "NODE\tTYPE\tSTATUS\tNAME\tPROJECT\tENV")
	for _, n := range g.Nodes {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", n.Key, n.Type, n.Status, n.Name, n.Project, n.Env)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	etw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(etw, "FROM\tREL\tTO\tCONFIDENCE")
	for _, e := range g.Edges {
		_, _ = fmt.Fprintf(etw, "%s\t%s\t%s\t%g\n", e.FromKey, e.Rel, e.ToKey, e.Confidence)
	}
	return etw.Flush()
}

func runCMDBContext(args []string) error {
	fs := newFlagSet("cmdb context")
	jsonOut := fs.Bool("json", false, "输出原始 JSON")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return fmt.Errorf("用法: silphium cmdb context <key> [--json]")
	}
	data, err := cmdbDo(context.Background(), http.MethodGet, "/api/cmdb/cis/"+cmdbEscapeKey(pos[0])+"/context", nil, nil)
	if err != nil {
		return err
	}
	if *jsonOut {
		return cmdbPrintJSON(data)
	}
	var pack cmdb.ContextPack
	if err := json.Unmarshal(data, &pack); err != nil {
		return err
	}
	ci := pack.CI
	fmt.Printf("CI %s type=%s name=%s project=%s env=%s owner=%s status=%s rev=%d\n",
		ci.Key, ci.Type, ci.Name, dashIfEmpty(ci.Project), dashIfEmpty(ci.Env), dashIfEmpty(ci.Owner), ci.Status, ci.Rev)

	fmt.Println("TARGETS")
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "KEY\tKIND\tADDRESS\tENABLED\tNOTE")
	for _, tr := range pack.Targets {
		addr := tr.Address
		if tr.Port != 0 {
			addr = fmt.Sprintf("%s:%d", tr.Address, tr.Port)
		}
		note := ""
		if tr.Missing {
			note = "missing"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%t\t%s\n", tr.Key, dashIfEmpty(tr.Kind), dashIfEmpty(addr), tr.Enabled, note)
	}
	_ = tw.Flush()

	fmt.Println("DOCS")
	dtw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(dtw, "DOC_ID\tROLE\tTITLE\tSCOPE\tNOTE")
	for _, d := range pack.Docs {
		note := ""
		if d.Missing {
			note = "missing"
		}
		_, _ = fmt.Fprintf(dtw, "%s\t%s\t%s\t%s\t%s\n", d.DocID, dashIfEmpty(d.Role), dashIfEmpty(d.Title), dashIfEmpty(d.Scope), note)
	}
	_ = dtw.Flush()

	fmt.Printf("NEIGHBORS nodes=%d edges=%d truncated=%t\n", len(pack.Neighbors.Nodes), len(pack.Neighbors.Edges), pack.Neighbors.Truncated)
	ntw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(ntw, "FROM\tREL\tTO\tCONFIDENCE")
	for _, e := range pack.Neighbors.Edges {
		_, _ = fmt.Fprintf(ntw, "%s\t%s\t%s\t%g\n", e.FromKey, e.Rel, e.ToKey, e.Confidence)
	}
	_ = ntw.Flush()

	fmt.Println("EVENTS")
	printCMDBEventsTable(pack.RecentEvents)
	return nil
}

func printCMDBEventsTable(events []cmdb.Event) {
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "AT\tKIND\tACTOR\tDETAIL")
	for _, e := range events {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", printCMDBTime(e.At), e.Kind, e.Actor, printCMDBDetail(e.Detail))
	}
	_ = tw.Flush()
}

func runCMDBEvents(args []string) error {
	fs := newFlagSet("cmdb events")
	limit := fs.Int("limit", 20, "返回条数（最大 200）")
	jsonOut := fs.Bool("json", false, "输出原始 JSON")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return fmt.Errorf("用法: silphium cmdb events <key> [--limit 20] [--json]")
	}
	q := url.Values{}
	if *limit > 0 {
		q.Set("limit", strconv.Itoa(*limit))
	}
	data, err := cmdbDo(context.Background(), http.MethodGet, "/api/cmdb/cis/"+cmdbEscapeKey(pos[0])+"/events", q, nil)
	if err != nil {
		return err
	}
	if *jsonOut {
		return cmdbPrintJSON(data)
	}
	var resp struct {
		Items []cmdb.Event `json:"items"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return err
	}
	printCMDBEventsTable(resp.Items)
	return nil
}

func runCMDBSeed(args []string) error {
	fs := newFlagSet("cmdb seed")
	apply := fs.Bool("apply", false, "真正写入（默认只预览计划）")
	jsonOut := fs.Bool("json", false, "输出原始 JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	data, err := cmdbDo(context.Background(), http.MethodPost, "/api/cmdb/seed", nil, map[string]any{"apply": *apply})
	if err != nil {
		return err
	}
	if *jsonOut {
		return cmdbPrintJSON(data)
	}
	var res cmdb.SeedResult
	if err := json.Unmarshal(data, &res); err != nil {
		return err
	}
	if !res.Applied {
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "ACTION\tCI\tTARGET\tREASON")
		for _, p := range res.Proposed {
			if !p.ExistingCI {
				_, _ = fmt.Fprintf(tw, "create\t%s\t%s\t\n", p.CIKey, p.TargetKey)
			}
			if !p.ExistingLink {
				_, _ = fmt.Fprintf(tw, "link\t%s\t%s\t\n", p.CIKey, p.TargetKey)
			}
			if p.ExistingCI && p.ExistingLink {
				_, _ = fmt.Fprintf(tw, "skip\t%s\t%s\texists\n", p.CIKey, p.TargetKey)
			}
		}
		for _, reason := range res.Skipped {
			_, _ = fmt.Fprintf(tw, "skip\t-\t-\t%s\n", reason)
		}
		if err := tw.Flush(); err != nil {
			return err
		}
		fmt.Println("（dry-run：未写入任何数据；加 --apply 执行）")
		return nil
	}
	fmt.Printf("created_ci=%d created_link=%d skipped=%d\n", res.CreatedCIs, res.CreatedLinks, res.SkippedCount+len(res.Skipped))
	for _, reason := range res.Skipped {
		fmt.Printf("skipped: %s\n", reason)
	}
	return nil
}

func runCMDBExport(args []string) error {
	fs := newFlagSet("cmdb export")
	format := fs.String("format", "json", "导出格式（目前仅支持 json）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.ToLower(strings.TrimSpace(*format)) != "json" {
		return fmt.Errorf("--format 仅支持 json（收到 %q）", *format)
	}
	data, err := cmdbDo(context.Background(), http.MethodGet, "/api/cmdb/export", nil, nil)
	if err != nil {
		return err
	}
	return cmdbPrintJSON(data)
}
