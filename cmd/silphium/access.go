package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/eomecon/silphium/internal/access"
	"github.com/eomecon/silphium/internal/service"
)

const (
	accessActorHeader = "X-Silphium-Actor"
	accessTraceHeader = "X-Silphium-Trace"
)

type accessGatewayClient struct {
	baseURL string
	token   string
	trace   access.TraceContext
	http    *http.Client
}

type accessAPIError struct {
	Message string
	Kind    string
	Status  int
	Session *access.Session
}

func (e *accessAPIError) Error() string {
	if e == nil {
		return ""
	}
	if e.Kind != "" {
		return fmt.Sprintf("%s (%s)", e.Message, e.Kind)
	}
	return e.Message
}

func newAccessGatewayClient(trace access.TraceContext) (*accessGatewayClient, error) {
	cfg, err := service.LoadConfig(service.ConfigPath())
	if err != nil {
		return nil, fmt.Errorf("加载配置失败: %w", err)
	}
	return newAccessGatewayClientForConfig(trace, cfg.Gateway.BaseURL(), cfg.Gateway.Token), nil
}

func newAccessGatewayClientForConfig(trace access.TraceContext, baseURL, token string) *accessGatewayClient {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = "http://127.0.0.1:20188"
	}
	if strings.TrimSpace(trace.Actor) == "" {
		trace.Actor = "cli"
	}
	return &accessGatewayClient{
		baseURL: base, token: token, trace: trace,
		http: &http.Client{Timeout: 0},
	}
}

func (c *accessGatewayClient) do(ctx context.Context, method, path string, query url.Values, body any) ([]byte, error) {
	target := c.baseURL + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("编码请求失败: %w", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("X-Silphium-Token", c.token)
	}
	if strings.TrimSpace(c.trace.Actor) != "" {
		req.Header.Set(accessActorHeader, c.trace.Actor)
	}
	if raw, err := json.Marshal(c.trace); err == nil {
		req.Header.Set(accessTraceHeader, string(raw))
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var payload struct {
			Error   string          `json:"error"`
			Kind    string          `json:"kind"`
			Session *access.Session `json:"session"`
		}
		if json.Unmarshal(data, &payload) == nil && payload.Error != "" {
			return nil, &accessAPIError{
				Message: payload.Error, Kind: payload.Kind,
				Status: resp.StatusCode, Session: payload.Session,
			}
		}
		msg := access.NewRedactor().Redact(strings.TrimSpace(string(data)))
		msg = strings.ToValidUTF8(msg, "")
		if len(msg) > 2048 {
			msg = msg[:2048] + "..."
		}
		if msg == "" {
			msg = resp.Status
		}
		return nil, &accessAPIError{Message: msg, Status: resp.StatusCode}
	}
	return data, nil
}

func runAccess(args []string) error {
	if len(args) == 0 {
		accessUsage()
		return nil
	}
	switch args[0] {
	case "help", "-h", "--help":
		accessUsage()
		return nil
	case "target":
		return runAccessTarget(args[1:])
	case "gateway":
		return runAccessGateway(args[1:])
	case "account":
		return runAccessAccount(args[1:])
	case "grant":
		return runAccessGrant(args[1:])
	case "exec":
		return runAccessExec(args[1:])
	case "sftp":
		return runAccessSFTP(args[1:])
	case "sessions":
		return runAccessSessions(args[1:])
	case "show":
		return runAccessShow(args[1:])
	case "events":
		return runAccessEvents(args[1:])
	case "recording":
		return runAccessRecording(args[1:])
	case "approve":
		return runAccessDecision("approve", args[1:])
	case "reject":
		return runAccessDecision("reject", args[1:])
	case "cancel":
		return runAccessDecision("cancel", args[1:])
	case "trust":
		return runAccessTrust(args[1:])
	case "mcp":
		return runAccessMCP(args[1:])
	default:
		return fmt.Errorf("未知 access 子命令: %s", args[0])
	}
}

func accessUsage() {
	_, _ = fmt.Fprint(os.Stderr, `silphium access 用法:

  target   list [--ci <cmdb ci key>] [--project <p>] [--env <e>] [--kind ssh|db|k8s] [--q <text>] [--json] | add --key <key> [--kind ssh|db|k8s] [--address <host>] [--port <port>] [--engine mysql|postgres|clickhouse|mssql|sqlite|surrealdb|trino|redis --database <name>] [--kube-context <ctx>] [--tls] [--gateway-key <gateway>] [--ci <cmdb ci key>]
  gateway  list | add --key <key> --address <host> [--port 22] --username <user> --auth-type ssh_key|password --secret-ref <ref>
  account  list [--target <target>] | add --key <key> --target <target> --auth password|ssh_key|db_password|db_token|kubeconfig [--username <user>] --secret-ref <ref>
  grant    list [--target <target>] | add --key <key> --target <target> --effect read|write|destructive [--argv-allow '["cmd","arg"]'] [--allow-shell] [--allow-pty] [--allow-sftp] [--query-allow <regex>] [--query-deny <regex>] [--kube-namespaces ns1,ns2|*] [--kube-resources pods,deployments] [--kube-verbs get,list] [--kube-deny <regex>] [--require-approval]
  exec     --target <target> [--account <key>] [--effect read|write|destructive] [--timeout <sec>] [--query '<SQL>'] [--k8s-verb get|list|create|update|patch|delete|logs|exec|port-forward --k8s-resource <resource> --namespace <ns> --name <name> [--container <c>] [--port <p>] [--path <p>] [--patch-type merge|strategic|json] [--body '<json>'] [-- <command...>]] [--interactive] [--shell] [--input <file|->] [-- <argv...>]
  sftp     --target <target> --op list|stat|download|upload|mkdir|remove|rename --path <remote> [--to <remote>] [--file <local>] [--effect ...]
  sessions [--target <target>] [--status <status>] [--trace <session>] [--limit 50]
  show <session_key>
  events <session_key>
  recording <session_key>
  approve <session_key> [--comment <text>]
  reject <session_key> [--reason <text>]
  cancel <session_key> [--reason <text>]
  trust <session_key>
  mcp

secret_ref 仅保存引用：env://NAME、keychain://service/account、encrypted-file:///abs/path、cmdb://<ci-key>/<name>。
密钥值不会通过命令行参数传入，也不会出现在事件或录像中。
首次连接的主机密钥默认拒绝：先 "silphium access show <session_key>" 核对指纹，再 "silphium access trust <session_key>" 后重试。
需要审批的命令会等待人工处理：另开终端执行 "silphium access sessions --status waiting_approval" 后 "approve" 或 "reject"。
"access mcp" 只暴露列出目标、执行、查看会话/事件，不暴露审批与信任主机密钥。
`)
}

type accessStringList []string

func (a *accessStringList) String() string { return strings.Join(*a, ",") }
func (a *accessStringList) Set(v string) error {
	*a = append(*a, v)
	return nil
}

func validateAccessSecretRef(ref string) error {
	ref = strings.TrimSpace(ref)
	for _, prefix := range []string{"env://", "keychain://", "encrypted-file://", "cmdb://"} {
		if strings.HasPrefix(ref, prefix) && len(ref) > len(prefix) {
			return nil
		}
	}
	return fmt.Errorf("--secret-ref 必须使用 env://、keychain://、encrypted-file:// 或 cmdb://")
}

func printAccessJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

func runAccessGateway(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("用法: silphium access gateway list|add")
	}
	switch args[0] {
	case "list":
		fs := newFlagSet("access gateway list")
		jsonOut := fs.Bool("json", false, "输出 JSON")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		client, err := newAccessGatewayClient(access.TraceContext{Actor: "cli"})
		if err != nil {
			return err
		}
		data, err := client.do(context.Background(), http.MethodGet, "/api/access/gateways", nil, nil)
		if err != nil {
			return err
		}
		var resp struct {
			Items []access.Gateway `json:"items"`
		}
		if err := json.Unmarshal(data, &resp); err != nil {
			return err
		}
		if *jsonOut {
			return printAccessJSON(resp.Items)
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "KEY\tADDRESS\tPORT\tUSER\tAUTH\tENABLED\tNAME")
		for _, gw := range resp.Items {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\t%t\t%s\n",
				gw.Key, gw.Address, gw.Port, gw.Username, gw.AuthType, gw.Enabled, gw.Name)
		}
		return tw.Flush()
	case "add":
		fs := newFlagSet("access gateway add")
		key := fs.String("key", "", "gateway key")
		name := fs.String("name", "", "display name")
		address := fs.String("address", "", "hostname or IP")
		port := fs.Int("port", 22, "port")
		username := fs.String("username", "", "SSH username")
		authType := fs.String("auth-type", "ssh_key", "ssh_key|password")
		secretRef := fs.String("secret-ref", "", "secret reference")
		enabled := fs.Bool("enabled", true, "enabled")
		jsonOut := fs.Bool("json", false, "输出 JSON")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if strings.TrimSpace(*key) == "" || strings.TrimSpace(*address) == "" || strings.TrimSpace(*secretRef) == "" {
			return fmt.Errorf("--key、--address 和 --secret-ref 必填")
		}
		if err := validateAccessSecretRef(*secretRef); err != nil {
			return err
		}
		client, err := newAccessGatewayClient(access.TraceContext{Actor: "cli"})
		if err != nil {
			return err
		}
		body := map[string]any{
			"key": *key, "name": *name, "address": *address, "port": *port,
			"username": *username, "auth_type": *authType, "secret_ref": *secretRef,
			"enabled": *enabled,
		}
		data, err := client.do(context.Background(), http.MethodPost, "/api/access/gateways", nil, body)
		if err != nil {
			return err
		}
		var gateway access.Gateway
		if err := json.Unmarshal(data, &gateway); err != nil {
			return err
		}
		if *jsonOut {
			return printAccessJSON(gateway)
		}
		fmt.Printf("gateway: %s (%s@%s:%d %s) enabled=%t\n",
			gateway.Key, gateway.Username, gateway.Address, gateway.Port, gateway.AuthType, gateway.Enabled)
		return nil
	default:
		return fmt.Errorf("未知 gateway 子命令: %s", args[0])
	}
}

func runAccessTarget(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("用法: silphium access target list|add")
	}
	switch args[0] {
	case "list":
		fs := newFlagSet("access target list")
		ci := fs.String("ci", "", "只返回绑定到该 CMDB CI 的 target")
		project := fs.String("project", "", "按 project 过滤")
		envName := fs.String("env", "", "按 env 过滤")
		kind := fs.String("kind", "", "按 kind 过滤 (ssh|db|k8s)")
		q := fs.String("q", "", "按 key / name / address 子串搜索")
		jsonOut := fs.Bool("json", false, "输出 JSON")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		client, err := newAccessGatewayClient(access.TraceContext{Actor: "cli"})
		if err != nil {
			return err
		}
		query := url.Values{}
		for k, v := range map[string]string{"ci": *ci, "project": *project, "env": *envName, "kind": *kind, "q": *q} {
			if v = strings.TrimSpace(v); v != "" {
				query.Set(k, v)
			}
		}
		data, err := client.do(context.Background(), http.MethodGet, "/api/access/targets", query, nil)
		if err != nil {
			return err
		}
		var resp struct {
			Items []access.Target `json:"items"`
		}
		if err := json.Unmarshal(data, &resp); err != nil {
			return err
		}
		if *jsonOut {
			return printAccessJSON(resp.Items)
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "KEY\tKIND\tADDRESS\tPORT\tENABLED\tNAME")
		for _, t := range resp.Items {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%t\t%s\n", t.Key, t.Kind, t.Address, t.Port, t.Enabled, t.Name)
		}
		return tw.Flush()
	case "add":
		fs := newFlagSet("access target add")
		key := fs.String("key", "", "target key")
		kind := fs.String("kind", "ssh", "target kind (ssh|db|k8s)")
		name := fs.String("name", "", "display name")
		project := fs.String("project", "", "project")
		envName := fs.String("env", "", "environment")
		address := fs.String("address", "", "hostname or IP (optional for k8s, overrides kubeconfig server)")
		port := fs.Int("port", 0, "port (default 22/5432/3306 by kind/engine)")
		engine := fs.String("engine", "", "DB engine (mysql|postgres|clickhouse|mssql|sqlite|surrealdb|trino|redis)")
		database := fs.String("database", "", "DB name")
		kubeContext := fs.String("kube-context", "", "kubeconfig context name (default kubeconfig current-context)")
		tls := fs.Bool("tls", false, "require TLS to DB")
		gatewayKey := fs.String("gateway-key", "", "jump gateway key")
		enabled := fs.Bool("enabled", true, "enabled")
		ciKey := fs.String("ci", "", "同时绑定到 CMDB CI（ci_key）")
		jsonOut := fs.Bool("json", false, "输出 JSON")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *key == "" || (*address == "" && !strings.EqualFold(strings.TrimSpace(*kind), "k8s")) {
			return fmt.Errorf("--key 必填；非 k8s 目标还需要 --address")
		}
		client, err := newAccessGatewayClient(access.TraceContext{Actor: "cli"})
		if err != nil {
			return err
		}
		body := map[string]any{
			"key": *key, "kind": *kind, "name": *name, "project": *project, "env": *envName,
			"address": *address, "port": *port, "engine": *engine, "database": *database,
			"kube_context": *kubeContext, "tls": *tls, "gateway_key": *gatewayKey, "enabled": *enabled,
		}
		if strings.TrimSpace(*ciKey) != "" {
			body["ci_key"] = strings.TrimSpace(*ciKey)
		}
		data, err := client.do(context.Background(), http.MethodPost, "/api/access/targets", nil, body)
		if err != nil {
			return err
		}
		var target access.Target
		if err := json.Unmarshal(data, &target); err != nil {
			return err
		}
		if *jsonOut {
			return printAccessJSON(target)
		}
		fmt.Printf("target: %s (%s %s:%d) enabled=%t\n", target.Key, target.Kind, target.Address, target.Port, target.Enabled)
		return nil
	default:
		return fmt.Errorf("未知 target 子命令: %s", args[0])
	}
}

func runAccessAccount(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("用法: silphium access account list|add")
	}
	switch args[0] {
	case "list":
		fs := newFlagSet("access account list")
		target := fs.String("target", "", "按 target 过滤")
		jsonOut := fs.Bool("json", false, "输出 JSON")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		client, err := newAccessGatewayClient(access.TraceContext{Actor: "cli"})
		if err != nil {
			return err
		}
		q := url.Values{}
		if strings.TrimSpace(*target) != "" {
			q.Set("target", strings.TrimSpace(*target))
		}
		data, err := client.do(context.Background(), http.MethodGet, "/api/access/accounts", q, nil)
		if err != nil {
			return err
		}
		var resp struct {
			Items []access.Account `json:"items"`
		}
		if err := json.Unmarshal(data, &resp); err != nil {
			return err
		}
		if *jsonOut {
			return printAccessJSON(resp.Items)
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "KEY\tTARGET\tAUTH\tUSERNAME\tSECRET_REF\tDEFAULT\tENABLED")
		for _, a := range resp.Items {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%t\t%t\n", a.Key, a.TargetKey, a.AuthType, a.Username, a.SecretRef, a.Default, a.Enabled)
		}
		return tw.Flush()
	case "add":
		fs := newFlagSet("access account add")
		key := fs.String("key", "", "account key")
		target := fs.String("target", "", "target key")
		authType := fs.String("auth", "password", "password|ssh_key|db_password|db_token|kubeconfig")
		username := fs.String("username", "", "username (not required for kubeconfig)")
		secretRef := fs.String("secret-ref", "", "env://, keychain://, encrypted-file:// or cmdb:// ref")
		isDefault := fs.Bool("default", false, "default account for target")
		enabled := fs.Bool("enabled", true, "enabled")
		jsonOut := fs.Bool("json", false, "输出 JSON")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *key == "" || *target == "" || *secretRef == "" {
			return fmt.Errorf("--key、--target 和 --secret-ref 必填")
		}
		if err := validateAccessSecretRef(*secretRef); err != nil {
			return err
		}
		client, err := newAccessGatewayClient(access.TraceContext{Actor: "cli"})
		if err != nil {
			return err
		}
		body := map[string]any{
			"key": *key, "target_key": *target, "auth_type": *authType, "username": *username,
			"secret_ref": *secretRef, "default": *isDefault, "enabled": *enabled,
		}
		data, err := client.do(context.Background(), http.MethodPost, "/api/access/accounts", nil, body)
		if err != nil {
			return err
		}
		var account access.Account
		if err := json.Unmarshal(data, &account); err != nil {
			return err
		}
		if *jsonOut {
			return printAccessJSON(account)
		}
		fmt.Printf("account: %s target=%s auth=%s user=%s secret_ref=%s default=%t\n",
			account.Key, account.TargetKey, account.AuthType, account.Username, account.SecretRef, account.Default)
		return nil
	default:
		return fmt.Errorf("未知 account 子命令: %s", args[0])
	}
}

func runAccessGrant(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("用法: silphium access grant list|add")
	}
	switch args[0] {
	case "list":
		fs := newFlagSet("access grant list")
		target := fs.String("target", "", "按 target 过滤")
		jsonOut := fs.Bool("json", false, "输出 JSON")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		client, err := newAccessGatewayClient(access.TraceContext{Actor: "cli"})
		if err != nil {
			return err
		}
		q := url.Values{}
		if strings.TrimSpace(*target) != "" {
			q.Set("target", strings.TrimSpace(*target))
		}
		data, err := client.do(context.Background(), http.MethodGet, "/api/access/grants", q, nil)
		if err != nil {
			return err
		}
		var resp struct {
			Items []access.Grant `json:"items"`
		}
		if err := json.Unmarshal(data, &resp); err != nil {
			return err
		}
		if *jsonOut {
			return printAccessJSON(resp.Items)
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "KEY\tTARGET\tACCOUNT\tPROFILE\tEFFECT\tAPPROVAL\tENABLED")
		for _, g := range resp.Items {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%t\t%t\n", g.Key, g.TargetKey, g.AccountKey, g.ProfileKey, g.Effect, g.RequireApproval, g.Enabled)
		}
		return tw.Flush()
	case "add":
		fs := newFlagSet("access grant add")
		key := fs.String("key", "", "grant key")
		target := fs.String("target", "", "target key")
		account := fs.String("account", "", "account key (empty = any)")
		profile := fs.String("profile", "", "profile key (empty = any)")
		effect := fs.String("effect", "read", "read|write|destructive")
		var allowValues, denyValues accessStringList
		var queryAllow, queryDeny accessStringList
		var kubeNamespaces, kubeResources, kubeVerbs, kubeDeny accessStringList
		fs.Var(&allowValues, "argv-allow", `argv prefix JSON, e.g. '["systemctl","status"]' (repeatable)`)
		fs.Var(&denyValues, "argv-deny", "argv deny regex (repeatable)")
		fs.Var(&queryAllow, "query-allow", "SQL allow regex against normalized query (repeatable)")
		fs.Var(&queryDeny, "query-deny", "SQL deny regex against normalized query (repeatable)")
		fs.Var(&kubeNamespaces, "kube-namespaces", "Kubernetes namespaces allowed: comma list or * (repeatable)")
		fs.Var(&kubeResources, "kube-resources", "Kubernetes resources allowed: comma list or * (repeatable)")
		fs.Var(&kubeVerbs, "kube-verbs", "Kubernetes verbs allowed: comma list or * (repeatable)")
		fs.Var(&kubeDeny, "kube-deny", "Kubernetes deny regex against 'verb resource namespace' (repeatable)")
		requireApproval := fs.Bool("require-approval", false, "require human approval")
		allowPTY := fs.Bool("allow-pty", false, "allow interactive PTY exec")
		allowShell := fs.Bool("allow-shell", false, "allow interactive shell")
		allowSFTP := fs.Bool("allow-sftp", false, "allow SFTP operations")
		enabled := fs.Bool("enabled", true, "enabled")
		jsonOut := fs.Bool("json", false, "输出 JSON")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *key == "" || *target == "" {
			return fmt.Errorf("--key 和 --target 必填")
		}
		allow := make([][]string, 0, len(allowValues))
		for _, raw := range allowValues {
			var prefix []string
			if err := json.Unmarshal([]byte(raw), &prefix); err != nil {
				return fmt.Errorf("--argv-allow 需要 JSON 字符串数组: %w", err)
			}
			allow = append(allow, prefix)
		}
		client, err := newAccessGatewayClient(access.TraceContext{Actor: "cli"})
		if err != nil {
			return err
		}
		body := map[string]any{
			"key": *key, "target_key": *target, "account_key": *account, "profile_key": *profile,
			"effect": *effect, "argv_allow": allow, "argv_deny": []string(denyValues),
			"query_allow": []string(queryAllow), "query_deny": []string(queryDeny),
			"kube_namespaces": splitAccessList(kubeNamespaces), "kube_resources": splitAccessList(kubeResources),
			"kube_verbs": splitAccessList(kubeVerbs), "kube_deny": []string(kubeDeny),
			"allow_pty": *allowPTY, "allow_shell": *allowShell, "allow_sftp": *allowSFTP,
			"require_approval": *requireApproval, "enabled": *enabled,
		}
		data, err := client.do(context.Background(), http.MethodPost, "/api/access/grants", nil, body)
		if err != nil {
			return err
		}
		var grant access.Grant
		if err := json.Unmarshal(data, &grant); err != nil {
			return err
		}
		if *jsonOut {
			return printAccessJSON(grant)
		}
		fmt.Printf("grant: %s target=%s effect=%s allow=%v deny=%v query_allow=%v query_deny=%v kube_ns=%v kube_res=%v kube_verbs=%v kube_deny=%v pty=%t shell=%t sftp=%t approval=%t\n",
			grant.Key, grant.TargetKey, grant.Effect, grant.ArgvAllow, grant.ArgvDeny,
			grant.QueryAllow, grant.QueryDeny, grant.KubeNamespaces, grant.KubeResources,
			grant.KubeVerbs, grant.KubeDeny, grant.AllowPTY, grant.AllowShell, grant.AllowSFTP, grant.RequireApproval)
		return nil
	default:
		return fmt.Errorf("未知 grant 子命令: %s", args[0])
	}
}

func runAccessExec(args []string) error {
	fs := newFlagSet("access exec")
	target := fs.String("target", "", "target key")
	account := fs.String("account", "", "account key")
	effect := fs.String("effect", "", "read|write|destructive（默认按操作/SQL 推导）")
	timeout := fs.Int("timeout", 0, "命令或 SQL 超时秒数")
	query := fs.String("query", "", "数据库 SQL 查询（仅 DB target）")
	k8sVerb := fs.String("k8s-verb", "", "Kubernetes verb: get|list|create|update|patch|delete|logs|exec|port-forward")
	k8sResource := fs.String("k8s-resource", "", "Kubernetes resource, e.g. pods、deployments、services")
	k8sGroup := fs.String("k8s-group", "", "Kubernetes API group (default core/v1)")
	k8sVersion := fs.String("k8s-version", "", "Kubernetes API version (default v1)")
	namespace := fs.String("namespace", "", "Kubernetes namespace (default default)")
	name := fs.String("name", "", "Kubernetes resource name")
	container := fs.String("container", "", "Kubernetes container")
	port := fs.Int("port", 0, "Kubernetes port-forward port")
	k8sPath := fs.String("path", "", "Kubernetes port-forward HTTP path")
	patchType := fs.String("patch-type", "", "Kubernetes patch type: merge|strategic|json")
	body := fs.String("body", "", "Kubernetes JSON body for create/update/patch")
	interactive := fs.Bool("interactive", false, "分配 PTY")
	shell := fs.Bool("shell", false, "启动交互式 shell（通过 --input 提供输入）")
	inputPath := fs.String("input", "", "标准输入内容文件，- 表示 stdin")
	jsonOut := fs.Bool("json", false, "输出完整 JSON")
	trace := access.TraceContext{Actor: "cli"}
	fs.StringVar(&trace.Actor, "actor", "cli", "actor recorded in audit events")
	fs.StringVar(&trace.SessionID, "session", "", "trace session id")
	fs.StringVar(&trace.TurnID, "turn", "", "trace turn id")
	fs.StringVar(&trace.RunID, "run", "", "trace run id")
	fs.StringVar(&trace.StepID, "step", "", "trace step id")
	fs.StringVar(&trace.ProfileKey, "profile", "", "profile key")
	if err := fs.Parse(args); err != nil {
		return err
	}
	argv := fs.Args()
	if strings.TrimSpace(*target) == "" {
		return fmt.Errorf("--target 必填；用法: silphium access exec --target <target> -- <argv...> 或 --query '<SQL>'")
	}
	var k8sReq *access.K8sRequest
	if strings.TrimSpace(*k8sVerb) != "" {
		if len(argv) > 0 && !strings.EqualFold(strings.TrimSpace(*k8sVerb), access.KubeVerbExec) {
			return fmt.Errorf("仅 k8s exec 支持在 -- 后提交 command")
		}
		if strings.TrimSpace(*query) != "" || *shell || *interactive || strings.TrimSpace(*inputPath) != "" {
			return fmt.Errorf("--k8s-verb 模式不接受 --query、--input、--shell 或 --interactive")
		}
		bodyText, berr := readAccessBody(*body)
		if berr != nil {
			return berr
		}
		k8sReq = &access.K8sRequest{
			Verb: *k8sVerb, Resource: *k8sResource, APIGroup: *k8sGroup, APIVersion: *k8sVersion,
			Namespace: *namespace, Name: *name, Container: *container, Command: argv,
			Port: *port, Path: *k8sPath, PatchType: *patchType, Body: bodyText,
		}
		argv = nil
	} else if strings.TrimSpace(*query) != "" {
		if len(argv) > 0 || *shell || *interactive || strings.TrimSpace(*inputPath) != "" {
			return fmt.Errorf("--query 模式不接受 argv、--shell、--interactive 或 --input")
		}
	} else {
		if *shell && len(argv) > 0 {
			return fmt.Errorf("--shell 模式不接受 argv")
		}
		if !*shell && len(argv) == 0 {
			return fmt.Errorf("缺少要执行的命令；用法: silphium access exec --target <target> -- <argv...> 或 --query '<SQL>' 或 --k8s-verb <verb> --k8s-resource <resource>")
		}
	}
	input, err := readAccessInput(*inputPath)
	if err != nil {
		return err
	}
	client, err := newAccessGatewayClient(trace)
	if err != nil {
		return err
	}
	req := access.ExecRequest{
		TargetKey: *target, AccountKey: *account, Argv: argv, Effect: *effect,
		TimeoutSec: *timeout, Interactive: *interactive, Shell: *shell, Input: input,
		Query: *query, K8s: k8sReq,
	}
	data, err := client.do(context.Background(), http.MethodPost, "/api/access/exec", nil, req)
	if err != nil {
		return formatAccessExecError(err)
	}
	var result access.ExecResult
	if err := json.Unmarshal(data, &result); err != nil {
		return fmt.Errorf("解析执行结果失败: %w", err)
	}
	if *jsonOut {
		if err := printAccessJSON(result); err != nil {
			return err
		}
	} else {
		printExecSummary(result)
		if result.Stdout != "" {
			_, _ = os.Stdout.WriteString(result.Stdout)
		}
		if result.Stderr != "" {
			_, _ = os.Stderr.WriteString(result.Stderr)
		}
	}
	if result.ExitCode != 0 {
		return fmt.Errorf("命令退出码 %d（session %s）", result.ExitCode, result.Session.Key)
	}
	return nil
}

func readAccessBody(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil
	}
	if strings.HasPrefix(value, "@") {
		data, err := os.ReadFile(strings.TrimPrefix(value, "@"))
		if err != nil {
			return "", fmt.Errorf("读取 --body 文件失败: %w", err)
		}
		return strings.TrimSpace(string(data)), nil
	}
	return value, nil
}

func splitAccessList(values []string) []string {
	out := make([]string, 0, len(values))
	for _, raw := range values {
		for _, item := range strings.Split(raw, ",") {
			item = strings.TrimSpace(item)
			if item != "" {
				out = append(out, item)
			}
		}
	}
	return out
}

func readAccessInput(path string) ([]byte, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	if path == "-" {
		return io.ReadAll(io.LimitReader(os.Stdin, 16<<20))
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取 --input 失败: %w", err)
	}
	return data, nil
}

func runAccessSFTP(args []string) error {
	fs := newFlagSet("access sftp")
	target := fs.String("target", "", "target key")
	account := fs.String("account", "", "account key")
	op := fs.String("op", "", "list|stat|download|upload|mkdir|remove|rename")
	remotePath := fs.String("path", "", "remote path")
	remoteTo := fs.String("to", "", "rename target path")
	file := fs.String("file", "", "local file path（upload 读取，download 写入；- 表示 stdin/stdout）")
	effect := fs.String("effect", "", "read|write|destructive（默认按操作推导）")
	timeout := fs.Int("timeout", 0, "操作超时秒数")
	jsonOut := fs.Bool("json", false, "输出完整 JSON")
	trace := access.TraceContext{Actor: "cli"}
	fs.StringVar(&trace.Actor, "actor", "cli", "actor recorded in audit events")
	fs.StringVar(&trace.SessionID, "session", "", "trace session id")
	fs.StringVar(&trace.TurnID, "turn", "", "trace turn id")
	fs.StringVar(&trace.RunID, "run", "", "trace run id")
	fs.StringVar(&trace.StepID, "step", "", "trace step id")
	fs.StringVar(&trace.ProfileKey, "profile", "", "profile key")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*target) == "" || strings.TrimSpace(*op) == "" || strings.TrimSpace(*remotePath) == "" {
		return fmt.Errorf("--target、--op 和 --path 必填")
	}
	req := access.ExecRequest{
		TargetKey: *target, AccountKey: *account, Effect: *effect, TimeoutSec: *timeout,
		SFTP: true, SFTPOp: *op, RemotePath: *remotePath, RemotePathTo: *remoteTo,
	}
	if strings.EqualFold(*op, "upload") {
		content, err := readAccessInput(*file)
		if err != nil {
			return err
		}
		if len(content) == 0 {
			return fmt.Errorf("upload 需要 --file")
		}
		req.Content = content
	}
	client, err := newAccessGatewayClient(trace)
	if err != nil {
		return err
	}
	data, err := client.do(context.Background(), http.MethodPost, "/api/access/exec", nil, req)
	if err != nil {
		return formatAccessExecError(err)
	}
	var result access.ExecResult
	if err := json.Unmarshal(data, &result); err != nil {
		return fmt.Errorf("解析 SFTP 结果失败: %w", err)
	}
	if *jsonOut {
		if err := printAccessJSON(result); err != nil {
			return err
		}
		return nil
	}
	printExecSummary(result)
	if result.SFTP == nil {
		return nil
	}
	if result.SFTP.Operation == "download" && !strings.EqualFold(*file, "-") && strings.TrimSpace(*file) != "" {
		if err := os.WriteFile(*file, result.SFTP.Content, 0o600); err != nil {
			return fmt.Errorf("写入下载文件失败: %w", err)
		}
		fmt.Printf("sftp download: %s -> %s (%d bytes)\n", result.SFTP.Path, *file, result.SFTP.Size)
		return nil
	}
	if result.SFTP.Operation == "download" {
		_, _ = os.Stdout.Write(result.SFTP.Content)
		return nil
	}
	printSFTPResult(result.SFTP)
	return nil
}

func printSFTPResult(res *access.SFTPResult) {
	if res == nil {
		return
	}
	switch res.Operation {
	case "list":
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "NAME\tSIZE\tMODE\tMODIFIED\tPATH")
		for _, e := range res.Entries {
			_, _ = fmt.Fprintf(tw, "%s\t%d\t%o\t%s\t%s\n",
				e.Name, e.Size, e.Mode, e.ModTime.Local().Format(time.RFC3339), e.Path)
		}
		_ = tw.Flush()
		if res.Truncated {
			_, _ = fmt.Fprintln(os.Stderr, "sftp list: truncated")
		}
	case "stat":
		if res.Entry != nil {
			fmt.Printf("sftp stat: %s size=%d mode=%o dir=%t symlink=%t modified=%s\n",
				res.Path, res.Entry.Size, res.Entry.Mode, res.Entry.Directory, res.Entry.Symlink,
				res.Entry.ModTime.Local().Format(time.RFC3339))
		}
	case "upload":
		fmt.Printf("sftp upload: %s (%d bytes sha256=%s)\n", res.Path, res.Size, res.SHA256)
	case "rename":
		fmt.Printf("sftp rename: %s -> %s\n", res.Path, res.PathTo)
	default:
		fmt.Printf("sftp %s: %s\n", res.Operation, res.Path)
	}
}

func formatAccessExecError(err error) error {
	var apiErr *accessAPIError
	if !errors.As(err, &apiErr) || apiErr.Session == nil {
		return err
	}
	s := apiErr.Session
	var b strings.Builder
	fmt.Fprintf(&b, "%s", apiErr.Error())
	fmt.Fprintf(&b, "\nsession: %s (status %s)", s.Key, s.Status)
	if s.HostKeyAddress != "" || s.HostKeyFingerprint != "" {
		fmt.Fprintf(&b, "\nhost_key: %s %s", s.HostKeyAddress, s.HostKeyFingerprint)
	}
	if apiErr.Kind == "host_key_untrusted" {
		fmt.Fprintf(&b, "\nnext: silphium access trust %s 后用相同参数重试", s.Key)
	}
	return errors.New(b.String())
}

func printExecSummary(result access.ExecResult) {
	s := result.Session
	_, _ = fmt.Fprintf(os.Stderr,
		"session: %s\nstatus: %s\ntarget: %s account: %s\neffect: %s\ncommand: %s\ntrace: actor=%s session=%s turn=%s run=%s step=%s profile=%s\nexit: %d\n",
		s.Key, s.Status, s.TargetKey, s.AccountKey, s.Effect, s.Command,
		s.Actor, s.TraceSession, s.TraceTurn, s.TraceRun, s.TraceStep, s.ProfileKey,
		result.ExitCode)
	if result.Recording != nil {
		_, _ = fmt.Fprintf(os.Stderr, "recording: %s sha256=%s size=%d duration_ms=%d truncated=%t\n",
			result.Recording.Key, result.Recording.SHA256, result.Recording.Size,
			result.Recording.DurationMS, result.Recording.Truncated)
	}
	if result.Truncated {
		_, _ = fmt.Fprintf(os.Stderr, "truncated: true (stdout=%t stderr=%t); use `silphium access recording %s` for the full redacted recording\n",
			result.StdoutTruncated, result.StderrTruncated, s.Key)
	}
	if s.ErrorKind != "" || s.Error != "" {
		_, _ = fmt.Fprintf(os.Stderr, "error: %s %s\n", s.ErrorKind, s.Error)
	}
}

func runAccessSessions(args []string) error {
	fs := newFlagSet("access sessions")
	target := fs.String("target", "", "target filter")
	status := fs.String("status", "", "status filter")
	trace := fs.String("trace", "", "trace session filter")
	limit := fs.Int("limit", 50, "max rows")
	jsonOut := fs.Bool("json", false, "输出 JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	client, err := newAccessGatewayClient(access.TraceContext{Actor: "cli"})
	if err != nil {
		return err
	}
	q := url.Values{}
	if *target != "" {
		q.Set("target", *target)
	}
	if *status != "" {
		q.Set("status", *status)
	}
	if *trace != "" {
		q.Set("trace", *trace)
	}
	if *limit > 0 {
		q.Set("limit", fmt.Sprintf("%d", *limit))
	}
	data, err := client.do(context.Background(), http.MethodGet, "/api/access/sessions", q, nil)
	if err != nil {
		return err
	}
	var resp struct {
		Items []access.Session `json:"items"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return err
	}
	if *jsonOut {
		return printAccessJSON(resp.Items)
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "KEY\tSTATUS\tTARGET\tEFFECT\tEXIT\tCREATED\tCOMMAND")
	for _, s := range resp.Items {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%s\t%s\n",
			s.Key, s.Status, s.TargetKey, s.Effect, s.ExitCode,
			s.CreatedAt.Local().Format(time.RFC3339), accessOneLine(s.Command))
	}
	return tw.Flush()
}

func runAccessShow(args []string) error {
	fs := newFlagSet("access show")
	jsonOut := fs.Bool("json", false, "输出 JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("用法: silphium access show <session_key>")
	}
	client, err := newAccessGatewayClient(access.TraceContext{Actor: "cli"})
	if err != nil {
		return err
	}
	data, err := client.do(context.Background(), http.MethodGet, "/api/access/sessions/"+url.PathEscape(fs.Arg(0)), nil, nil)
	if err != nil {
		return err
	}
	var session access.Session
	if err := json.Unmarshal(data, &session); err != nil {
		return err
	}
	if *jsonOut {
		return printAccessJSON(session)
	}
	printSessionDetail(session)
	return nil
}

func printSessionDetail(s access.Session) {
	fmt.Printf("session: %s\nstatus: %s\ntarget: %s account: %s\nprotocol: %s mode: %s effect: %s\ncommand: %s\n",
		s.Key, s.Status, s.TargetKey, s.AccountKey, s.Protocol, s.Mode, s.Effect, s.Command)
	fmt.Printf("trace: actor=%s session=%s turn=%s run=%s step=%s profile=%s\n",
		s.Actor, s.TraceSession, s.TraceTurn, s.TraceRun, s.TraceStep, s.ProfileKey)
	if s.HostKeyAddress != "" || s.HostKeyFingerprint != "" {
		fmt.Printf("host_key: %s %s\n", s.HostKeyAddress, s.HostKeyFingerprint)
	}
	fmt.Printf("exit: %d bytes_in: %d bytes_out: %d truncated: %t\n", s.ExitCode, s.BytesIn, s.BytesOut, s.Truncated)
	if s.RecordingKey != "" {
		fmt.Printf("recording: %s\n", s.RecordingKey)
	}
	if s.ErrorKind != "" || s.Error != "" {
		fmt.Printf("error: %s %s\n", s.ErrorKind, s.Error)
	}
	fmt.Printf("created: %s updated: %s\n", s.CreatedAt.Local().Format(time.RFC3339), s.UpdatedAt.Local().Format(time.RFC3339))
	if s.StartedAt != nil {
		fmt.Printf("started: %s\n", s.StartedAt.Local().Format(time.RFC3339))
	}
	if s.EndedAt != nil {
		fmt.Printf("ended: %s\n", s.EndedAt.Local().Format(time.RFC3339))
	}
}

func runAccessEvents(args []string) error {
	fs := newFlagSet("access events")
	jsonOut := fs.Bool("json", false, "输出 JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("用法: silphium access events <session_key>")
	}
	client, err := newAccessGatewayClient(access.TraceContext{Actor: "cli"})
	if err != nil {
		return err
	}
	data, err := client.do(context.Background(), http.MethodGet, "/api/access/sessions/"+url.PathEscape(fs.Arg(0))+"/events", nil, nil)
	if err != nil {
		return err
	}
	var resp struct {
		Items []access.Event `json:"items"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return err
	}
	if *jsonOut {
		return printAccessJSON(resp.Items)
	}
	for _, ev := range resp.Items {
		payload, _ := json.Marshal(ev.Payload)
		fmt.Printf("#%d %s %s actor=%s %s\n", ev.Seq, ev.TS.Local().Format(time.RFC3339), ev.Kind, ev.Actor, string(payload))
	}
	return nil
}

func runAccessRecording(args []string) error {
	fs := newFlagSet("access recording")
	jsonOut := fs.Bool("json", false, "输出 JSON（含元数据）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("用法: silphium access recording <session_key>")
	}
	client, err := newAccessGatewayClient(access.TraceContext{Actor: "cli"})
	if err != nil {
		return err
	}
	data, err := client.do(context.Background(), http.MethodGet, "/api/access/sessions/"+url.PathEscape(fs.Arg(0))+"/recording", nil, nil)
	if err != nil {
		return err
	}
	var view access.RecordingView
	if err := json.Unmarshal(data, &view); err != nil {
		return err
	}
	if *jsonOut {
		return printAccessJSON(view)
	}
	_, _ = os.Stdout.WriteString(view.Content)
	return nil
}

func runAccessDecision(action string, args []string) error {
	fs := newFlagSet("access " + action)
	comment := fs.String("comment", "", "审批备注")
	reason := fs.String("reason", "", "原因")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("用法: silphium access %s <session_key>", action)
	}
	key := fs.Arg(0)
	client, err := newAccessGatewayClient(access.TraceContext{Actor: "cli"})
	if err != nil {
		return err
	}
	path := "/api/access/sessions/" + url.PathEscape(key) + "/" + action
	body := map[string]any{"comment": *comment, "reason": *reason}
	data, err := client.do(context.Background(), http.MethodPost, path, nil, body)
	if err != nil {
		return err
	}
	var session access.Session
	if err := json.Unmarshal(data, &session); err != nil {
		return err
	}
	printSessionDetail(session)
	return nil
}

func runAccessTrust(args []string) error {
	fs := newFlagSet("access trust")
	jsonOut := fs.Bool("json", false, "输出 JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("用法: silphium access trust <session_key>")
	}
	key := fs.Arg(0)
	client, err := newAccessGatewayClient(access.TraceContext{Actor: "cli"})
	if err != nil {
		return err
	}
	data, err := client.do(context.Background(), http.MethodPost, "/api/access/sessions/"+url.PathEscape(key)+"/trust-host-key", nil, map[string]any{})
	if err != nil {
		return err
	}
	var hk access.HostKey
	if err := json.Unmarshal(data, &hk); err != nil {
		return err
	}
	if *jsonOut {
		return printAccessJSON(hk)
	}
	fmt.Printf("trusted: %s %s %s (session %s)\n", hk.Address, hk.Algorithm, hk.Fingerprint, hk.SessionKey)
	return nil
}

func accessOneLine(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\t", " ")
	if r := []rune(s); len(r) > 80 {
		s = string(r[:77]) + "..."
	}
	return s
}
