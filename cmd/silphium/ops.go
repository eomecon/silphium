package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/eomecon/silphium/internal/ops"
	"github.com/eomecon/silphium/internal/service"
)

const opsActorHeader = "X-Silphium-Actor"

type opsGatewayClient struct {
	baseURL string
	token   string
	actor   ops.Actor
	http    *http.Client
}

func newOpsGatewayClient(actor ops.Actor) (*opsGatewayClient, error) {
	cfg, err := service.LoadConfig(service.ConfigPath())
	if err != nil {
		return nil, fmt.Errorf("加载配置失败: %w", err)
	}
	return newOpsGatewayClientForConfig(actor, cfg.Gateway.BaseURL(), cfg.Gateway.Token), nil
}

func newOpsGatewayClientForConfig(actor ops.Actor, baseURL, token string) *opsGatewayClient {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = "http://127.0.0.1:20188"
	}
	return &opsGatewayClient{
		baseURL: base,
		token:   strings.TrimSpace(token),
		actor:   actor,
		http:    &http.Client{Timeout: 60 * time.Second},
	}
}

func (c *opsGatewayClient) do(ctx context.Context, method, path string, query url.Values, body any) ([]byte, int, error) {
	target := c.baseURL + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, 0, fmt.Errorf("编码请求失败: %w", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return nil, 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("X-Silphium-Token", c.token)
	}
	if c.actor != (ops.Actor{}) {
		actorRaw, err := json.Marshal(c.actor)
		if err != nil {
			return nil, 0, fmt.Errorf("编码 actor 失败: %w", err)
		}
		req.Header.Set(opsActorHeader, string(actorRaw))
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("连接 Gateway %s 失败: %w", c.baseURL, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, resp.StatusCode, fmt.Errorf("读取 Gateway 响应失败: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errBody struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(data, &errBody)
		msg := strings.TrimSpace(errBody.Error)
		if msg == "" {
			msg = strings.TrimSpace(string(data))
		}
		if msg == "" {
			msg = resp.Status
		}
		return nil, resp.StatusCode, fmt.Errorf("%s", msg)
	}
	return data, resp.StatusCode, nil
}

func localOpsActor() ops.Actor {
	return ops.Actor{BotKey: "cli"}
}

func runOps(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: silphium ops capability|profile|playbook|run|gate|evidence|event ...")
	}
	if args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		printOpsUsage()
		return nil
	}
	client, err := newOpsGatewayClient(localOpsActor())
	if err != nil {
		return err
	}
	return runOpsWithClient(context.Background(), client, args)
}

func printOpsUsage() {
	_, _ = fmt.Fprint(os.Stderr, `silphium ops 用法:
  silphium ops capability list|show
  silphium ops profile list|show|set
  silphium ops playbook list|show|validate|confirm|version|create
  silphium ops run start|status|list|resume|cancel
  silphium ops gate decide
  silphium ops evidence list|show
  silphium ops event list
`)
}

func runOpsWithClient(ctx context.Context, client *opsGatewayClient, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: silphium ops capability|profile|playbook|run|gate|evidence|event ...")
	}
	switch args[0] {
	case "capability":
		return runOpsCapability(ctx, client, args[1:])
	case "profile":
		return runOpsProfile(ctx, client, args[1:])
	case "playbook":
		return runOpsPlaybook(ctx, client, args[1:])
	case "run":
		return runOpsRun(ctx, client, args[1:])
	case "gate":
		return runOpsGate(ctx, client, args[1:])
	case "evidence":
		return runOpsEvidence(ctx, client, args[1:])
	case "event":
		return runOpsEvent(ctx, client, args[1:])
	default:
		return fmt.Errorf("未知 ops 子命令 %q；可用: capability, profile, playbook, run, gate, evidence, event", args[0])
	}
}

func printOpsJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil
	}
	var out bytes.Buffer
	if err := json.Indent(&out, trimmed, "", "  "); err != nil {
		_, werr := os.Stdout.Write(append(trimmed, '\n'))
		return werr
	}
	out.WriteByte('\n')
	_, err := os.Stdout.Write(out.Bytes())
	return err
}

func opsQueryPaging(limit int, cursor string) url.Values {
	q := url.Values{}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if strings.TrimSpace(cursor) != "" {
		q.Set("cursor", strings.TrimSpace(cursor))
	}
	return q
}

func readOpsJSONArg(raw string) (json.RawMessage, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("参数不能为空")
	}
	if raw == "-" {
		data, err := io.ReadAll(io.LimitReader(os.Stdin, 4<<20))
		if err != nil {
			return nil, err
		}
		return json.RawMessage(bytes.TrimSpace(data)), nil
	}
	if strings.HasPrefix(raw, "@") {
		data, err := os.ReadFile(strings.TrimSpace(strings.TrimPrefix(raw, "@")))
		if err != nil {
			return nil, fmt.Errorf("读取文件失败: %w", err)
		}
		return json.RawMessage(bytes.TrimSpace(data)), nil
	}
	if strings.HasPrefix(raw, "{") || strings.HasPrefix(raw, "[") {
		return json.RawMessage(raw), nil
	}
	if data, err := os.ReadFile(raw); err == nil {
		return json.RawMessage(bytes.TrimSpace(data)), nil
	}
	if !json.Valid([]byte(raw)) {
		return nil, fmt.Errorf("不是合法的 JSON，也不是可读取的文件: %s", raw)
	}
	return json.RawMessage(raw), nil
}

func runOpsCapability(ctx context.Context, client *opsGatewayClient, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: silphium ops capability list|show")
	}
	switch args[0] {
	case "list":
		fs := newFlagSet("ops capability list")
		limit := fs.Int("limit", 0, "每页数量，默认 50，最大 200")
		cursor := fs.String("cursor", "", "分页游标")
		if err := parseSkillArgs(fs, args[1:]); err != nil {
			return err
		}
		if fs.NArg() > 0 {
			return fmt.Errorf("未知参数: %s", strings.Join(fs.Args(), " "))
		}
		data, _, err := client.do(ctx, http.MethodGet, "/api/ops/capabilities", opsQueryPaging(*limit, *cursor), nil)
		if err != nil {
			return err
		}
		return printOpsJSON(data)
	case "show":
		fs := newFlagSet("ops capability show")
		version := fs.Int("version", 0, "能力版本，默认最新")
		if err := parseSkillArgs(fs, args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return fmt.Errorf("usage: silphium ops capability show <key> [--version N]")
		}
		q := url.Values{}
		if *version > 0 {
			q.Set("version", strconv.Itoa(*version))
		}
		data, _, err := client.do(ctx, http.MethodGet, "/api/ops/capabilities/"+url.PathEscape(strings.TrimSpace(fs.Arg(0))), q, nil)
		if err != nil {
			return err
		}
		return printOpsJSON(data)
	default:
		return fmt.Errorf("未知 capability 子命令 %q；可用: list, show", args[0])
	}
}

func runOpsProfile(ctx context.Context, client *opsGatewayClient, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: silphium ops profile list|show|set")
	}
	switch args[0] {
	case "list":
		fs := newFlagSet("ops profile list")
		limit := fs.Int("limit", 0, "每页数量，默认 50，最大 200")
		cursor := fs.String("cursor", "", "分页游标")
		if err := parseSkillArgs(fs, args[1:]); err != nil {
			return err
		}
		if fs.NArg() > 0 {
			return fmt.Errorf("未知参数: %s", strings.Join(fs.Args(), " "))
		}
		data, _, err := client.do(ctx, http.MethodGet, "/api/ops/profiles", opsQueryPaging(*limit, *cursor), nil)
		if err != nil {
			return err
		}
		return printOpsJSON(data)
	case "show":
		if len(args) < 2 {
			return fmt.Errorf("usage: silphium ops profile show <key>")
		}
		fs := newFlagSet("ops profile show")
		if err := parseSkillArgs(fs, args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return fmt.Errorf("usage: silphium ops profile show <key>")
		}
		data, _, err := client.do(ctx, http.MethodGet, "/api/ops/profiles/"+url.PathEscape(strings.TrimSpace(fs.Arg(0))), nil, nil)
		if err != nil {
			return err
		}
		return printOpsJSON(data)
	case "set":
		return runOpsProfileSet(ctx, client, args[1:])
	default:
		return fmt.Errorf("未知 profile 子命令 %q；可用: list, show, set", args[0])
	}
}

func runOpsProfileSet(ctx context.Context, client *opsGatewayClient, args []string) error {
	fs := newFlagSet("ops profile set")
	project := fs.String("project", "", "项目")
	env := fs.String("env", "", "环境")
	bindings := fs.String("bindings", "", "bindings JSON 数组，或 @文件/-")
	vars := fs.String("vars", "", "vars JSON 对象，或 @文件/-")
	secretRefs := fs.String("secret-refs", "", "secret_refs JSON 对象，或 @文件/-")
	policy := fs.String("policy", "", "policy JSON 对象，或 @文件/-")
	rev := fs.Int("rev", 0, "并发版本号 rev")
	if err := parseSkillArgs(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: silphium ops profile set <key> --project <p> --env <e> [--bindings JSON] [--vars JSON] [--secret-refs JSON] [--policy JSON] [--rev N]")
	}
	visited := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { visited[f.Name] = true })
	key := strings.TrimSpace(fs.Arg(0))
	if key == "" {
		return fmt.Errorf("profile key 不能为空")
	}
	var body struct {
		Project    string            `json:"project"`
		Env        string            `json:"env"`
		Bindings   []ops.Binding     `json:"bindings"`
		Vars       map[string]any    `json:"vars"`
		SecretRefs map[string]string `json:"secret_refs"`
		Policy     map[string]any    `json:"policy"`
		Rev        int               `json:"rev"`
	}
	existingData, status, err := client.do(ctx, http.MethodGet, "/api/ops/profiles/"+url.PathEscape(key), nil, nil)
	switch {
	case err == nil:
		var existing ops.Profile
		if uerr := json.Unmarshal(existingData, &existing); uerr != nil {
			return fmt.Errorf("解析已有 profile 失败: %w", uerr)
		}
		body.Project = existing.Project
		body.Env = existing.Env
		body.Bindings = existing.Bindings
		body.Vars = existing.Vars
		body.SecretRefs = existing.SecretRefs
		body.Policy = existing.Policy
		body.Rev = existing.Rev
	case status == http.StatusNotFound:
	case err != nil:
		return err
	}
	if visited["project"] {
		body.Project = strings.TrimSpace(*project)
	}
	if visited["env"] {
		body.Env = strings.TrimSpace(*env)
	}
	if visited["bindings"] {
		raw, err := readOpsJSONArg(*bindings)
		if err != nil {
			return fmt.Errorf("解析 bindings 失败: %w", err)
		}
		if err := json.Unmarshal(raw, &body.Bindings); err != nil {
			return fmt.Errorf("解析 bindings 失败: %w", err)
		}
	}
	if visited["vars"] {
		raw, err := readOpsJSONArg(*vars)
		if err != nil {
			return fmt.Errorf("解析 vars 失败: %w", err)
		}
		if err := json.Unmarshal(raw, &body.Vars); err != nil {
			return fmt.Errorf("解析 vars 失败: %w", err)
		}
	}
	if visited["secret-refs"] {
		raw, err := readOpsJSONArg(*secretRefs)
		if err != nil {
			return fmt.Errorf("解析 secret-refs 失败: %w", err)
		}
		if err := json.Unmarshal(raw, &body.SecretRefs); err != nil {
			return fmt.Errorf("解析 secret-refs 失败: %w", err)
		}
	}
	if visited["policy"] {
		raw, err := readOpsJSONArg(*policy)
		if err != nil {
			return fmt.Errorf("解析 policy 失败: %w", err)
		}
		if err := json.Unmarshal(raw, &body.Policy); err != nil {
			return fmt.Errorf("解析 policy 失败: %w", err)
		}
	}
	if visited["rev"] {
		body.Rev = *rev
	}
	if body.Bindings == nil {
		body.Bindings = []ops.Binding{}
	}
	data, _, err := client.do(ctx, http.MethodPut, "/api/ops/profiles/"+url.PathEscape(key), nil, body)
	if err != nil {
		return err
	}
	return printOpsJSON(data)
}

func runOpsPlaybook(ctx context.Context, client *opsGatewayClient, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: silphium ops playbook list|show|validate|confirm|version|create")
	}
	switch args[0] {
	case "list":
		fs := newFlagSet("ops playbook list")
		profile := fs.String("profile", "", "按环境 profile 过滤")
		limit := fs.Int("limit", 0, "每页数量，默认 50，最大 200")
		cursor := fs.String("cursor", "", "分页游标")
		if err := parseSkillArgs(fs, args[1:]); err != nil {
			return err
		}
		if fs.NArg() > 0 {
			return fmt.Errorf("未知参数: %s", strings.Join(fs.Args(), " "))
		}
		q := opsQueryPaging(*limit, *cursor)
		if strings.TrimSpace(*profile) != "" {
			q.Set("profile", strings.TrimSpace(*profile))
		}
		data, _, err := client.do(ctx, http.MethodGet, "/api/ops/playbooks", q, nil)
		if err != nil {
			return err
		}
		return printOpsJSON(data)
	case "show":
		fs := newFlagSet("ops playbook show")
		if err := parseSkillArgs(fs, args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return fmt.Errorf("usage: silphium ops playbook show <key>")
		}
		data, _, err := client.do(ctx, http.MethodGet, "/api/ops/playbooks/"+url.PathEscape(strings.TrimSpace(fs.Arg(0))), nil, nil)
		if err != nil {
			return err
		}
		return printOpsJSON(data)
	case "create":
		fs := newFlagSet("ops playbook create")
		name := fs.String("name", "", "剧本名称")
		description := fs.String("description", "", "剧本描述")
		definition := fs.String("definition", "", "剧本定义 JSON 文件/@文件/-")
		if err := parseSkillArgs(fs, args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return fmt.Errorf("usage: silphium ops playbook create <key> --name <name> --definition <file|->")
		}
		raw, err := readOpsJSONArg(*definition)
		if err != nil {
			return fmt.Errorf("读取 definition 失败: %w", err)
		}
		key := strings.TrimSpace(fs.Arg(0))
		body := map[string]any{
			"key": key, "name": strings.TrimSpace(*name), "description": strings.TrimSpace(*description),
			"definition": raw,
		}
		data, _, err := client.do(ctx, http.MethodPost, "/api/ops/playbooks", nil, body)
		if err != nil {
			return err
		}
		return printOpsJSON(data)
	case "version":
		fs := newFlagSet("ops playbook version")
		definition := fs.String("definition", "", "新版本定义 JSON 文件/@文件/-")
		update := fs.Int("update", 0, "修改指定草稿版本")
		rev := fs.Int("rev", 0, "草稿并发版本号 rev")
		if err := parseSkillArgs(fs, args[1:]); err != nil {
			return err
		}
		if fs.NArg() == 0 || fs.NArg() > 2 {
			return fmt.Errorf("usage: silphium ops playbook version <key> [<draft-version>] [--definition <file|->] [--rev N]")
		}
		key := strings.TrimSpace(fs.Arg(0))
		if fs.NArg() == 2 && *update == 0 {
			v, err := strconv.Atoi(strings.TrimSpace(fs.Arg(1)))
			if err != nil || v <= 0 {
				return fmt.Errorf("version 必须是正整数")
			}
			*update = v
		}
		if strings.TrimSpace(*definition) == "" {
			if *update > 0 {
				return fmt.Errorf("修改版本需要 --definition")
			}
			data, _, err := client.do(ctx, http.MethodGet, "/api/ops/playbooks/"+url.PathEscape(key), nil, nil)
			if err != nil {
				return err
			}
			return printOpsJSON(data)
		}
		raw, err := readOpsJSONArg(*definition)
		if err != nil {
			return fmt.Errorf("读取 definition 失败: %w", err)
		}
		body := map[string]any{"definition": raw}
		var method, path string
		if *update > 0 {
			method = http.MethodPut
			path = fmt.Sprintf("/api/ops/playbooks/%s/versions/%d", url.PathEscape(key), *update)
			if *rev > 0 {
				body["rev"] = *rev
			}
		} else {
			method = http.MethodPost
			path = "/api/ops/playbooks/" + url.PathEscape(key) + "/versions"
		}
		data, _, err := client.do(ctx, method, path, nil, body)
		if err != nil {
			return err
		}
		return printOpsJSON(data)
	case "validate":
		fs := newFlagSet("ops playbook validate")
		profile := fs.String("profile", "", "用指定 profile 检查绑定")
		if err := parseSkillArgs(fs, args[1:]); err != nil {
			return err
		}
		key, version, err := opsPlaybookVersionArgs(fs)
		if err != nil {
			return err
		}
		body := map[string]any{}
		if strings.TrimSpace(*profile) != "" {
			body["profile"] = strings.TrimSpace(*profile)
		}
		path := fmt.Sprintf("/api/ops/playbooks/%s/versions/%d/validate", url.PathEscape(key), version)
		data, _, err := client.do(ctx, http.MethodPost, path, nil, body)
		if err != nil {
			return err
		}
		return printOpsJSON(data)
	case "confirm":
		fs := newFlagSet("ops playbook confirm")
		profile := fs.String("profile", "", "用指定 profile 检查绑定")
		rev := fs.Int("rev", 0, "草稿并发版本号 rev")
		confirmedBy := fs.String("confirmed-by", "", "确认人")
		if err := parseSkillArgs(fs, args[1:]); err != nil {
			return err
		}
		key, version, err := opsPlaybookVersionArgs(fs)
		if err != nil {
			return err
		}
		body := map[string]any{}
		if strings.TrimSpace(*profile) != "" {
			body["profile"] = strings.TrimSpace(*profile)
		}
		if *rev > 0 {
			body["rev"] = *rev
		}
		if strings.TrimSpace(*confirmedBy) != "" {
			body["confirmed_by"] = strings.TrimSpace(*confirmedBy)
		}
		path := fmt.Sprintf("/api/ops/playbooks/%s/versions/%d/confirm", url.PathEscape(key), version)
		data, _, err := client.do(ctx, http.MethodPost, path, nil, body)
		if err != nil {
			return err
		}
		return printOpsJSON(data)
	default:
		return fmt.Errorf("未知 playbook 子命令 %q；可用: list, show, validate, confirm, version, create", args[0])
	}
}

func opsPlaybookVersionArgs(fs *flag.FlagSet) (string, int, error) {
	if fs.NArg() != 2 {
		return "", 0, fmt.Errorf("需要 <key> <version>")
	}
	key := strings.TrimSpace(fs.Arg(0))
	version, err := strconv.Atoi(strings.TrimSpace(fs.Arg(1)))
	if err != nil || version <= 0 {
		return "", 0, fmt.Errorf("version 必须是正整数")
	}
	if key == "" {
		return "", 0, fmt.Errorf("playbook key 不能为空")
	}
	return key, version, nil
}

func runOpsRun(ctx context.Context, client *opsGatewayClient, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: silphium ops run start|status|list|resume|cancel")
	}
	switch args[0] {
	case "start":
		fs := newFlagSet("ops run start")
		playbook := fs.String("playbook", "", "剧本 key")
		version := fs.Int("version", 0, "剧本版本，默认最新已确认版本")
		profile := fs.String("profile", "", "环境 profile key")
		params := fs.String("params", "", "启动参数 JSON 对象，或 @文件/-")
		idempotencyKey := fs.String("idempotency-key", "", "幂等键")
		if err := parseSkillArgs(fs, args[1:]); err != nil {
			return err
		}
		if fs.NArg() == 2 {
			if strings.TrimSpace(*playbook) == "" {
				*playbook = fs.Arg(0)
			}
			if strings.TrimSpace(*profile) == "" {
				*profile = fs.Arg(1)
			}
		} else if fs.NArg() != 0 {
			return fmt.Errorf("usage: silphium ops run start --playbook <key> --profile <key> [--version N] [--params JSON] [--idempotency-key KEY]")
		}
		if strings.TrimSpace(*playbook) == "" || strings.TrimSpace(*profile) == "" {
			return fmt.Errorf("必须提供 --playbook 与 --profile")
		}
		body := map[string]any{
			"playbook": strings.TrimSpace(*playbook),
			"profile":  strings.TrimSpace(*profile),
		}
		if *version > 0 {
			body["version"] = *version
		}
		if strings.TrimSpace(*params) != "" {
			raw, err := readOpsJSONArg(*params)
			if err != nil {
				return fmt.Errorf("解析 params 失败: %w", err)
			}
			var parsed map[string]any
			if err := json.Unmarshal(raw, &parsed); err != nil {
				return fmt.Errorf("params 必须是 JSON 对象: %w", err)
			}
			body["params"] = parsed
		}
		if strings.TrimSpace(*idempotencyKey) != "" {
			body["idempotency_key"] = strings.TrimSpace(*idempotencyKey)
		}
		data, _, err := client.do(ctx, http.MethodPost, "/api/ops/runs", nil, body)
		if err != nil {
			return err
		}
		return printOpsJSON(data)
	case "status":
		fs := newFlagSet("ops run status")
		if err := parseSkillArgs(fs, args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return fmt.Errorf("usage: silphium ops run status <run-id>")
		}
		data, _, err := client.do(ctx, http.MethodGet, "/api/ops/runs/"+url.PathEscape(strings.TrimSpace(fs.Arg(0))), nil, nil)
		if err != nil {
			return err
		}
		return printOpsJSON(data)
	case "list":
		fs := newFlagSet("ops run list")
		profile := fs.String("profile", "", "按 profile 过滤")
		status := fs.String("status", "", "按状态过滤")
		limit := fs.Int("limit", 0, "每页数量，默认 50，最大 200")
		cursor := fs.String("cursor", "", "分页游标")
		if err := parseSkillArgs(fs, args[1:]); err != nil {
			return err
		}
		if fs.NArg() > 0 {
			return fmt.Errorf("未知参数: %s", strings.Join(fs.Args(), " "))
		}
		q := opsQueryPaging(*limit, *cursor)
		if strings.TrimSpace(*profile) != "" {
			q.Set("profile", strings.TrimSpace(*profile))
		}
		if strings.TrimSpace(*status) != "" {
			q.Set("status", strings.TrimSpace(*status))
		}
		data, _, err := client.do(ctx, http.MethodGet, "/api/ops/runs", q, nil)
		if err != nil {
			return err
		}
		return printOpsJSON(data)
	case "resume":
		fs := newFlagSet("ops run resume")
		if err := parseSkillArgs(fs, args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return fmt.Errorf("usage: silphium ops run resume <run-id>")
		}
		data, _, err := client.do(ctx, http.MethodPost, "/api/ops/runs/"+url.PathEscape(strings.TrimSpace(fs.Arg(0)))+"/resume", nil, nil)
		if err != nil {
			return err
		}
		return printOpsJSON(data)
	case "cancel":
		fs := newFlagSet("ops run cancel")
		reason := fs.String("reason", "", "取消原因")
		if err := parseSkillArgs(fs, args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return fmt.Errorf("usage: silphium ops run cancel <run-id> [--reason <reason>]")
		}
		body := map[string]any{}
		if strings.TrimSpace(*reason) != "" {
			body["reason"] = strings.TrimSpace(*reason)
		}
		data, _, err := client.do(ctx, http.MethodPost, "/api/ops/runs/"+url.PathEscape(strings.TrimSpace(fs.Arg(0)))+"/cancel", nil, body)
		if err != nil {
			return err
		}
		return printOpsJSON(data)
	default:
		return fmt.Errorf("未知 run 子命令 %q；可用: start, status, list, resume, cancel", args[0])
	}
}

func runOpsGate(ctx context.Context, client *opsGatewayClient, args []string) error {
	if len(args) == 0 || args[0] != "decide" {
		return fmt.Errorf("usage: silphium ops gate decide <gate-id> --decision approve|reject [--reason <reason>]")
	}
	fs := newFlagSet("ops gate decide")
	decision := fs.String("decision", "", "approve 或 reject")
	approve := fs.Bool("approve", false, "批准")
	reject := fs.Bool("reject", false, "拒绝")
	reason := fs.String("reason", "", "决定原因")
	if err := parseSkillArgs(fs, args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: silphium ops gate decide <gate-id> --decision approve|reject [--reason <reason>]")
	}
	visited := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { visited[f.Name] = true })
	dec := strings.ToLower(strings.TrimSpace(*decision))
	if *approve && *reject {
		return fmt.Errorf("--approve 与 --reject 不能同时使用")
	}
	if dec == "" {
		switch {
		case visited["approve"] && *approve:
			dec = "approve"
		case visited["reject"] && *reject:
			dec = "reject"
		default:
			return fmt.Errorf("必须显式指定 --decision approve|reject，或 --approve / --reject")
		}
	} else {
		if dec != "approve" && dec != "approved" && dec != "reject" && dec != "rejected" {
			return fmt.Errorf("decision 必须是 approve 或 reject")
		}
		if visited["approve"] && *approve != (dec == "approve" || dec == "approved") {
			return fmt.Errorf("--decision 与 --approve 冲突")
		}
		if visited["reject"] && *reject != (dec == "reject" || dec == "rejected") {
			return fmt.Errorf("--decision 与 --reject 冲突")
		}
	}
	body := map[string]any{"decision": dec}
	if strings.TrimSpace(*reason) != "" {
		body["reason"] = strings.TrimSpace(*reason)
	}
	data, _, err := client.do(ctx, http.MethodPost, "/api/ops/gates/"+url.PathEscape(strings.TrimSpace(fs.Arg(0)))+"/decide", nil, body)
	if err != nil {
		return err
	}
	return printOpsJSON(data)
}

func runOpsEvidence(ctx context.Context, client *opsGatewayClient, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: silphium ops evidence list|show")
	}
	switch args[0] {
	case "list":
		fs := newFlagSet("ops evidence list")
		limit := fs.Int("limit", 0, "每页数量，默认 50，最大 200")
		cursor := fs.String("cursor", "", "分页游标")
		if err := parseSkillArgs(fs, args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return fmt.Errorf("usage: silphium ops evidence list <run-id> [--limit N] [--cursor C]")
		}
		data, _, err := client.do(ctx, http.MethodGet, "/api/ops/runs/"+url.PathEscape(strings.TrimSpace(fs.Arg(0)))+"/evidence", opsQueryPaging(*limit, *cursor), nil)
		if err != nil {
			return err
		}
		return printOpsJSON(data)
	case "show":
		fs := newFlagSet("ops evidence show")
		limit := fs.Int("limit", 0, "字节数，默认 16384")
		cursor := fs.String("cursor", "", "内容偏移游标")
		if err := parseSkillArgs(fs, args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return fmt.Errorf("usage: silphium ops evidence show <evidence-id> [--limit N] [--cursor C]")
		}
		q := url.Values{}
		if *limit > 0 {
			q.Set("limit", strconv.Itoa(*limit))
		}
		if strings.TrimSpace(*cursor) != "" {
			q.Set("cursor", strings.TrimSpace(*cursor))
		}
		data, _, err := client.do(ctx, http.MethodGet, "/api/ops/evidence/"+url.PathEscape(strings.TrimSpace(fs.Arg(0))), q, nil)
		if err != nil {
			return err
		}
		return printOpsJSON(data)
	default:
		return fmt.Errorf("未知 evidence 子命令 %q；可用: list, show", args[0])
	}
}

func runOpsEvent(ctx context.Context, client *opsGatewayClient, args []string) error {
	if len(args) == 0 || args[0] != "list" {
		return fmt.Errorf("usage: silphium ops event list [<run-id>] [--kind K] [--limit N] [--cursor C]")
	}
	fs := newFlagSet("ops event list")
	kind := fs.String("kind", "", "按事件类型过滤")
	limit := fs.Int("limit", 0, "每页数量，默认 50，最大 200")
	cursor := fs.String("cursor", "", "分页游标")
	if err := parseSkillArgs(fs, args[1:]); err != nil {
		return err
	}
	if fs.NArg() > 1 {
		return fmt.Errorf("usage: silphium ops event list [<run-id>] [--kind K] [--limit N] [--cursor C]")
	}
	q := opsQueryPaging(*limit, *cursor)
	if strings.TrimSpace(*kind) != "" {
		q.Set("kind", strings.TrimSpace(*kind))
	}
	path := "/api/ops/events"
	if fs.NArg() == 1 {
		runID := strings.TrimSpace(fs.Arg(0))
		path = "/api/ops/runs/" + url.PathEscape(runID) + "/events"
	}
	data, _, err := client.do(ctx, http.MethodGet, path, q, nil)
	if err != nil {
		return err
	}
	return printOpsJSON(data)
}
