package gateway

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/eomecon/silphium/internal/access"
	"github.com/eomecon/silphium/internal/cmdb"
)

const (
	cmdbDerivedActor = "cmdb-sync"
	cmdbDerivedLabel = "cmdb_derived"
)

var (
	cmdbSecretNameRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
	cmdbCIKeyRe      = regexp.MustCompile(`^[a-z0-9][a-z0-9:._-]{1,63}$`)
)

// dbInputError is a request-level failure of the CMDB database derivation or
// listing. Status maps straight onto the HTTP response and Kind is the
// machine-readable error kind (see the db-tool failure table).
type dbInputError struct {
	Status  int
	Kind    string
	Message string
}

func (e *dbInputError) Error() string { return e.Message }

func dbInputErr(status int, kind, format string, args ...any) *dbInputError {
	return &dbInputError{Status: status, Kind: kind, Message: fmt.Sprintf(format, args...)}
}

// writeDBInputError writes a gateway error body with an explicit kind, used by
// the database derivation and list endpoints.
func writeDBInputError(w http.ResponseWriter, err error) bool {
	var de *dbInputError
	if !errors.As(err, &de) {
		return false
	}
	writeAPIJSON(w, de.Status, map[string]string{"error": de.Message, "kind": de.Kind})
	return true
}

// derivedSpec is the access target/account spec derived from one CMDB
// database CI. Everything here comes from the CI attrs.
type derivedSpec struct {
	Engine     string
	Address    string
	Port       int
	Database   string
	Username   string
	TLSMode    string
	TLSName    string
	GatewayKey string
	// SecretCIKey is the CI that owns the password secret: the database CI
	// itself, or a shared `credential` CI referenced by attrs.password_secret.
	// Empty means no explicit reference (own CI's `password` secret, if any).
	SecretCIKey string
	SecretName  string
	SecretRef   string
}

// parseDatabaseCI validates the attrs of one database CI and returns the
// connection spec. Errors carry the failure-table kind (unsupported_engine,
// invalid_attr).
func parseDatabaseCI(ci cmdb.CI) (derivedSpec, error) {
	attrs := ci.Attrs
	engineRaw, _, err := attrText(attrs, "engine")
	if err != nil {
		return derivedSpec{}, err
	}
	if engineRaw == "" {
		return derivedSpec{}, dbInputErr(http.StatusBadRequest, "invalid_attr", "缺少 attr engine")
	}
	engine := access.NormalizeDBEngine(engineRaw)
	if engine == "" {
		return derivedSpec{}, dbInputErr(http.StatusBadRequest, "unsupported_engine",
			"不支持的数据库引擎: %s（支持 mysql/postgres/clickhouse/mssql/sqlite/surrealdb/trino/redis）", engineRaw)
	}
	address, _, err := attrText(attrs, "address")
	if err != nil {
		return derivedSpec{}, err
	}
	if engine != access.EngineSQLite {
		if address == "" {
			return derivedSpec{}, dbInputErr(http.StatusBadRequest, "invalid_attr", "缺少 attr address")
		}
		if strings.ContainsAny(address, " \t\r\n/") {
			return derivedSpec{}, dbInputErr(http.StatusBadRequest, "invalid_attr", "attr address 无效")
		}
	} else if address != "" && strings.ContainsAny(address, " \t\r\n/") {
		return derivedSpec{}, dbInputErr(http.StatusBadRequest, "invalid_attr", "attr address 无效")
	}
	port, err := parseDatabasePort(attrs, engine)
	if err != nil {
		return derivedSpec{}, err
	}
	database, _, err := attrText(attrs, "database")
	if err != nil {
		return derivedSpec{}, err
	}
	if engine == access.EngineSQLite && database == "" {
		return derivedSpec{}, dbInputErr(http.StatusBadRequest, "invalid_attr", "缺少 attr database（sqlite 文件路径）")
	}
	username, _, err := attrText(attrs, "username")
	if err != nil {
		return derivedSpec{}, err
	}
	tlsMode, err := parseDatabaseTLS(attrs)
	if err != nil {
		return derivedSpec{}, err
	}
	tlsName, _, err := attrText(attrs, "tls_name")
	if err != nil {
		return derivedSpec{}, err
	}
	if len(tlsName) > 253 || strings.ContainsAny(tlsName, " \t\r\n/") {
		return derivedSpec{}, dbInputErr(http.StatusBadRequest, "invalid_attr", "attr tls_name 无效")
	}
	gatewayKey, _, err := attrText(attrs, "gateway_key")
	if err != nil {
		return derivedSpec{}, err
	}
	secretCIKey, secretName, err := parsePasswordSecretAttr(attrs)
	if err != nil {
		return derivedSpec{}, err
	}
	return derivedSpec{
		Engine:      engine,
		Address:     address,
		Port:        port,
		Database:    database,
		Username:    username,
		TLSMode:     tlsMode,
		TLSName:     tlsName,
		GatewayKey:  gatewayKey,
		SecretCIKey: secretCIKey,
		SecretName:  secretName,
	}, nil
}

// attrText reads one scalar attr as text. Missing and empty values return
// ("", false, nil); a non-scalar value is invalid_attr naming the attr.
// Numbers are rendered without a decimal point when they are integral, so
// `--attr port=5432` (stored as a number) and `"5432"` behave the same.
func attrText(attrs map[string]any, key string) (string, bool, error) {
	raw, ok := attrs[key]
	if !ok || raw == nil {
		return "", false, nil
	}
	switch v := raw.(type) {
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return "", false, nil
		}
		return s, true, nil
	case float64:
		if v == float64(int64(v)) {
			return strconv.FormatInt(int64(v), 10), true, nil
		}
		return strconv.FormatFloat(v, 'f', -1, 64), true, nil
	case int:
		return strconv.Itoa(v), true, nil
	case int64:
		return strconv.FormatInt(v, 10), true, nil
	case bool:
		return "", false, dbInputErr(http.StatusBadRequest, "invalid_attr", "attr %s 必须是字符串或数值", key)
	default:
		return "", false, dbInputErr(http.StatusBadRequest, "invalid_attr", "attr %s 必须是标量", key)
	}
}

func parseDatabasePort(attrs map[string]any, engine string) (int, error) {
	raw, present, err := attrText(attrs, "port")
	if err != nil {
		return 0, err
	}
	if !present {
		return access.DBDefaultPort(engine), nil
	}
	n, convErr := strconv.Atoi(raw)
	if convErr != nil || n < 0 || n > 65535 {
		return 0, dbInputErr(http.StatusBadRequest, "invalid_attr", "attr port 无效: %s", raw)
	}
	if n == 0 {
		return access.DBDefaultPort(engine), nil
	}
	return n, nil
}

func parseDatabaseTLS(attrs map[string]any) (string, error) {
	raw, present, err := attrText(attrs, "tls")
	if err != nil {
		return "", err
	}
	if !present {
		return "disable", nil
	}
	mode := strings.ToLower(raw)
	switch mode {
	case "disable", "skip-verify", "preferred", "verify-full":
		return mode, nil
	default:
		return "", dbInputErr(http.StatusBadRequest, "invalid_attr",
			"attr tls 无效: %s（可选 disable/skip-verify/preferred/verify-full）", raw)
	}
}

// parsePasswordSecretAttr parses the optional password_secret attr as
// cmdb://<ci-key>/<name>. The referenced CI may be the database CI itself
// (its own secret) or a shared `credential` CI; resolveCredentialSpec checks
// which one it is when the CI actually exists.
func parsePasswordSecretAttr(attrs map[string]any) (string, string, error) {
	raw, present, err := attrText(attrs, "password_secret")
	if err != nil {
		return "", "", err
	}
	if !present {
		return "", "", nil
	}
	if !strings.HasPrefix(raw, "cmdb://") {
		return "", "", dbInputErr(http.StatusBadRequest, "invalid_attr", "attr password_secret 必须是 cmdb://<ci-key>/<name>")
	}
	rest := strings.TrimPrefix(raw, "cmdb://")
	ciPart, name, ok := strings.Cut(rest, "/")
	if !ok || !cmdbCIKeyRe.MatchString(ciPart) || !cmdbSecretNameRe.MatchString(name) {
		return "", "", dbInputErr(http.StatusBadRequest, "invalid_attr", "attr password_secret 必须是 cmdb://<ci-key>/<name>")
	}
	return ciPart, name, nil
}

// resolveCredentialSpec handles a password_secret that points at another CI.
// That CI must be an active `credential` CI; when it declares a host_pattern
// attr the database address must match it (glob, case-insensitive), and an
// empty database username inherits the credential CI's username. Secrets of a
// shared credential CI are never copied: the derived account keeps pointing at
// cmdb://<credential-ci>/<name>.
func (s *Server) resolveCredentialSpec(ctx context.Context, ci cmdb.CI, spec derivedSpec) (derivedSpec, error) {
	if spec.SecretCIKey == "" || spec.SecretCIKey == ci.Key {
		return spec, nil
	}
	cred, err := s.cmdb.GetCI(ctx, spec.SecretCIKey)
	if err != nil {
		if errors.Is(err, cmdb.ErrNotFound) {
			return spec, dbInputErr(http.StatusBadRequest, "invalid_attr",
				"attr password_secret 引用的 CI 不存在: %s", spec.SecretCIKey)
		}
		return spec, err
	}
	if cred.Type != cmdb.TypeCredential {
		return spec, dbInputErr(http.StatusBadRequest, "invalid_attr",
			"attr password_secret 引用的 CI %s 类型是 %s，不是 credential", cred.Key, cred.Type)
	}
	if cred.Status != cmdb.StatusActive {
		return spec, dbInputErr(http.StatusBadRequest, "invalid_attr",
			"attr password_secret 引用的凭据 CI %s 状态是 %s，不是 active", cred.Key, cred.Status)
	}
	pattern, _, err := attrText(cred.Attrs, "host_pattern")
	if err != nil {
		return spec, err
	}
	if err := checkCredentialHostPattern(cred.Key, pattern, spec.Address); err != nil {
		return spec, err
	}
	if spec.Username == "" {
		username, _, err := attrText(cred.Attrs, "username")
		if err != nil {
			return spec, err
		}
		spec.Username = username
	}
	spec.SecretRef = "cmdb://" + cred.Key + "/" + spec.SecretName
	return spec, nil
}

// checkCredentialHostPattern matches one database address against a
// credential CI's optional host_pattern glob (e.g. db-*.haochang.tv).
func checkCredentialHostPattern(credKey, pattern, address string) error {
	p := strings.ToLower(strings.TrimSpace(pattern))
	if p == "" {
		return nil
	}
	if strings.ContainsAny(p, " \t\r\n/\\") {
		return dbInputErr(http.StatusBadRequest, "invalid_attr",
			"凭据 CI %s 的 host_pattern 无效: %s", credKey, pattern)
	}
	if _, err := path.Match(p, ""); err != nil {
		return dbInputErr(http.StatusBadRequest, "invalid_attr",
			"凭据 CI %s 的 host_pattern 无效: %s", credKey, pattern)
	}
	host := strings.ToLower(strings.TrimSpace(address))
	if host == "" {
		return dbInputErr(http.StatusBadRequest, "invalid_attr",
			"没有 address，无法匹配凭据 CI %s 的 host_pattern %s", credKey, pattern)
	}
	ok, err := path.Match(p, host)
	if err != nil || !ok {
		return dbInputErr(http.StatusBadRequest, "invalid_attr",
			"数据库地址 %s 不匹配凭据 CI %s 的 host_pattern %s", address, credKey, pattern)
	}
	return nil
}

// secretOwnerKey returns the CI that owns the password secret: a referenced
// credential CI, or the database CI itself.
func secretOwnerKey(ciKey string, spec derivedSpec) string {
	if spec.SecretCIKey != "" {
		return spec.SecretCIKey
	}
	return ciKey
}

// ensureDerivedDBTarget validates the CI and upserts the access target,
// default account, missing default grants and the cmdb_link. It is called
// before every CI-driven exec, so CI attr changes take effect on the next
// query and operator-edited grants are never overwritten.
func (s *Server) ensureDerivedDBTarget(ctx context.Context, ciKey string) (derivedSpec, error) {
	ciKey = strings.TrimSpace(ciKey)
	if ciKey == "" {
		return derivedSpec{}, dbInputErr(http.StatusBadRequest, "validation", "ci 不能为空")
	}
	ci, err := s.cmdb.GetCI(ctx, ciKey)
	if err != nil {
		if errors.Is(err, cmdb.ErrNotFound) {
			return derivedSpec{}, dbInputErr(http.StatusNotFound, "not_found", "CMDB CI 不存在: %s", ciKey)
		}
		return derivedSpec{}, err
	}
	if ci.Type != cmdb.TypeDatabase {
		return derivedSpec{}, dbInputErr(http.StatusBadRequest, "not_database", "CI %s 的类型是 %s，不是 database", ciKey, ci.Type)
	}
	if ci.Status != cmdb.StatusActive {
		return derivedSpec{}, dbInputErr(http.StatusBadRequest, "retired", "CI %s 状态是 %s，不是 active", ciKey, ci.Status)
	}
	spec, err := parseDatabaseCI(ci)
	if err != nil {
		return derivedSpec{}, err
	}
	spec, err = s.resolveCredentialSpec(ctx, ci, spec)
	if err != nil {
		return derivedSpec{}, err
	}

	targets, err := s.access.Targets(ctx)
	if err != nil {
		return derivedSpec{}, err
	}
	for _, t := range targets {
		if t.Key != ciKey {
			continue
		}
		if t.Labels[cmdbDerivedLabel] != "1" {
			return derivedSpec{}, dbInputErr(http.StatusConflict, "target_conflict",
				"access target %s 已存在且不是由 CMDB 派生，不覆盖", ciKey)
		}
		break
	}

	secretOwner := secretOwnerKey(ciKey, spec)
	secrets, err := s.cmdb.ListSecrets(ctx, secretOwner)
	if err != nil {
		return derivedSpec{}, err
	}
	secretName := spec.SecretName
	if secretName == "" {
		for _, meta := range secrets {
			if meta.Name == "password" {
				secretName = "password"
				break
			}
		}
	}
	if secretName != "" {
		spec.SecretRef = "cmdb://" + secretOwner + "/" + secretName
	}

	labels := make(map[string]string, len(ci.Labels)+1)
	for k, v := range ci.Labels {
		labels[k] = v
	}
	labels[cmdbDerivedLabel] = "1"
	target := access.Target{
		Key: ciKey, Kind: access.TargetKindDB, Name: ci.Name, Project: ci.Project, Env: ci.Env,
		Address: spec.Address, Port: spec.Port, Engine: spec.Engine, Database: spec.Database,
		GatewayKey: spec.GatewayKey, TLS: spec.TLSMode == "verify-full",
		TLSMode: spec.TLSMode, TLSName: spec.TLSName, Labels: labels, Enabled: true,
	}
	if _, err := s.access.PutTarget(ctx, target, cmdbDerivedActor); err != nil {
		return derivedSpec{}, err
	}
	account := access.Account{
		Key: ciKey + ":default", TargetKey: ciKey, AuthType: access.AuthDBPassword,
		Username: spec.Username, SecretRef: spec.SecretRef, Default: true, Enabled: true,
	}
	if _, err := s.access.PutAccount(ctx, account, cmdbDerivedActor); err != nil {
		return derivedSpec{}, err
	}

	existing, err := s.access.Grants(ctx, ciKey)
	if err != nil {
		return derivedSpec{}, err
	}
	have := make(map[string]bool, len(existing))
	for _, g := range existing {
		have[g.Key] = true
	}
	defaults := []access.Grant{
		{Key: ciKey + ":read", TargetKey: ciKey, Effect: access.EffectRead, QueryAllow: []string{"(?s).*"}},
		{Key: ciKey + ":write", TargetKey: ciKey, Effect: access.EffectWrite, QueryAllow: []string{"(?s).*"}, RequireApproval: true},
		{Key: ciKey + ":destructive", TargetKey: ciKey, Effect: access.EffectDestructive, QueryAllow: []string{"(?s).*"}, RequireApproval: true},
	}
	for _, g := range defaults {
		if have[g.Key] {
			continue
		}
		g.Enabled = true
		if _, err := s.access.PutGrant(ctx, g, cmdbDerivedActor); err != nil {
			return derivedSpec{}, err
		}
	}

	links, err := s.cmdb.LinkedTargetKeys(ctx, ciKey)
	if err != nil {
		return derivedSpec{}, err
	}
	linked := false
	for _, key := range links {
		if key == ciKey {
			linked = true
			break
		}
	}
	if !linked {
		if _, err := s.cmdb.AddLink(ctx, cmdbDerivedActor, cmdb.LinkInput{
			CIKey: ciKey, RefKind: cmdb.RefAccessTarget, RefKey: ciKey, Role: "access",
		}); err != nil && !errors.Is(err, cmdb.ErrConflict) {
			return derivedSpec{}, err
		}
	}
	if spec.SecretCIKey != "" && spec.SecretCIKey != ciKey {
		if err := s.ensureCredentialLink(ctx, spec.SecretCIKey, ciKey); err != nil {
			return derivedSpec{}, err
		}
	}
	return spec, nil
}

// ensureCredentialLink binds a shared credential CI to one derived access
// target so ResolveSecretForTarget hands its secret out for that target and
// the secret_used audit event is traceable to both sides.
func (s *Server) ensureCredentialLink(ctx context.Context, credKey, targetKey string) error {
	links, err := s.cmdb.LinkedTargetKeys(ctx, credKey)
	if err != nil {
		return err
	}
	for _, key := range links {
		if key == targetKey {
			return nil
		}
	}
	if _, err := s.cmdb.AddLink(ctx, cmdbDerivedActor, cmdb.LinkInput{
		CIKey: credKey, RefKind: cmdb.RefAccessTarget, RefKey: targetKey, Role: "credential",
	}); err != nil && !errors.Is(err, cmdb.ErrConflict) {
		return err
	}
	return nil
}

// accessDatabaseItem is one row of GET /api/access/databases.
type accessDatabaseItem struct {
	CIKey            string `json:"ci_key"`
	Name             string `json:"name,omitempty"`
	Engine           string `json:"engine,omitempty"`
	Target           string `json:"target"`
	Database         string `json:"database,omitempty"`
	Username         string `json:"username,omitempty"`
	Credential       string `json:"credential,omitempty"`
	SecretConfigured bool   `json:"secret_configured"`
	SecretName       string `json:"secret_name,omitempty"`
	TargetKey        string `json:"target_key"`
	Ready            bool   `json:"ready"`
	Problem          string `json:"problem,omitempty"`
}

type accessDatabaseList struct {
	Items     []accessDatabaseItem `json:"items"`
	Truncated bool                 `json:"truncated"`
}

const (
	databasesDefaultLimit = 50
	databasesMaxLimit     = 200
)

// listDatabases lists the CMDB database CIs as ready/not-ready targets. The
// q filter is applied here (case-insensitive substring over key/name/engine).
func (s *Server) listDatabases(ctx context.Context, q, status string, limit int) (accessDatabaseList, error) {
	if limit <= 0 {
		limit = databasesDefaultLimit
	}
	if limit > databasesMaxLimit {
		limit = databasesMaxLimit
	}
	summaries, searchTruncated, err := s.cmdb.Search(ctx, cmdb.Filter{
		Type: cmdb.TypeDatabase, Status: strings.TrimSpace(status), Limit: databasesMaxLimit,
	})
	if err != nil {
		if errors.Is(err, cmdb.ErrValidation) {
			return accessDatabaseList{}, dbInputErr(http.StatusBadRequest, "validation", "%v", err)
		}
		return accessDatabaseList{}, err
	}
	needle := strings.ToLower(strings.TrimSpace(q))
	items := make([]accessDatabaseItem, 0, len(summaries))
	truncated := searchTruncated
	for _, sum := range summaries {
		ci, err := s.cmdb.GetCI(ctx, sum.Key)
		if err != nil {
			if errors.Is(err, cmdb.ErrNotFound) {
				continue
			}
			return accessDatabaseList{}, err
		}
		spec, parseErr := parseDatabaseCI(ci)
		if needle != "" {
			hay := strings.ToLower(ci.Key + "\n" + ci.Name + "\n" + spec.Engine)
			if !strings.Contains(hay, needle) {
				continue
			}
		}
		if parseErr == nil {
			spec, parseErr = s.resolveCredentialSpec(ctx, ci, spec)
		}
		item := accessDatabaseItem{
			CIKey: ci.Key, Name: ci.Name, Engine: spec.Engine,
			Database: spec.Database, Username: spec.Username, TargetKey: ci.Key,
		}
		if spec.SecretCIKey != "" && spec.SecretCIKey != ci.Key {
			item.Credential = spec.SecretCIKey
		}
		if parseErr != nil {
			var de *dbInputError
			if errors.As(parseErr, &de) {
				item.Problem = de.Message
			} else {
				item.Problem = parseErr.Error()
			}
			// Best-effort display hints even when the CI is not usable.
			if raw, _, aerr := attrText(ci.Attrs, "database"); aerr == nil {
				item.Database = raw
			}
			if raw, _, aerr := attrText(ci.Attrs, "username"); aerr == nil {
				item.Username = raw
			}
			if raw, _, aerr := attrText(ci.Attrs, "engine"); aerr == nil && item.Engine == "" {
				item.Engine = strings.ToLower(raw)
			}
		}
		if spec.Engine == access.EngineSQLite {
			item.Target = spec.Database
			if item.Target == "" {
				if raw, _, aerr := attrText(ci.Attrs, "database"); aerr == nil {
					item.Target = raw
				}
			}
		} else if spec.Address != "" && spec.Port > 0 {
			item.Target = net.JoinHostPort(spec.Address, strconv.Itoa(spec.Port))
		} else {
			if raw, _, aerr := attrText(ci.Attrs, "address"); aerr == nil && raw != "" {
				item.Target = raw
			}
		}
		secrets, serr := s.cmdb.ListSecrets(ctx, secretOwnerKey(ci.Key, spec))
		if serr == nil {
			for _, meta := range secrets {
				if spec.SecretName != "" {
					if meta.Name == spec.SecretName {
						item.SecretConfigured = true
						item.SecretName = meta.Name
					}
					continue
				}
				if meta.Name == "password" {
					item.SecretConfigured = true
					if item.SecretName == "" {
						item.SecretName = "password"
					}
				}
			}
		}
		item.Ready = parseErr == nil
		items = append(items, item)
	}
	if len(items) > limit {
		items = items[:limit]
		truncated = true
	}
	return accessDatabaseList{Items: items, Truncated: truncated}, nil
}
