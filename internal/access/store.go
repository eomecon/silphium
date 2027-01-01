package access

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/surrealdb/surrealdb.go/v2"
	"github.com/surrealdb/surrealdb.go/v2/pkg/models"

	"github.com/eomecon/silphium/internal/store"
)

const (
	markerExists        = "access_exists"
	markerNotFound      = "access_not_found"
	markerConflict      = "access_conflict"
	markerTicketInvalid = "access_ticket_invalid"
)

type Store struct {
	db *store.Store
}

func NewStore(db *store.Store) *Store {
	return &Store{db: db}
}

type targetRow struct {
	ID          *models.RecordID  `json:"id,omitempty"`
	Key         string            `json:"key"`
	Kind        string            `json:"kind"`
	Name        string            `json:"name"`
	Project     string            `json:"project"`
	Env         string            `json:"env"`
	Address     string            `json:"address"`
	Port        int               `json:"port"`
	Engine      string            `json:"engine"`
	Database    string            `json:"database"`
	KubeContext string            `json:"kube_context"`
	GatewayKey  string            `json:"gateway_key"`
	TLS         bool              `json:"tls"`
	TLSMode     string            `json:"tls_mode"`
	TLSName     string            `json:"tls_name"`
	Labels      map[string]string `json:"labels"`
	Enabled     bool              `json:"enabled"`
	CreatedAt   time.Time         `json:"created_at"`
	CreatedBy   string            `json:"created_by"`
	UpdatedAt   time.Time         `json:"updated_at"`
	UpdatedBy   string            `json:"updated_by"`
}

func (r targetRow) target() Target {
	labels := make(map[string]string, len(r.Labels))
	for k, v := range r.Labels {
		labels[k] = v
	}
	return Target{
		ID: recordID(r.ID), Key: r.Key, Kind: r.Kind, Name: r.Name, Project: r.Project,
		Env: r.Env, Address: r.Address, Port: r.Port, Engine: r.Engine, Database: r.Database,
		KubeContext: r.KubeContext, GatewayKey: r.GatewayKey, TLS: r.TLS, TLSMode: r.TLSMode,
		TLSName: r.TLSName, Labels: labels, Enabled: r.Enabled,
		CreatedAt: r.CreatedAt, CreatedBy: r.CreatedBy, UpdatedAt: r.UpdatedAt, UpdatedBy: r.UpdatedBy,
	}
}

type gatewayRow struct {
	ID        *models.RecordID `json:"id,omitempty"`
	Key       string           `json:"key"`
	Name      string           `json:"name"`
	Address   string           `json:"address"`
	Port      int              `json:"port"`
	Username  string           `json:"username"`
	AuthType  string           `json:"auth_type"`
	SecretRef string           `json:"secret_ref"`
	Enabled   bool             `json:"enabled"`
	CreatedAt time.Time        `json:"created_at"`
	UpdatedAt time.Time        `json:"updated_at"`
}

func (r gatewayRow) gateway() Gateway {
	return Gateway{
		ID: recordID(r.ID), Key: r.Key, Name: r.Name, Address: r.Address, Port: r.Port,
		Username: r.Username, AuthType: r.AuthType, SecretRef: r.SecretRef, Enabled: r.Enabled,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func (s *Store) GetGateway(ctx context.Context, key string) (Gateway, error) {
	rows, err := store.QueryMany[gatewayRow](ctx, s.db,
		`SELECT * FROM access_gateway WHERE key = $key LIMIT 1;`, map[string]any{"key": key})
	if err != nil {
		return Gateway{}, err
	}
	if len(rows) == 0 {
		return Gateway{}, fmt.Errorf("%w: gateway %s", ErrNotFound, key)
	}
	return rows[0].gateway(), nil
}

func (s *Store) ListGateways(ctx context.Context) ([]Gateway, error) {
	rows, err := store.QueryMany[gatewayRow](ctx, s.db,
		`SELECT * FROM access_gateway ORDER BY key ASC LIMIT 500;`, nil)
	if err != nil {
		return nil, err
	}
	out := make([]Gateway, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.gateway())
	}
	return out, nil
}

func (s *Store) PutGateway(ctx context.Context, g Gateway, actor string) (Gateway, error) {
	now := time.Now().UTC()
	g.Key = strings.TrimSpace(g.Key)
	g.Name = strings.TrimSpace(g.Name)
	g.Address = strings.TrimSpace(g.Address)
	g.Username = strings.TrimSpace(g.Username)
	g.AuthType = strings.ToLower(strings.TrimSpace(g.AuthType))
	g.SecretRef = strings.TrimSpace(g.SecretRef)
	if g.Name == "" {
		g.Name = g.Key
	}
	if g.AuthType == "" {
		g.AuthType = AuthSSHKey
	}
	if g.Port == 0 {
		g.Port = 22
	}
	if err := validateGateway(g); err != nil {
		return Gateway{}, err
	}
	_, err := s.GetGateway(ctx, g.Key)
	if err == nil {
		vars := map[string]any{
			"key": g.Key, "name": g.Name, "address": g.Address, "port": g.Port,
			"username": g.Username, "authType": g.AuthType, "secretRef": g.SecretRef,
			"enabled": g.Enabled, "updatedAt": now,
		}
		queries := []surrealdb.QueryStmt{
			{SQL: `BEGIN TRANSACTION;`, Vars: vars},
			{SQL: `LET $row = (UPDATE access_gateway SET name = $name, address = $address,
				port = $port, username = $username, auth_type = $authType, secret_ref = $secretRef,
				enabled = $enabled, updated_at = $updatedAt
				WHERE key = $key RETURN AFTER);`, Vars: vars},
			{SQL: `IF array::len($row) = 0 { THROW '` + markerNotFound + `' };`, Vars: vars},
			{SQL: `COMMIT TRANSACTION;`, Vars: vars},
			{SQL: `RETURN $row;`, Vars: vars},
		}
		var updated []gatewayRow
		if err := s.runTx(ctx, queries, &updated); err != nil {
			return Gateway{}, mapQueryError(err)
		}
		if len(updated) == 0 {
			return Gateway{}, fmt.Errorf("更新 gateway 后未返回行")
		}
		return updated[0].gateway(), nil
	}
	if !errors.Is(err, ErrNotFound) {
		return Gateway{}, err
	}
	vars := map[string]any{
		"key": g.Key, "name": g.Name, "address": g.Address, "port": g.Port,
		"username": g.Username, "authType": g.AuthType, "secretRef": g.SecretRef,
		"enabled": g.Enabled, "createdAt": now, "updatedAt": now,
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (CREATE access_gateway SET key = $key, name = $name, address = $address,
			port = $port, username = $username, auth_type = $authType, secret_ref = $secretRef,
			enabled = $enabled, created_at = $createdAt, updated_at = $updatedAt RETURN AFTER);`, Vars: vars},
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	var created []gatewayRow
	if err := s.runTx(ctx, queries, &created); err != nil {
		return Gateway{}, mapQueryError(err)
	}
	if len(created) == 0 {
		return Gateway{}, fmt.Errorf("创建 gateway 后未返回行")
	}
	return created[0].gateway(), nil
}

func validateGateway(g Gateway) error {
	if g.Key == "" || strings.ContainsAny(g.Key, " \t\r\n/") {
		return fmt.Errorf("%w: gateway key 无效", ErrValidation)
	}
	if g.Address == "" {
		return fmt.Errorf("%w: gateway 缺少 address", ErrValidation)
	}
	if g.Port <= 0 || g.Port > 65535 {
		return fmt.Errorf("%w: gateway 端口无效", ErrValidation)
	}
	switch g.AuthType {
	case AuthPassword, AuthSSHKey:
		if g.Username == "" {
			return fmt.Errorf("%w: gateway 缺少 username", ErrValidation)
		}
	default:
		return fmt.Errorf("%w: gateway auth_type 无效", ErrValidation)
	}
	switch {
	case strings.HasPrefix(g.SecretRef, "env://"),
		strings.HasPrefix(g.SecretRef, "keychain://"),
		strings.HasPrefix(g.SecretRef, "encrypted-file://"),
		IsCMDBSecretRef(g.SecretRef):
	default:
		return fmt.Errorf("%w: gateway secret_ref 必须使用 env://、keychain://、encrypted-file:// 或 cmdb://", ErrValidation)
	}
	return nil
}

type accountRow struct {
	ID        *models.RecordID `json:"id,omitempty"`
	Key       string           `json:"key"`
	TargetKey string           `json:"target_key"`
	AuthType  string           `json:"auth_type"`
	Username  string           `json:"username"`
	SecretRef string           `json:"secret_ref"`
	IsDefault bool             `json:"is_default"`
	Enabled   bool             `json:"enabled"`
	CreatedAt time.Time        `json:"created_at"`
	CreatedBy string           `json:"created_by"`
	UpdatedAt time.Time        `json:"updated_at"`
	UpdatedBy string           `json:"updated_by"`
}

func (r accountRow) account() Account {
	return Account{
		ID: recordID(r.ID), Key: r.Key, TargetKey: r.TargetKey, AuthType: r.AuthType,
		Username: r.Username, SecretRef: r.SecretRef, Default: r.IsDefault, Enabled: r.Enabled,
		CreatedAt: r.CreatedAt, CreatedBy: r.CreatedBy, UpdatedAt: r.UpdatedAt, UpdatedBy: r.UpdatedBy,
	}
}

type grantRow struct {
	ID              *models.RecordID `json:"id,omitempty"`
	Key             string           `json:"key"`
	TargetKey       string           `json:"target_key"`
	AccountKey      string           `json:"account_key"`
	ProfileKey      string           `json:"profile_key"`
	Effect          string           `json:"effect"`
	ArgvAllow       [][]string       `json:"argv_allow"`
	ArgvDeny        []string         `json:"argv_deny"`
	QueryAllow      []string         `json:"query_allow"`
	QueryDeny       []string         `json:"query_deny"`
	KubeNamespaces  []string         `json:"kube_namespaces"`
	KubeResources   []string         `json:"kube_resources"`
	KubeVerbs       []string         `json:"kube_verbs"`
	KubeDeny        []string         `json:"kube_deny"`
	AllowShell      bool             `json:"allow_shell"`
	AllowPTY        bool             `json:"allow_pty"`
	AllowSFTP       bool             `json:"allow_sftp"`
	RequireApproval bool             `json:"require_approval"`
	Enabled         bool             `json:"enabled"`
	CreatedAt       time.Time        `json:"created_at"`
	CreatedBy       string           `json:"created_by"`
	UpdatedAt       time.Time        `json:"updated_at"`
	UpdatedBy       string           `json:"updated_by"`
}

func (r grantRow) grant() Grant {
	allow := make([][]string, 0, len(r.ArgvAllow))
	for _, prefix := range r.ArgvAllow {
		allow = append(allow, append([]string(nil), prefix...))
	}
	deny := append([]string(nil), r.ArgvDeny...)
	queryAllow := append([]string(nil), r.QueryAllow...)
	queryDeny := append([]string(nil), r.QueryDeny...)
	kubeNamespaces := append([]string(nil), r.KubeNamespaces...)
	kubeResources := append([]string(nil), r.KubeResources...)
	kubeVerbs := append([]string(nil), r.KubeVerbs...)
	kubeDeny := append([]string(nil), r.KubeDeny...)
	return Grant{
		ID: recordID(r.ID), Key: r.Key, TargetKey: r.TargetKey, AccountKey: r.AccountKey,
		ProfileKey: r.ProfileKey, Effect: r.Effect, ArgvAllow: allow, ArgvDeny: deny,
		QueryAllow: queryAllow, QueryDeny: queryDeny,
		KubeNamespaces: kubeNamespaces, KubeResources: kubeResources,
		KubeVerbs: kubeVerbs, KubeDeny: kubeDeny,
		AllowShell: r.AllowShell, AllowPTY: r.AllowPTY, AllowSFTP: r.AllowSFTP,
		RequireApproval: r.RequireApproval, Enabled: r.Enabled,
		CreatedAt: r.CreatedAt, CreatedBy: r.CreatedBy, UpdatedAt: r.UpdatedAt, UpdatedBy: r.UpdatedBy,
	}
}

func recordID(id *models.RecordID) string {
	if id == nil {
		return ""
	}
	return fmt.Sprintf("%s:%v", id.Table, id.ID)
}

func isTransactionConflict(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "transaction conflict") || strings.Contains(msg, "write conflict")
}

func (s *Store) runTx(ctx context.Context, queries []surrealdb.QueryStmt, dest any) error {
	var lastErr error
	for attempt := range 6 {
		err := store.QueryRaw(ctx, s.db, &queries)
		if err == nil {
			err = txFailure(queries)
		}
		if err == nil && dest != nil {
			if decodeErr := queries[len(queries)-1].GetResult(dest); decodeErr != nil {
				return fmt.Errorf("解码 access 事务结果失败: %w", decodeErr)
			}
		}
		if err == nil {
			return nil
		}
		lastErr = err
		if !isTransactionConflict(err) || attempt == 5 {
			return mapQueryError(err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(10*(attempt+1)) * time.Millisecond):
		}
	}
	return mapQueryError(lastErr)
}

func txFailure(queries []surrealdb.QueryStmt) error {
	var first string
	for i := range queries {
		q := &queries[i]
		if q.Result.Status == "OK" {
			continue
		}
		var msg string
		if err := q.GetResult(&msg); err != nil || msg == "" {
			msg = fmt.Sprintf("status %s", q.Result.Status)
		}
		switch {
		case strings.Contains(msg, markerExists), strings.Contains(msg, "already contains"):
			return fmt.Errorf("%w: %s", ErrExists, msg)
		case strings.Contains(msg, markerNotFound):
			return fmt.Errorf("%w: %s", ErrNotFound, msg)
		case strings.Contains(msg, markerTicketInvalid):
			return fmt.Errorf("%w: access ticket 无效或已使用", ErrDenied)
		case strings.Contains(msg, markerConflict):
			return fmt.Errorf("%w: %s", ErrConflict, msg)
		}
		if first == "" && !strings.Contains(msg, "failed transaction") &&
			!strings.Contains(msg, "not executed due to a failed transaction") {
			first = msg
		}
	}
	if first != "" {
		return fmt.Errorf("access 事务失败: %s", first)
	}
	return nil
}

func mapQueryError(err error) error {
	if err == nil {
		return nil
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "already contains") {
		return fmt.Errorf("%w: %s", ErrExists, err.Error())
	}
	if strings.Contains(msg, "transaction conflict") || strings.Contains(msg, "write conflict") {
		return fmt.Errorf("%w: %s", ErrConflict, err.Error())
	}
	return err
}

func (s *Store) GetTarget(ctx context.Context, key string) (Target, error) {
	rows, err := store.QueryMany[targetRow](ctx, s.db,
		`SELECT * FROM access_target WHERE key = $key LIMIT 1;`, map[string]any{"key": key})
	if err != nil {
		return Target{}, err
	}
	if len(rows) == 0 {
		return Target{}, fmt.Errorf("%w: target %s", ErrNotFound, key)
	}
	return rows[0].target(), nil
}

func (s *Store) ListTargets(ctx context.Context) ([]Target, error) {
	rows, err := store.QueryMany[targetRow](ctx, s.db,
		`SELECT * FROM access_target ORDER BY key ASC LIMIT 500;`, nil)
	if err != nil {
		return nil, err
	}
	out := make([]Target, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.target())
	}
	return out, nil
}

func (s *Store) PutTarget(ctx context.Context, t Target, actor string) (Target, error) {
	now := time.Now().UTC()
	t.Key = strings.TrimSpace(t.Key)
	t.Kind = strings.ToLower(strings.TrimSpace(t.Kind))
	t.GatewayKey = strings.TrimSpace(t.GatewayKey)
	t.KubeContext = strings.TrimSpace(t.KubeContext)
	t.TLSName = strings.TrimSpace(t.TLSName)
	t.TLSMode = strings.ToLower(strings.TrimSpace(t.TLSMode))
	t.Engine = strings.ToLower(strings.TrimSpace(t.Engine))
	if t.Name == "" {
		t.Name = t.Key
	}
	if t.Kind == TargetKindSSH && t.Port == 0 {
		t.Port = 22
	}
	if t.Kind == TargetKindDB {
		t.Engine = normalizeDBEngine(t.Engine)
		if t.Port == 0 {
			t.Port = dbDefaultPort(t.Engine)
		}
	}
	if err := validateTarget(t); err != nil {
		return Target{}, err
	}
	if t.GatewayKey != "" {
		if _, err := s.GetGateway(ctx, t.GatewayKey); err != nil {
			return Target{}, err
		}
	}
	if t.Labels == nil {
		t.Labels = map[string]string{}
	}
	actor = strings.TrimSpace(actor)
	existing, err := s.GetTarget(ctx, t.Key)
	if err == nil {
		vars := map[string]any{
			"key": t.Key, "kind": t.Kind, "name": t.Name, "project": t.Project, "env": t.Env,
			"address": t.Address, "port": t.Port, "engine": t.Engine, "database": t.Database,
			"kubeContext": t.KubeContext, "gatewayKey": t.GatewayKey, "tls": t.TLS,
			"tlsMode": t.TLSMode, "tlsName": t.TLSName,
			"labels": t.Labels, "enabled": t.Enabled, "updatedAt": now, "updatedBy": actor,
		}
		queries := []surrealdb.QueryStmt{
			{SQL: `BEGIN TRANSACTION;`, Vars: vars},
			{SQL: `LET $row = (UPDATE access_target SET kind = $kind, name = $name, project = $project,
				env = $env, address = $address, port = $port, engine = $engine, database = $database,
				kube_context = $kubeContext, gateway_key = $gatewayKey, tls = $tls,
				tls_mode = $tlsMode, tls_name = $tlsName, labels = $labels,
				enabled = $enabled, updated_at = $updatedAt, updated_by = $updatedBy
				WHERE key = $key RETURN AFTER);`, Vars: vars},
			{SQL: `IF array::len($row) = 0 { THROW '` + markerNotFound + `' };`, Vars: vars},
			{SQL: `COMMIT TRANSACTION;`, Vars: vars},
			{SQL: `RETURN $row;`, Vars: vars},
		}
		var updated []targetRow
		if err := s.runTx(ctx, queries, &updated); err != nil {
			return Target{}, mapQueryError(err)
		}
		if len(updated) == 0 {
			return Target{}, fmt.Errorf("更新 target 后未返回行")
		}
		_ = existing
		return updated[0].target(), nil
	}
	if !errors.Is(err, ErrNotFound) {
		return Target{}, err
	}
	vars := map[string]any{
		"key": t.Key, "kind": t.Kind, "name": t.Name, "project": t.Project, "env": t.Env,
		"address": t.Address, "port": t.Port, "engine": t.Engine, "database": t.Database,
		"kubeContext": t.KubeContext, "gatewayKey": t.GatewayKey, "tls": t.TLS,
		"tlsMode": t.TLSMode, "tlsName": t.TLSName,
		"labels": t.Labels, "enabled": t.Enabled, "createdAt": now, "createdBy": actor,
		"updatedAt": now, "updatedBy": actor,
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (CREATE access_target SET key = $key, kind = $kind, name = $name,
			project = $project, env = $env, address = $address, port = $port, engine = $engine,
			database = $database, kube_context = $kubeContext, gateway_key = $gatewayKey,
			tls = $tls, tls_mode = $tlsMode, tls_name = $tlsName, labels = $labels,
			enabled = $enabled, created_at = $createdAt,
			created_by = $createdBy, updated_at = $updatedAt, updated_by = $updatedBy RETURN AFTER);`, Vars: vars},
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	var created []targetRow
	if err := s.runTx(ctx, queries, &created); err != nil {
		return Target{}, mapQueryError(err)
	}
	if len(created) == 0 {
		return Target{}, fmt.Errorf("创建 target 后未返回行")
	}
	return created[0].target(), nil
}

func validateTarget(t Target) error {
	if t.Key == "" || strings.ContainsAny(t.Key, " \t\r\n/") {
		return fmt.Errorf("%w: target key 无效", ErrValidation)
	}
	switch t.Kind {
	case TargetKindSSH:
		if t.TLS {
			return fmt.Errorf("%w: SSH target 不支持 tls 字段", ErrValidation)
		}
		if strings.TrimSpace(t.Address) == "" {
			return fmt.Errorf("%w: SSH target 缺少 address", ErrValidation)
		}
		if t.Port <= 0 || t.Port > 65535 {
			return fmt.Errorf("%w: SSH target 端口无效", ErrValidation)
		}
	case TargetKindDB:
		engine := normalizeDBEngine(t.Engine)
		if engine == "" {
			return fmt.Errorf("%w: DB target engine 仅支持 mysql/postgres/clickhouse/mssql/sqlite/surrealdb/trino/redis", ErrValidation)
		}
		if engine != EngineSQLite && strings.TrimSpace(t.Address) == "" {
			return fmt.Errorf("%w: DB target 缺少 address", ErrValidation)
		}
		if engine == EngineSQLite {
			if t.Port < 0 || t.Port > 65535 {
				return fmt.Errorf("%w: DB target 端口无效", ErrValidation)
			}
		} else if t.Port <= 0 || t.Port > 65535 {
			return fmt.Errorf("%w: DB target 端口无效", ErrValidation)
		}
		if engine == EngineSQLite && strings.TrimSpace(t.Database) == "" {
			return fmt.Errorf("%w: DB target 缺少 database（sqlite 文件路径）", ErrValidation)
		}
		switch t.TLSMode {
		case "", "disable", "skip-verify", "preferred", "verify-full":
		default:
			return fmt.Errorf("%w: DB target tls_mode 无效", ErrValidation)
		}
		if len(t.TLSName) > 253 || strings.ContainsAny(t.TLSName, " \t\r\n/") {
			return fmt.Errorf("%w: DB target tls_name 无效", ErrValidation)
		}
	case TargetKindK8s:
		if t.TLS {
			return fmt.Errorf("%w: k8s target 不支持 tls 字段（由 kubeconfig 决定）", ErrValidation)
		}
		if t.Port < 0 || t.Port > 65535 {
			return fmt.Errorf("%w: k8s target 端口无效", ErrValidation)
		}
		if len(t.KubeContext) > 253 || strings.ContainsAny(t.KubeContext, "\x00\r\n") {
			return fmt.Errorf("%w: k8s target kube_context 无效", ErrValidation)
		}
		if t.Address != "" && (len(t.Address) > 253 || strings.ContainsAny(t.Address, " \t\r\n/@?#")) {
			return fmt.Errorf("%w: k8s target address 无效", ErrValidation)
		}
	default:
		return fmt.Errorf("%w: target kind 无效", ErrValidation)
	}
	return nil
}

func (s *Store) GetAccount(ctx context.Context, key string) (Account, error) {
	rows, err := store.QueryMany[accountRow](ctx, s.db,
		`SELECT * FROM access_account WHERE key = $key LIMIT 1;`, map[string]any{"key": key})
	if err != nil {
		return Account{}, err
	}
	if len(rows) == 0 {
		return Account{}, fmt.Errorf("%w: account %s", ErrNotFound, key)
	}
	return rows[0].account(), nil
}

func (s *Store) ListAccounts(ctx context.Context, targetKey string) ([]Account, error) {
	rows, err := store.QueryMany[accountRow](ctx, s.db,
		`SELECT * FROM access_account WHERE ($target = '' OR target_key = $target)
		 ORDER BY key ASC LIMIT 500;`, map[string]any{"target": strings.TrimSpace(targetKey)})
	if err != nil {
		return nil, err
	}
	out := make([]Account, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.account())
	}
	return out, nil
}

func (s *Store) PutAccount(ctx context.Context, a Account, actor string) (Account, error) {
	now := time.Now().UTC()
	a.Key = strings.TrimSpace(a.Key)
	a.TargetKey = strings.TrimSpace(a.TargetKey)
	a.AuthType = strings.ToLower(strings.TrimSpace(a.AuthType))
	a.SecretRef = strings.TrimSpace(a.SecretRef)
	a.Username = strings.TrimSpace(a.Username)
	if err := validateAccount(a); err != nil {
		return Account{}, err
	}
	actor = strings.TrimSpace(actor)
	target, err := s.GetTarget(ctx, a.TargetKey)
	if err != nil {
		return Account{}, err
	}
	if err := validateAccountForTarget(a, target.Kind); err != nil {
		return Account{}, err
	}
	_, err = s.GetAccount(ctx, a.Key)
	if err == nil {
		vars := map[string]any{
			"key": a.Key, "targetKey": a.TargetKey, "authType": a.AuthType,
			"username": a.Username, "secretRef": a.SecretRef, "isDefault": a.Default,
			"enabled": a.Enabled, "updatedAt": now, "updatedBy": actor,
		}
		queries := []surrealdb.QueryStmt{
			{SQL: `BEGIN TRANSACTION;`, Vars: vars},
			{SQL: `LET $row = (UPDATE access_account SET target_key = $targetKey,
				auth_type = $authType, username = $username, secret_ref = $secretRef,
				is_default = $isDefault, enabled = $enabled, updated_at = $updatedAt,
				updated_by = $updatedBy WHERE key = $key RETURN AFTER);`, Vars: vars},
			{SQL: `IF array::len($row) = 0 { THROW '` + markerNotFound + `' };`, Vars: vars},
			{SQL: `COMMIT TRANSACTION;`, Vars: vars},
			{SQL: `RETURN $row;`, Vars: vars},
		}
		var updated []accountRow
		if err := s.runTx(ctx, queries, &updated); err != nil {
			return Account{}, mapQueryError(err)
		}
		if len(updated) == 0 {
			return Account{}, fmt.Errorf("更新 account 后未返回行")
		}
		return updated[0].account(), nil
	}
	if !errors.Is(err, ErrNotFound) {
		return Account{}, err
	}
	vars := map[string]any{
		"key": a.Key, "targetKey": a.TargetKey, "authType": a.AuthType,
		"username": a.Username, "secretRef": a.SecretRef, "isDefault": a.Default,
		"enabled": a.Enabled, "createdAt": now, "createdBy": actor,
		"updatedAt": now, "updatedBy": actor,
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (CREATE access_account SET key = $key, target_key = $targetKey,
			auth_type = $authType, username = $username, secret_ref = $secretRef,
			is_default = $isDefault, enabled = $enabled, created_at = $createdAt,
			created_by = $createdBy, updated_at = $updatedAt, updated_by = $updatedBy
			RETURN AFTER);`, Vars: vars},
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	var created []accountRow
	if err := s.runTx(ctx, queries, &created); err != nil {
		return Account{}, mapQueryError(err)
	}
	if len(created) == 0 {
		return Account{}, fmt.Errorf("创建 account 后未返回行")
	}
	return created[0].account(), nil
}

func validateAccount(a Account) error {
	if a.Key == "" || strings.ContainsAny(a.Key, " \t\r\n/") {
		return fmt.Errorf("%w: account key 无效", ErrValidation)
	}
	if a.TargetKey == "" {
		return fmt.Errorf("%w: account 缺少 target_key", ErrValidation)
	}
	switch a.AuthType {
	case AuthPassword, AuthSSHKey:
		if a.Username == "" {
			return fmt.Errorf("%w: 账号缺少 username", ErrValidation)
		}
	case AuthDBPassword, AuthDBToken:
		// DB accounts may omit username (redis, sqlite) and secret_ref (empty password).
	case AuthKubeconfig:
	default:
		return fmt.Errorf("%w: account auth_type 无效", ErrValidation)
	}
	if (a.AuthType == AuthDBPassword || a.AuthType == AuthDBToken) && a.SecretRef == "" {
		return nil
	}
	switch {
	case strings.HasPrefix(a.SecretRef, "env://"),
		strings.HasPrefix(a.SecretRef, "keychain://"),
		strings.HasPrefix(a.SecretRef, "encrypted-file://"),
		IsCMDBSecretRef(a.SecretRef):
	default:
		return fmt.Errorf("%w: secret_ref 必须使用 env://、keychain://、encrypted-file:// 或 cmdb://", ErrValidation)
	}
	return nil
}

func validateAccountForTarget(a Account, targetKind string) error {
	switch targetKind {
	case TargetKindSSH:
		if a.AuthType != AuthPassword && a.AuthType != AuthSSHKey {
			return fmt.Errorf("%w: SSH 目标仅支持 password/ssh_key 账号", ErrValidation)
		}
	case TargetKindDB:
		if a.AuthType != AuthDBPassword && a.AuthType != AuthDBToken {
			return fmt.Errorf("%w: DB 目标仅支持 db_password/db_token 账号", ErrValidation)
		}
	case TargetKindK8s:
		if a.AuthType != AuthKubeconfig {
			return fmt.Errorf("%w: K8s 目标仅支持 kubeconfig 账号", ErrValidation)
		}
	default:
		return fmt.Errorf("%w: 当前目标类型暂不支持账号", ErrValidation)
	}
	return nil
}

func (s *Store) GetGrant(ctx context.Context, key string) (Grant, error) {
	rows, err := store.QueryMany[grantRow](ctx, s.db,
		`SELECT * FROM access_grant WHERE key = $key LIMIT 1;`, map[string]any{"key": key})
	if err != nil {
		return Grant{}, err
	}
	if len(rows) == 0 {
		return Grant{}, fmt.Errorf("%w: grant %s", ErrNotFound, key)
	}
	return rows[0].grant(), nil
}

func (s *Store) ListGrants(ctx context.Context, targetKey string) ([]Grant, error) {
	rows, err := store.QueryMany[grantRow](ctx, s.db,
		`SELECT * FROM access_grant WHERE ($target = '' OR target_key = $target)
		 ORDER BY key ASC LIMIT 500;`, map[string]any{"target": strings.TrimSpace(targetKey)})
	if err != nil {
		return nil, err
	}
	out := make([]Grant, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.grant())
	}
	return out, nil
}

func (s *Store) PutGrant(ctx context.Context, g Grant, actor string) (Grant, error) {
	now := time.Now().UTC()
	g.Key = strings.TrimSpace(g.Key)
	g.TargetKey = strings.TrimSpace(g.TargetKey)
	g.AccountKey = strings.TrimSpace(g.AccountKey)
	g.ProfileKey = strings.TrimSpace(g.ProfileKey)
	g.Effect = strings.ToLower(strings.TrimSpace(g.Effect))
	if g.ArgvAllow == nil {
		g.ArgvAllow = [][]string{}
	}
	if g.ArgvDeny == nil {
		g.ArgvDeny = []string{}
	}
	if g.QueryAllow == nil {
		g.QueryAllow = []string{}
	}
	if g.QueryDeny == nil {
		g.QueryDeny = []string{}
	}
	if g.KubeNamespaces == nil {
		g.KubeNamespaces = []string{}
	}
	if g.KubeResources == nil {
		g.KubeResources = []string{}
	}
	if g.KubeVerbs == nil {
		g.KubeVerbs = []string{}
	}
	if g.KubeDeny == nil {
		g.KubeDeny = []string{}
	}
	if g.Key == "" || strings.ContainsAny(g.Key, " \t\r\n/") {
		return Grant{}, fmt.Errorf("%w: grant key 无效", ErrValidation)
	}
	if g.TargetKey == "" {
		return Grant{}, fmt.Errorf("%w: grant 缺少 target_key", ErrValidation)
	}
	if !validEffect(g.Effect) {
		return Grant{}, fmt.Errorf("%w: grant effect 无效", ErrValidation)
	}
	actor = strings.TrimSpace(actor)
	target, err := s.GetTarget(ctx, g.TargetKey)
	if err != nil {
		return Grant{}, err
	}
	if err := validateGrant(g, target.Kind); err != nil {
		return Grant{}, err
	}
	_, err = s.GetGrant(ctx, g.Key)
	if err == nil {
		vars := map[string]any{
			"key": g.Key, "targetKey": g.TargetKey, "accountKey": g.AccountKey,
			"profileKey": g.ProfileKey, "effect": g.Effect, "argvAllow": g.ArgvAllow,
			"argvDeny": g.ArgvDeny, "queryAllow": g.QueryAllow, "queryDeny": g.QueryDeny,
			"kubeNamespaces": g.KubeNamespaces, "kubeResources": g.KubeResources,
			"kubeVerbs": g.KubeVerbs, "kubeDeny": g.KubeDeny,
			"allowShell": g.AllowShell, "allowPTY": g.AllowPTY,
			"allowSFTP": g.AllowSFTP, "requireApproval": g.RequireApproval,
			"enabled": g.Enabled, "updatedAt": now, "updatedBy": actor,
		}
		queries := []surrealdb.QueryStmt{
			{SQL: `BEGIN TRANSACTION;`, Vars: vars},
			{SQL: `LET $row = (UPDATE access_grant SET target_key = $targetKey,
				account_key = $accountKey, profile_key = $profileKey, effect = $effect,
				argv_allow = $argvAllow, argv_deny = $argvDeny, query_allow = $queryAllow,
				query_deny = $queryDeny, kube_namespaces = $kubeNamespaces,
				kube_resources = $kubeResources, kube_verbs = $kubeVerbs,
				kube_deny = $kubeDeny, allow_shell = $allowShell,
				allow_pty = $allowPTY, allow_sftp = $allowSFTP, require_approval = $requireApproval,
				enabled = $enabled, updated_at = $updatedAt, updated_by = $updatedBy
				WHERE key = $key RETURN AFTER);`, Vars: vars},
			{SQL: `IF array::len($row) = 0 { THROW '` + markerNotFound + `' };`, Vars: vars},
			{SQL: `COMMIT TRANSACTION;`, Vars: vars},
			{SQL: `RETURN $row;`, Vars: vars},
		}
		var updated []grantRow
		if err := s.runTx(ctx, queries, &updated); err != nil {
			return Grant{}, mapQueryError(err)
		}
		if len(updated) == 0 {
			return Grant{}, fmt.Errorf("更新 grant 后未返回行")
		}
		return updated[0].grant(), nil
	}
	if !errors.Is(err, ErrNotFound) {
		return Grant{}, err
	}
	vars := map[string]any{
		"key": g.Key, "targetKey": g.TargetKey, "accountKey": g.AccountKey,
		"profileKey": g.ProfileKey, "effect": g.Effect, "argvAllow": g.ArgvAllow,
		"argvDeny": g.ArgvDeny, "queryAllow": g.QueryAllow, "queryDeny": g.QueryDeny,
		"kubeNamespaces": g.KubeNamespaces, "kubeResources": g.KubeResources,
		"kubeVerbs": g.KubeVerbs, "kubeDeny": g.KubeDeny,
		"allowShell": g.AllowShell, "allowPTY": g.AllowPTY,
		"allowSFTP": g.AllowSFTP, "requireApproval": g.RequireApproval,
		"enabled": g.Enabled, "createdAt": now, "createdBy": actor,
		"updatedAt": now, "updatedBy": actor,
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (CREATE access_grant SET key = $key, target_key = $targetKey,
			account_key = $accountKey, profile_key = $profileKey, effect = $effect,
			argv_allow = $argvAllow, argv_deny = $argvDeny, query_allow = $queryAllow,
			query_deny = $queryDeny, kube_namespaces = $kubeNamespaces,
			kube_resources = $kubeResources, kube_verbs = $kubeVerbs,
			kube_deny = $kubeDeny, allow_shell = $allowShell,
			allow_pty = $allowPTY, allow_sftp = $allowSFTP, require_approval = $requireApproval,
			enabled = $enabled, created_at = $createdAt, created_by = $createdBy,
			updated_at = $updatedAt, updated_by = $updatedBy RETURN AFTER);`, Vars: vars},
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	var created []grantRow
	if err := s.runTx(ctx, queries, &created); err != nil {
		return Grant{}, mapQueryError(err)
	}
	if len(created) == 0 {
		return Grant{}, fmt.Errorf("创建 grant 后未返回行")
	}
	return created[0].grant(), nil
}

func validateGrant(g Grant, targetKind string) error {
	if g.Key == "" || strings.ContainsAny(g.Key, " \t\r\n/") {
		return fmt.Errorf("%w: grant key 无效", ErrValidation)
	}
	if g.TargetKey == "" {
		return fmt.Errorf("%w: grant 缺少 target_key", ErrValidation)
	}
	if !validEffect(g.Effect) {
		return fmt.Errorf("%w: grant effect 无效", ErrValidation)
	}
	switch targetKind {
	case TargetKindDB:
		if len(g.KubeVerbs) > 0 || len(g.KubeResources) > 0 || len(g.KubeNamespaces) > 0 || len(g.KubeDeny) > 0 {
			return fmt.Errorf("%w: DB grant 不支持 kube 字段", ErrValidation)
		}
		if len(g.QueryAllow) == 0 {
			return fmt.Errorf("%w: DB grant 缺少 query_allow", ErrValidation)
		}
		if len(g.ArgvAllow) > 0 || len(g.ArgvDeny) > 0 || g.AllowShell || g.AllowPTY || g.AllowSFTP {
			return fmt.Errorf("%w: DB grant 不支持 SSH/SFTP 字段", ErrValidation)
		}
		for _, pattern := range g.QueryAllow {
			if _, err := compileSQLPolicyPattern(pattern); err != nil {
				return fmt.Errorf("%w: query_allow 正则无效", ErrValidation)
			}
		}
		for _, pattern := range g.QueryDeny {
			if _, err := compileSQLPolicyPattern(pattern); err != nil {
				return fmt.Errorf("%w: query_deny 正则无效", ErrValidation)
			}
		}
	case TargetKindSSH:
		if len(g.QueryAllow) > 0 || len(g.QueryDeny) > 0 {
			return fmt.Errorf("%w: SSH grant 不支持 query_allow/query_deny", ErrValidation)
		}
		if len(g.KubeVerbs) > 0 || len(g.KubeResources) > 0 || len(g.KubeNamespaces) > 0 || len(g.KubeDeny) > 0 {
			return fmt.Errorf("%w: SSH grant 不支持 kube 字段", ErrValidation)
		}
		if len(g.ArgvAllow) == 0 && !g.AllowShell && !g.AllowSFTP {
			return fmt.Errorf("%w: grant 缺少 argv_allow（shell/sftp 授权除外）", ErrValidation)
		}
		for _, prefix := range g.ArgvAllow {
			if len(prefix) == 0 {
				return fmt.Errorf("%w: argv_allow 中存在空前缀", ErrValidation)
			}
			for _, arg := range prefix {
				if arg == "" {
					return fmt.Errorf("%w: argv_allow 前缀包含空参数", ErrValidation)
				}
			}
		}
		for _, pattern := range g.ArgvDeny {
			if _, err := regexp.Compile(pattern); err != nil {
				return fmt.Errorf("%w: argv_deny 正则无效", ErrValidation)
			}
		}
	case TargetKindK8s:
		if len(g.QueryAllow) > 0 || len(g.QueryDeny) > 0 || len(g.ArgvAllow) > 0 || len(g.ArgvDeny) > 0 ||
			g.AllowShell || g.AllowPTY || g.AllowSFTP {
			return fmt.Errorf("%w: K8s grant 不支持 SSH/DB 字段", ErrValidation)
		}
		if len(g.KubeVerbs) == 0 || len(g.KubeResources) == 0 || len(g.KubeNamespaces) == 0 {
			return fmt.Errorf("%w: K8s grant 必须提供 kube_verbs、kube_resources 与 kube_namespaces", ErrValidation)
		}
		for i := range g.KubeVerbs {
			v := strings.ToLower(strings.TrimSpace(g.KubeVerbs[i]))
			g.KubeVerbs[i] = v
			if v != "*" && !validKubeVerb(v) {
				return fmt.Errorf("%w: kube_verbs 包含不支持的 verb", ErrValidation)
			}
		}
		for i := range g.KubeResources {
			r := strings.ToLower(strings.TrimSpace(g.KubeResources[i]))
			if alias, ok := kubeResourceAliases[r]; ok {
				r = alias
			}
			g.KubeResources[i] = r
			if r != "*" && !kubeResourcePattern.MatchString(r) {
				return fmt.Errorf("%w: kube_resources 包含无效 resource", ErrValidation)
			}
		}
		for i := range g.KubeNamespaces {
			ns := strings.ToLower(strings.TrimSpace(g.KubeNamespaces[i]))
			g.KubeNamespaces[i] = ns
			if ns != "*" && ns != "_cluster" && (!kubeLabelPattern.MatchString(ns) || len(ns) > 63) {
				return fmt.Errorf("%w: kube_namespaces 包含无效 namespace", ErrValidation)
			}
		}
		for _, pattern := range g.KubeDeny {
			if _, err := compileSQLPolicyPattern(pattern); err != nil {
				return fmt.Errorf("%w: kube_deny 正则无效", ErrValidation)
			}
		}
	default:
		return fmt.Errorf("%w: 当前目标类型暂不支持 grant", ErrValidation)
	}
	return nil
}
