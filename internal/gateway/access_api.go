package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/eomecon/silphium/internal/access"
	"github.com/eomecon/silphium/internal/cmdb"
)

const (
	accessActorHeader   = "X-Silphium-Actor"
	accessTraceHeader   = "X-Silphium-Trace"
	accessSessionHeader = "X-Silphium-Session"
	accessTurnHeader    = "X-Silphium-Turn"
	accessRunHeader     = "X-Silphium-Run"
	accessStepHeader    = "X-Silphium-Step"
	accessProfileHeader = "X-Silphium-Profile"
	accessBodyLimit     = 16 << 20
)

type AccessService interface {
	Targets(ctx context.Context) ([]access.Target, error)
	PutTarget(ctx context.Context, target access.Target, actor string) (access.Target, error)
	Gateways(ctx context.Context) ([]access.Gateway, error)
	PutGateway(ctx context.Context, gateway access.Gateway, actor string) (access.Gateway, error)
	Accounts(ctx context.Context, targetKey string) ([]access.Account, error)
	PutAccount(ctx context.Context, account access.Account, actor string) (access.Account, error)
	Grants(ctx context.Context, targetKey string) ([]access.Grant, error)
	PutGrant(ctx context.Context, grant access.Grant, actor string) (access.Grant, error)
	Exec(ctx context.Context, trace access.TraceContext, req access.ExecRequest) (access.ExecResult, error)
	Session(ctx context.Context, key string) (access.Session, error)
	Sessions(ctx context.Context, filter access.SessionFilter) ([]access.Session, error)
	Events(ctx context.Context, sessionKey string) ([]access.Event, error)
	Recording(ctx context.Context, sessionKey string) (access.RecordingView, error)
	Cancel(ctx context.Context, sessionKey, actor, reason string) (access.Session, error)
	Approve(ctx context.Context, sessionKey, actor, comment string) (access.Session, error)
	Reject(ctx context.Context, sessionKey, actor, reason string) (access.Session, error)
	TrustHostKey(ctx context.Context, sessionKey, actor string) (access.HostKey, error)
}

func (s *Server) SetAccess(svc AccessService) {
	s.access = svc
}

type accessListResponse[T any] struct {
	Items []T `json:"items"`
}

type accessTargetInput struct {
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
	Labels      map[string]string `json:"labels"`
	Enabled     *bool             `json:"enabled"`
	CIKey       string            `json:"ci_key,omitempty"`
}

func (in accessTargetInput) target() access.Target {
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	return access.Target{
		Key: in.Key, Kind: in.Kind, Name: in.Name, Project: in.Project, Env: in.Env,
		Address: in.Address, Port: in.Port, Engine: in.Engine, Database: in.Database,
		KubeContext: in.KubeContext, GatewayKey: in.GatewayKey, TLS: in.TLS,
		Labels: in.Labels, Enabled: enabled,
	}
}

type accessGatewayInput struct {
	Key       string `json:"key"`
	Name      string `json:"name"`
	Address   string `json:"address"`
	Port      int    `json:"port"`
	Username  string `json:"username"`
	AuthType  string `json:"auth_type"`
	SecretRef string `json:"secret_ref"`
	Enabled   *bool  `json:"enabled"`
}

func (in accessGatewayInput) gateway() access.Gateway {
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	return access.Gateway{
		Key: in.Key, Name: in.Name, Address: in.Address, Port: in.Port,
		Username: in.Username, AuthType: in.AuthType, SecretRef: in.SecretRef, Enabled: enabled,
	}
}

type accessAccountInput struct {
	Key       string `json:"key"`
	TargetKey string `json:"target_key"`
	AuthType  string `json:"auth_type"`
	Username  string `json:"username"`
	SecretRef string `json:"secret_ref"`
	Default   *bool  `json:"default"`
	Enabled   *bool  `json:"enabled"`
}

func (in accessAccountInput) account() access.Account {
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	isDefault := false
	if in.Default != nil {
		isDefault = *in.Default
	}
	return access.Account{
		Key: in.Key, TargetKey: in.TargetKey, AuthType: in.AuthType, Username: in.Username,
		SecretRef: in.SecretRef, Default: isDefault, Enabled: enabled,
	}
}

type accessGrantInput struct {
	Key             string     `json:"key"`
	TargetKey       string     `json:"target_key"`
	AccountKey      string     `json:"account_key"`
	ProfileKey      string     `json:"profile_key"`
	Effect          string     `json:"effect"`
	ArgvAllow       [][]string `json:"argv_allow"`
	ArgvDeny        []string   `json:"argv_deny"`
	QueryAllow      []string   `json:"query_allow"`
	QueryDeny       []string   `json:"query_deny"`
	KubeNamespaces  []string   `json:"kube_namespaces"`
	KubeResources   []string   `json:"kube_resources"`
	KubeVerbs       []string   `json:"kube_verbs"`
	KubeDeny        []string   `json:"kube_deny"`
	AllowShell      bool       `json:"allow_shell"`
	AllowPTY        bool       `json:"allow_pty"`
	AllowSFTP       bool       `json:"allow_sftp"`
	RequireApproval bool       `json:"require_approval"`
	Enabled         *bool      `json:"enabled"`
}

func (in accessGrantInput) grant() access.Grant {
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	return access.Grant{
		Key: in.Key, TargetKey: in.TargetKey, AccountKey: in.AccountKey, ProfileKey: in.ProfileKey,
		Effect: in.Effect, ArgvAllow: in.ArgvAllow, ArgvDeny: in.ArgvDeny,
		QueryAllow: in.QueryAllow, QueryDeny: in.QueryDeny,
		KubeNamespaces: in.KubeNamespaces, KubeResources: in.KubeResources,
		KubeVerbs: in.KubeVerbs, KubeDeny: in.KubeDeny,
		AllowShell: in.AllowShell, AllowPTY: in.AllowPTY, AllowSFTP: in.AllowSFTP,
		RequireApproval: in.RequireApproval, Enabled: enabled,
	}
}

type accessDecisionInput struct {
	Comment string `json:"comment"`
	Reason  string `json:"reason"`
}

func accessTraceFromRequest(r *http.Request) access.TraceContext {
	var trace access.TraceContext
	if raw := strings.TrimSpace(r.Header.Get(accessTraceHeader)); raw != "" {
		var parsed access.TraceContext
		if json.Unmarshal([]byte(raw), &parsed) == nil {
			trace = parsed
		}
	}
	if raw := strings.TrimSpace(r.Header.Get(accessActorHeader)); raw != "" {
		if strings.HasPrefix(raw, "{") {
			var env struct {
				Actor      string `json:"actor"`
				SessionID  string `json:"session_id"`
				TurnID     string `json:"turn_id"`
				RunID      string `json:"run_id"`
				StepID     string `json:"step_id"`
				ProfileKey string `json:"profile_key"`
				BotKey     string `json:"bot_key"`
			}
			if json.Unmarshal([]byte(raw), &env) == nil {
				if trace.Actor == "" {
					if env.Actor != "" {
						trace.Actor = env.Actor
					} else if env.BotKey != "" {
						trace.Actor = env.BotKey
					}
				}
				if trace.SessionID == "" {
					trace.SessionID = env.SessionID
				}
				if trace.TurnID == "" {
					trace.TurnID = env.TurnID
				}
				if trace.RunID == "" {
					trace.RunID = env.RunID
				}
				if trace.StepID == "" {
					trace.StepID = env.StepID
				}
				if trace.ProfileKey == "" {
					trace.ProfileKey = env.ProfileKey
				}
			} else if trace.Actor == "" {
				trace.Actor = raw
			}
		} else if trace.Actor == "" {
			trace.Actor = raw
		}
	}
	if v := strings.TrimSpace(r.Header.Get(accessSessionHeader)); v != "" {
		trace.SessionID = v
	}
	if v := strings.TrimSpace(r.Header.Get(accessTurnHeader)); v != "" {
		trace.TurnID = v
	}
	if v := strings.TrimSpace(r.Header.Get(accessRunHeader)); v != "" {
		trace.RunID = v
	}
	if v := strings.TrimSpace(r.Header.Get(accessStepHeader)); v != "" {
		trace.StepID = v
	}
	if v := strings.TrimSpace(r.Header.Get(accessProfileHeader)); v != "" {
		trace.ProfileKey = v
	}
	if strings.TrimSpace(trace.Actor) == "" {
		trace.Actor = "api"
	}
	return trace
}

func decodeAccessBody(r *http.Request, dst any, required bool) error {
	raw, err := io.ReadAll(io.LimitReader(r.Body, accessBodyLimit+1))
	if err != nil {
		return err
	}
	if len(raw) > accessBodyLimit {
		return errors.New("请求体过大")
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		if required {
			return errors.New("请求体不能为空")
		}
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("请求体只能包含单个 JSON 对象")
	}
	return nil
}

func (s *Server) handleAccessTargets(w http.ResponseWriter, r *http.Request) {
	if s.access == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "访问代理服务未启用")
		return
	}
	switch r.Method {
	case http.MethodGet:
		items, err := s.access.Targets(r.Context())
		if err != nil {
			writeAccessError(w, err)
			return
		}
		filtered, err := s.filterAccessTargets(r, items)
		if err != nil {
			writeCMDBError(w, err)
			return
		}
		writeAPIJSON(w, http.StatusOK, accessListResponse[access.Target]{Items: filtered})
	case http.MethodPost:
		var in accessTargetInput
		if err := decodeAccessBody(r, &in, true); err != nil {
			writeAPIError(w, http.StatusBadRequest, "请求体无效: "+err.Error())
			return
		}
		actor := accessTraceFromRequest(r).Actor
		ciKey := strings.TrimSpace(in.CIKey)
		if ciKey != "" {
			// Validate the CI before writing the target (K2).
			if s.cmdb == nil {
				writeAPIError(w, http.StatusServiceUnavailable, "CMDB 服务未启用")
				return
			}
			ci, err := s.cmdb.GetCI(r.Context(), ciKey)
			if err != nil {
				writeCMDBError(w, err)
				return
			}
			if ci.Status == cmdb.StatusRetired {
				writeCMDBError(w, fmt.Errorf("%w: %s", cmdb.ErrRetired, ciKey))
				return
			}
		}
		target, err := s.access.PutTarget(r.Context(), in.target(), actor)
		if err != nil {
			writeAccessError(w, err)
			return
		}
		if ciKey != "" {
			if _, err := s.cmdb.AddLink(r.Context(), actor, cmdb.LinkInput{
				CIKey: ciKey, RefKind: cmdb.RefAccessTarget, RefKey: target.Key, Role: "access",
			}); err != nil {
				// The target exists; the bind failed. Name the target so an
				// operator can add the link by hand (single_ref prevents doubles).
				writeAPIError(w, http.StatusInternalServerError, fmt.Sprintf(
					"target %s 已写入，但绑定到 %s 失败: %v；请人工执行 silphium cmdb link add %s access_target %s",
					target.Key, ciKey, err, ciKey, target.Key))
				return
			}
		}
		writeAPIJSON(w, http.StatusOK, target)
	default:
		w.Header().Set("Allow", "GET, POST")
		writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// filterAccessTargets applies the optional ci / project / env / kind / q
// filters of GET /api/access/targets. ci resolves through the CMDB ledger's
// access_target links; when CMDB is not enabled ci is ignored. Unknown CIs
// simply match nothing.
func (s *Server) filterAccessTargets(r *http.Request, items []access.Target) ([]access.Target, error) {
	q := r.URL.Query()
	ci := strings.TrimSpace(q.Get("ci"))
	project := strings.TrimSpace(q.Get("project"))
	env := strings.TrimSpace(q.Get("env"))
	kind := strings.TrimSpace(q.Get("kind"))
	needle := strings.ToLower(strings.TrimSpace(q.Get("q")))
	var allowed map[string]bool
	if ci != "" && s.cmdb != nil {
		keys, err := s.cmdb.LinkedTargetKeys(r.Context(), ci)
		if err != nil {
			return nil, err
		}
		allowed = make(map[string]bool, len(keys))
		for _, k := range keys {
			allowed[k] = true
		}
	}
	out := make([]access.Target, 0, len(items))
	for _, t := range items {
		if allowed != nil && !allowed[t.Key] {
			continue
		}
		if project != "" && t.Project != project {
			continue
		}
		if env != "" && t.Env != env {
			continue
		}
		if kind != "" && t.Kind != kind {
			continue
		}
		if needle != "" {
			hay := strings.ToLower(t.Key + "\n" + t.Name + "\n" + t.Address)
			if !strings.Contains(hay, needle) {
				continue
			}
		}
		out = append(out, t)
	}
	return out, nil
}

func (s *Server) handleAccessGateways(w http.ResponseWriter, r *http.Request) {
	if s.access == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "访问代理服务未启用")
		return
	}
	switch r.Method {
	case http.MethodGet:
		items, err := s.access.Gateways(r.Context())
		if err != nil {
			writeAccessError(w, err)
			return
		}
		writeAPIJSON(w, http.StatusOK, accessListResponse[access.Gateway]{Items: items})
	case http.MethodPost:
		var in accessGatewayInput
		if err := decodeAccessBody(r, &in, true); err != nil {
			writeAPIError(w, http.StatusBadRequest, "请求体无效: "+err.Error())
			return
		}
		gateway, err := s.access.PutGateway(r.Context(), in.gateway(), accessTraceFromRequest(r).Actor)
		if err != nil {
			writeAccessError(w, err)
			return
		}
		writeAPIJSON(w, http.StatusOK, gateway)
	default:
		w.Header().Set("Allow", "GET, POST")
		writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleAccessAccounts(w http.ResponseWriter, r *http.Request) {
	if s.access == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "访问代理服务未启用")
		return
	}
	switch r.Method {
	case http.MethodGet:
		items, err := s.access.Accounts(r.Context(), strings.TrimSpace(r.URL.Query().Get("target")))
		if err != nil {
			writeAccessError(w, err)
			return
		}
		writeAPIJSON(w, http.StatusOK, accessListResponse[access.Account]{Items: items})
	case http.MethodPost:
		var in accessAccountInput
		if err := decodeAccessBody(r, &in, true); err != nil {
			writeAPIError(w, http.StatusBadRequest, "请求体无效: "+err.Error())
			return
		}
		account, err := s.access.PutAccount(r.Context(), in.account(), accessTraceFromRequest(r).Actor)
		if err != nil {
			writeAccessError(w, err)
			return
		}
		writeAPIJSON(w, http.StatusOK, account)
	default:
		w.Header().Set("Allow", "GET, POST")
		writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleAccessGrants(w http.ResponseWriter, r *http.Request) {
	if s.access == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "访问代理服务未启用")
		return
	}
	switch r.Method {
	case http.MethodGet:
		items, err := s.access.Grants(r.Context(), strings.TrimSpace(r.URL.Query().Get("target")))
		if err != nil {
			writeAccessError(w, err)
			return
		}
		writeAPIJSON(w, http.StatusOK, accessListResponse[access.Grant]{Items: items})
	case http.MethodPost:
		var in accessGrantInput
		if err := decodeAccessBody(r, &in, true); err != nil {
			writeAPIError(w, http.StatusBadRequest, "请求体无效: "+err.Error())
			return
		}
		grant, err := s.access.PutGrant(r.Context(), in.grant(), accessTraceFromRequest(r).Actor)
		if err != nil {
			writeAccessError(w, err)
			return
		}
		writeAPIJSON(w, http.StatusOK, grant)
	default:
		w.Header().Set("Allow", "GET, POST")
		writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleAccessExec(w http.ResponseWriter, r *http.Request) {
	if s.access == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "访问代理服务未启用")
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req access.ExecRequest
	if err := decodeAccessBody(r, &req, true); err != nil {
		writeAPIError(w, http.StatusBadRequest, "请求体无效: "+err.Error())
		return
	}
	if ciKey := strings.TrimSpace(req.CI); ciKey != "" {
		if strings.TrimSpace(req.TargetKey) != "" {
			writeDBInputError(w, dbInputErr(http.StatusBadRequest, "validation", "ci 与 target 不能同时给出"))
			return
		}
		if s.cmdb == nil {
			writeAPIError(w, http.StatusServiceUnavailable, "CMDB 服务未启用")
			return
		}
		if _, err := s.ensureDerivedDBTarget(r.Context(), ciKey); err != nil {
			if writeDBInputError(w, err) {
				return
			}
			writeAccessError(w, err)
			return
		}
		req.TargetKey = ciKey
		req.CI = ""
	}
	result, err := s.access.Exec(r.Context(), accessTraceFromRequest(r), req)
	if err != nil {
		writeAccessExecError(w, result, err)
		return
	}
	writeAPIJSON(w, http.StatusOK, result)
}

func (s *Server) handleAccessSessions(w http.ResponseWriter, r *http.Request) {
	if s.access == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "访问代理服务未启用")
		return
	}
	q := r.URL.Query()
	limit := 50
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			writeAPIError(w, http.StatusBadRequest, "limit 无效")
			return
		}
		limit = parsed
	}
	items, err := s.access.Sessions(r.Context(), access.SessionFilter{
		TargetKey: strings.TrimSpace(q.Get("target")),
		Status:    strings.TrimSpace(q.Get("status")),
		TraceID:   strings.TrimSpace(q.Get("trace")),
		Limit:     limit,
	})
	if err != nil {
		writeAccessError(w, err)
		return
	}
	writeAPIJSON(w, http.StatusOK, accessListResponse[access.Session]{Items: items})
}

func (s *Server) handleAccessSession(w http.ResponseWriter, r *http.Request) {
	if s.access == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "访问代理服务未启用")
		return
	}
	key := strings.TrimSpace(r.PathValue("key"))
	if key == "" {
		writeAPIError(w, http.StatusBadRequest, "session key 不能为空")
		return
	}
	session, err := s.access.Session(r.Context(), key)
	if err != nil {
		writeAccessError(w, err)
		return
	}
	writeAPIJSON(w, http.StatusOK, session)
}

func (s *Server) handleAccessSessionEvents(w http.ResponseWriter, r *http.Request) {
	if s.access == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "访问代理服务未启用")
		return
	}
	key := strings.TrimSpace(r.PathValue("key"))
	if key == "" {
		writeAPIError(w, http.StatusBadRequest, "session key 不能为空")
		return
	}
	events, err := s.access.Events(r.Context(), key)
	if err != nil {
		writeAccessError(w, err)
		return
	}
	writeAPIJSON(w, http.StatusOK, accessListResponse[access.Event]{Items: events})
}

func (s *Server) handleAccessSessionRecording(w http.ResponseWriter, r *http.Request) {
	if s.access == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "访问代理服务未启用")
		return
	}
	key := strings.TrimSpace(r.PathValue("key"))
	if key == "" {
		writeAPIError(w, http.StatusBadRequest, "session key 不能为空")
		return
	}
	view, err := s.access.Recording(r.Context(), key)
	if err != nil {
		writeAccessError(w, err)
		return
	}
	writeAPIJSON(w, http.StatusOK, view)
}

func (s *Server) handleAccessSessionCancel(w http.ResponseWriter, r *http.Request) {
	if s.access == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "访问代理服务未启用")
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	key := strings.TrimSpace(r.PathValue("key"))
	if key == "" {
		writeAPIError(w, http.StatusBadRequest, "session key 不能为空")
		return
	}
	var in accessDecisionInput
	if err := decodeAccessBody(r, &in, false); err != nil {
		writeAPIError(w, http.StatusBadRequest, "请求体无效: "+err.Error())
		return
	}
	actor := accessTraceFromRequest(r).Actor
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		reason = strings.TrimSpace(in.Comment)
	}
	session, err := s.access.Cancel(r.Context(), key, actor, reason)
	if err != nil {
		writeAccessError(w, err)
		return
	}
	writeAPIJSON(w, http.StatusOK, session)
}

func (s *Server) handleAccessSessionApprove(w http.ResponseWriter, r *http.Request) {
	if s.access == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "访问代理服务未启用")
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	key := strings.TrimSpace(r.PathValue("key"))
	if key == "" {
		writeAPIError(w, http.StatusBadRequest, "session key 不能为空")
		return
	}
	var in accessDecisionInput
	if err := decodeAccessBody(r, &in, false); err != nil {
		writeAPIError(w, http.StatusBadRequest, "请求体无效: "+err.Error())
		return
	}
	comment := strings.TrimSpace(in.Comment)
	session, err := s.access.Approve(r.Context(), key, accessTraceFromRequest(r).Actor, comment)
	if err != nil {
		writeAccessError(w, err)
		return
	}
	writeAPIJSON(w, http.StatusOK, session)
}

func (s *Server) handleAccessSessionReject(w http.ResponseWriter, r *http.Request) {
	if s.access == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "访问代理服务未启用")
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	key := strings.TrimSpace(r.PathValue("key"))
	if key == "" {
		writeAPIError(w, http.StatusBadRequest, "session key 不能为空")
		return
	}
	var in accessDecisionInput
	if err := decodeAccessBody(r, &in, false); err != nil {
		writeAPIError(w, http.StatusBadRequest, "请求体无效: "+err.Error())
		return
	}
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		reason = strings.TrimSpace(in.Comment)
	}
	session, err := s.access.Reject(r.Context(), key, accessTraceFromRequest(r).Actor, reason)
	if err != nil {
		writeAccessError(w, err)
		return
	}
	writeAPIJSON(w, http.StatusOK, session)
}

func (s *Server) handleAccessSessionTrustHostKey(w http.ResponseWriter, r *http.Request) {
	if s.access == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "访问代理服务未启用")
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	key := strings.TrimSpace(r.PathValue("key"))
	if key == "" {
		writeAPIError(w, http.StatusBadRequest, "session key 不能为空")
		return
	}
	hk, err := s.access.TrustHostKey(r.Context(), key, accessTraceFromRequest(r).Actor)
	if err != nil {
		writeAccessError(w, err)
		return
	}
	writeAPIJSON(w, http.StatusOK, hk)
}

// handleAccessDatabases serves GET /api/access/databases: the CMDB database
// CIs with their normalized engine, target, secret availability and readiness.
func (s *Server) handleAccessDatabases(w http.ResponseWriter, r *http.Request) {
	if s.access == nil || s.cmdb == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "访问代理服务或 CMDB 服务未启用")
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	query := r.URL.Query()
	limit := databasesDefaultLimit
	if raw := strings.TrimSpace(query.Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			writeDBInputError(w, dbInputErr(http.StatusBadRequest, "validation", "limit 必须是正整数"))
			return
		}
		limit = n
	}
	res, err := s.listDatabases(r.Context(), query.Get("q"), query.Get("status"), limit)
	if err != nil {
		if writeDBInputError(w, err) {
			return
		}
		writeAccessError(w, err)
		return
	}
	writeAPIJSON(w, http.StatusOK, res)
}

func writeAccessError(w http.ResponseWriter, err error) {
	writeAPIJSON(w, accessHTTPStatus(err), map[string]string{
		"error": err.Error(), "kind": access.ErrorKind(err),
	})
}

func writeAccessExecError(w http.ResponseWriter, result access.ExecResult, err error) {
	resp := struct {
		Error   string          `json:"error"`
		Kind    string          `json:"kind"`
		Session *access.Session `json:"session,omitempty"`
	}{Error: err.Error(), Kind: access.ErrorKind(err)}
	if result.Session.Key != "" {
		session := result.Session
		resp.Session = &session
	}
	writeAPIJSON(w, accessHTTPStatus(err), resp)
}

func accessHTTPStatus(err error) int {
	switch {
	case err == nil:
		return http.StatusOK
	case errors.Is(err, access.ErrValidation):
		return http.StatusBadRequest
	case errors.Is(err, access.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, access.ErrExists), errors.Is(err, access.ErrConflict),
		errors.Is(err, access.ErrSessionClosed):
		return http.StatusConflict
	case errors.Is(err, access.ErrUnsupportedProtocol):
		return http.StatusNotImplemented
	case errors.Is(err, access.ErrRecordingLimit), errors.Is(err, access.ErrOutputLimit):
		return http.StatusRequestEntityTooLarge
	case errors.Is(err, access.ErrTimeout):
		return http.StatusGatewayTimeout
	case errors.Is(err, access.ErrConnectFailed), errors.Is(err, access.ErrExecFailed):
		return http.StatusBadGateway
	case errors.Is(err, access.ErrSecretUnavailable):
		return http.StatusFailedDependency
	case errors.Is(err, access.ErrDenied), errors.Is(err, access.ErrApprovalRequired),
		errors.Is(err, access.ErrApprovalRejected), errors.Is(err, access.ErrHostKeyUntrusted),
		errors.Is(err, access.ErrHostKeyMismatch), errors.Is(err, access.ErrHostKeyRejected):
		return http.StatusForbidden
	default:
		return http.StatusInternalServerError
	}
}
