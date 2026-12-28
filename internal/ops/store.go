package ops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/surrealdb/surrealdb.go/v2"
	"github.com/surrealdb/surrealdb.go/v2/pkg/models"

	"github.com/eomecon/silphium/internal/store"
)

// Event kinds written to ops_event. Every state mutation appends exactly one
// event in the same transaction as the row change.
const (
	EventCapabilityRegistered     = "capability.registered"
	EventAdapterRegistered        = "adapter.registered"
	EventProfileCreated           = "profile.created"
	EventProfileUpdated           = "profile.updated"
	EventPlaybookCreated          = "playbook.created"
	EventPlaybookUpdated          = "playbook.updated"
	EventPlaybookVersionDrafted   = "playbook_version.drafted"
	EventPlaybookVersionUpdated   = "playbook_version.updated"
	EventPlaybookVersionConfirmed = "playbook_version.confirmed"
	EventPlaybookVersionRetired   = "playbook_version.retired"
	EventRunStarted               = "run.started"
	EventRunUpdated               = "run.updated"
	EventRunInterrupted           = "run.interrupted"
	EventRunResumed               = "run.resumed"
	EventStepCreated              = "step.created"
	EventStepUpdated              = "step.updated"
	EventGateRequested            = "gate.requested"
	EventGateDecided              = "gate.decided"
	EventGateCancelled            = "gate.cancelled"
	EventEvidenceRecorded         = "evidence.recorded"
	EventLockAcquired             = "lock.acquired"
	EventLockRenewed              = "lock.renewed"
	EventLockReleased             = "lock.released"
)

const (
	markerImmutable    = "ops_immutable"
	markerRevConflict  = "ops_rev_conflict"
	markerGateConflict = "ops_gate_conflict"
	markerGatePending  = "ops_gate_pending"
	markerLockConflict = "ops_lock_conflict"
	markerNotFound     = "ops_not_found"
	markerExists       = "ops_exists"
	markerValidation   = "ops_validation"
)

// Store persists the ops ledger on the shared SurrealDB connection.
type Store struct {
	db *store.Store
}

func NewStore(db *store.Store) *Store {
	return &Store{db: db}
}

type capabilityRow struct {
	ID           *models.RecordID `json:"id"`
	Key          string           `json:"key"`
	Version      int              `json:"version"`
	Name         string           `json:"name"`
	Description  string           `json:"description"`
	InputSchema  map[string]any   `json:"input_schema"`
	OutputSchema map[string]any   `json:"output_schema"`
	Effect       string           `json:"effect"`
	Risk         string           `json:"risk"`
	Idempotent   bool             `json:"idempotent"`
	TimeoutSec   int              `json:"timeout_sec"`
	Docs         string           `json:"docs"`
	SourceSkill  string           `json:"source_skill"`
	PackageHash  string           `json:"package_hash"`
	CreatedAt    time.Time        `json:"created_at"`
	CreatedBy    string           `json:"created_by"`
}

func (r capabilityRow) capability() Capability {
	return Capability{
		ID: recordIDString(r.ID), Key: r.Key, Version: r.Version, Name: r.Name,
		Description: r.Description, InputSchema: r.InputSchema, OutputSchema: r.OutputSchema,
		Effect: r.Effect, Risk: r.Risk, Idempotent: r.Idempotent, TimeoutSec: r.TimeoutSec,
		Docs: r.Docs, SourceSkill: r.SourceSkill, PackageHash: r.PackageHash,
		CreatedAt: r.CreatedAt, CreatedBy: r.CreatedBy,
	}
}

type adapterRow struct {
	ID                *models.RecordID  `json:"id"`
	Key               string            `json:"key"`
	Version           int               `json:"version"`
	Capability        string            `json:"capability"`
	CapabilityVersion int               `json:"capability_version"`
	Kind              string            `json:"kind"`
	Command           string            `json:"command"`
	ArgsTemplate      []string          `json:"args_template"`
	URL               string            `json:"url"`
	Method            string            `json:"method"`
	HeadersRef        map[string]string `json:"headers_ref"`
	EnvAllowlist      []string          `json:"env_allowlist"`
	Workdir           string            `json:"workdir"`
	Mounts            []map[string]any  `json:"mounts"`
	Network           string            `json:"network"`
	Image             string            `json:"image"`
	TimeoutSec        int               `json:"timeout_sec"`
	MaxOutputBytes    int               `json:"max_output_bytes"`
	SourceSkill       string            `json:"source_skill"`
	PackagePath       string            `json:"package_path"`
	PackageHash       string            `json:"package_hash"`
	CreatedAt         time.Time         `json:"created_at"`
	CreatedBy         string            `json:"created_by"`
}

func (r adapterRow) adapter() Adapter {
	args := r.ArgsTemplate
	if args == nil {
		args = []string{}
	}
	env := r.EnvAllowlist
	if env == nil {
		env = []string{}
	}
	return Adapter{
		ID: recordIDString(r.ID), Key: r.Key, Version: r.Version,
		Capability: r.Capability, CapabilityVersion: r.CapabilityVersion,
		Kind: r.Kind, Command: r.Command, ArgsTemplate: args, URL: r.URL,
		Method: r.Method, HeadersRef: r.HeadersRef, EnvAllowlist: env,
		Workdir: r.Workdir, Mounts: r.Mounts, Network: r.Network, Image: r.Image,
		TimeoutSec: r.TimeoutSec, MaxOutputBytes: r.MaxOutputBytes,
		SourceSkill: r.SourceSkill, PackagePath: r.PackagePath,
		PackageHash: r.PackageHash, CreatedAt: r.CreatedAt, CreatedBy: r.CreatedBy,
	}
}

func recordIDString(id *models.RecordID) string {
	if id == nil || id.ID == nil {
		return ""
	}
	return fmt.Sprintf("%s:%v", id.Table, id.ID)
}

func recordRef(table, id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	if strings.Contains(id, ":") {
		return id
	}
	return table + ":" + id
}

func optionalValue(has bool, value any) any {
	if has {
		return value
	}
	return map[string]any{}
}

func stringMapAny(m map[string]string) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func actorParams(vars map[string]any, a Actor) {
	actorParamsWithSuffix(vars, a, "")
}

func actorParamsWithSuffix(vars map[string]any, a Actor, suffix string) {
	vars["actorSessionID"+suffix] = a.SessionID
	vars["actorTurnID"+suffix] = a.TurnID
	vars["actorBotKey"+suffix] = a.BotKey
	vars["actorWorkItemID"+suffix] = a.WorkItemID
	vars["actorStageRunID"+suffix] = a.StageRunID
	vars["actorDispatchID"+suffix] = a.DispatchID
}

type eventSpec struct {
	Kind            string
	RunID           string
	RunFromRow      bool
	StepID          string
	GateID          string
	GateFromRow     bool
	PlaybookKey     string
	PlaybookVersion int
	ProfileKey      string
	Actor           Actor
	Reason          string
	Payload         map[string]any
}

func eventStmt(e eventSpec, vars map[string]any) surrealdb.QueryStmt {
	return eventStmtWithSuffix(e, vars, "")
}

// eventStmtWithSuffix appends suffix to every variable name so multiple events
// can live in one QueryRaw transaction without variable collisions.
func eventStmtWithSuffix(e eventSpec, vars map[string]any, suffix string) surrealdb.QueryStmt {
	runExpr := "NONE"
	switch {
	case e.RunFromRow:
		runExpr = "$row[0].id"
	case strings.TrimSpace(e.RunID) != "":
		runExpr = "type::record(" + "$eventRun" + suffix + ")"
	}
	gateExpr := "NONE"
	switch {
	case e.GateFromRow:
		gateExpr = "$row[0].id"
	case strings.TrimSpace(e.GateID) != "":
		gateExpr = "type::record(" + "$eventGate" + suffix + ")"
	}
	vars["eventKind"+suffix] = e.Kind
	vars["eventRun"+suffix] = recordRef("ops_run", e.RunID)
	vars["eventStepID"+suffix] = e.StepID
	vars["eventGate"+suffix] = recordRef("ops_gate", e.GateID)
	vars["eventPlaybookKey"+suffix] = e.PlaybookKey
	vars["eventPlaybookVersion"+suffix] = e.PlaybookVersion
	vars["eventProfileKey"+suffix] = e.ProfileKey
	vars["eventReason"+suffix] = e.Reason
	payload := e.Payload
	if payload == nil {
		payload = map[string]any{}
	}
	vars["hasEventPayload"+suffix] = len(payload) > 0
	vars["eventPayload"+suffix] = payload
	actorParamsWithSuffix(vars, e.Actor, suffix)
	return surrealdb.QueryStmt{
		SQL: fmt.Sprintf(`CREATE ops_event SET ts = $now, kind = $eventKind%s,
			run = %s, step_id = $eventStepID%s, gate_id = %s,
			playbook_key = $eventPlaybookKey%s, playbook_version = $eventPlaybookVersion%s,
			profile_key = $eventProfileKey%s,
			session_id = $actorSessionID%s, turn_id = $actorTurnID%s, bot_key = $actorBotKey%s,
			work_item_id = $actorWorkItemID%s, stage_run_id = $actorStageRunID%s,
			dispatch_id = $actorDispatchID%s, reason = $eventReason%s,
			payload = IF $hasEventPayload%s THEN $eventPayload%s ELSE NONE END;`,
			suffix, runExpr, suffix, gateExpr,
			suffix, suffix, suffix, suffix, suffix, suffix, suffix, suffix, suffix, suffix, suffix, suffix),
		Vars: vars,
	}
}

func (s *Store) runTx(ctx context.Context, queries []surrealdb.QueryStmt, dest any) error {
	if err := store.QueryRaw(ctx, s.db, &queries); err != nil {
		return err
	}
	if err := txFailure(queries); err != nil {
		return err
	}
	if dest != nil {
		if err := queries[len(queries)-1].GetResult(dest); err != nil {
			return fmt.Errorf("解码 ops 事务结果失败: %w", err)
		}
	}
	return nil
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
		case strings.Contains(msg, markerImmutable):
			return fmt.Errorf("%w: %s", ErrImmutable, msg)
		case strings.Contains(msg, markerRevConflict):
			return fmt.Errorf("%w: %s", ErrConflict, msg)
		case strings.Contains(msg, markerGateConflict):
			return fmt.Errorf("%w: %s", ErrGateConflict, msg)
		case strings.Contains(msg, markerGatePending):
			return fmt.Errorf("%w: 该确认点已有待处理请求", ErrGateConflict)
		case strings.Contains(msg, markerLockConflict):
			return fmt.Errorf("%w: %s", ErrLockConflict, msg)
		case strings.Contains(msg, markerNotFound):
			return fmt.Errorf("%w: %s", ErrNotFound, msg)
		case strings.Contains(msg, markerValidation):
			return fmt.Errorf("%w: %s", ErrValidation, msg)
		case strings.Contains(msg, markerExists), strings.Contains(msg, "already contains"):
			return fmt.Errorf("%w: %s", ErrExists, msg)
		}
		if first == "" && !strings.Contains(msg, "failed transaction") &&
			!strings.Contains(msg, "not executed due to a failed transaction") {
			first = msg
		}
	}
	if first != "" {
		return fmt.Errorf("ops 事务失败: %s", first)
	}
	return nil
}

func mapQueryError(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "already contains"):
		return fmt.Errorf("%w: %s", ErrExists, msg)
	case strings.Contains(strings.ToLower(msg), "transaction conflict"),
		strings.Contains(strings.ToLower(msg), "write conflict"):
		return fmt.Errorf("%w: %s", ErrConflict, msg)
	case strings.Contains(msg, markerValidation):
		return fmt.Errorf("%w: %s", ErrValidation, msg)
	default:
		return err
	}
}

func validateCapability(c Capability) error {
	if strings.TrimSpace(c.Key) == "" {
		return fmt.Errorf("%w: capability key 不能为空", ErrValidation)
	}
	if c.Version <= 0 {
		return fmt.Errorf("%w: capability version 必须大于 0", ErrValidation)
	}
	switch c.Effect {
	case EffectRead, EffectWrite, EffectDestructive:
	default:
		return fmt.Errorf("%w: capability effect 必须是 read/write/destructive", ErrValidation)
	}
	return nil
}

func sameCapability(a, b Capability) bool {
	return a.Key == b.Key && a.Version == b.Version && a.Name == b.Name &&
		a.Description == b.Description && reflect.DeepEqual(a.InputSchema, b.InputSchema) &&
		reflect.DeepEqual(a.OutputSchema, b.OutputSchema) && a.Effect == b.Effect &&
		a.Risk == b.Risk && a.Idempotent == b.Idempotent && a.TimeoutSec == b.TimeoutSec &&
		a.Docs == b.Docs && a.SourceSkill == b.SourceSkill && a.PackageHash == b.PackageHash
}

func validateAdapter(a Adapter) error {
	if strings.TrimSpace(a.Key) == "" {
		return fmt.Errorf("%w: adapter key 不能为空", ErrValidation)
	}
	if a.Version <= 0 {
		return fmt.Errorf("%w: adapter version 必须大于 0", ErrValidation)
	}
	if strings.TrimSpace(a.Capability) == "" || a.CapabilityVersion <= 0 {
		return fmt.Errorf("%w: adapter 必须指向已声明的 capability 版本", ErrValidation)
	}
	switch a.Kind {
	case AdapterKindCLI, AdapterKindHTTP:
	default:
		return fmt.Errorf("%w: adapter kind 必须是 cli/http", ErrValidation)
	}
	if a.Kind == AdapterKindCLI && strings.TrimSpace(a.Command) == "" {
		return fmt.Errorf("%w: cli adapter 缺少 command", ErrValidation)
	}
	if a.Kind == AdapterKindHTTP && strings.TrimSpace(a.URL) == "" {
		return fmt.Errorf("%w: http adapter 缺少 url", ErrValidation)
	}
	return nil
}

func sameAdapter(a, b Adapter) bool {
	return a.Key == b.Key && a.Version == b.Version && a.Capability == b.Capability &&
		a.CapabilityVersion == b.CapabilityVersion && a.Kind == b.Kind &&
		a.Command == b.Command && reflect.DeepEqual(a.ArgsTemplate, b.ArgsTemplate) &&
		a.URL == b.URL && a.Method == b.Method && reflect.DeepEqual(a.HeadersRef, b.HeadersRef) &&
		reflect.DeepEqual(a.EnvAllowlist, b.EnvAllowlist) && a.Workdir == b.Workdir &&
		reflect.DeepEqual(a.Mounts, b.Mounts) && a.Network == b.Network && a.Image == b.Image &&
		a.TimeoutSec == b.TimeoutSec && a.MaxOutputBytes == b.MaxOutputBytes &&
		a.SourceSkill == b.SourceSkill && a.PackagePath == b.PackagePath &&
		a.PackageHash == b.PackageHash
}

// ---- capabilities ---------------------------------------------------------

func (s *Store) RegisterCapability(ctx context.Context, c Capability, actor Actor) (Capability, error) {
	if err := validateCapability(c); err != nil {
		return Capability{}, err
	}
	existing, err := s.GetCapability(ctx, c.Key, c.Version)
	if err == nil {
		if sameCapability(existing, c) {
			return existing, nil
		}
		return Capability{}, fmt.Errorf("%w: capability %s@%d 已注册且内容不同", ErrExists, c.Key, c.Version)
	}
	if !isNotFound(err) {
		return Capability{}, err
	}
	now := time.Now().UTC()
	if c.CreatedAt.IsZero() {
		c.CreatedAt = now
	}
	if c.Risk == "" {
		c.Risk = "low"
	}
	vars := map[string]any{
		"key": c.Key, "version": c.Version, "name": c.Name, "description": c.Description,
		"hasInput": len(c.InputSchema) > 0, "inputSchema": optionalValue(len(c.InputSchema) > 0, c.InputSchema),
		"hasOutput": len(c.OutputSchema) > 0, "outputSchema": optionalValue(len(c.OutputSchema) > 0, c.OutputSchema),
		"effect": c.Effect, "risk": c.Risk, "idempotent": c.Idempotent,
		"timeoutSec": c.TimeoutSec, "docs": c.Docs, "sourceSkill": c.SourceSkill,
		"packageHash": c.PackageHash, "createdAt": c.CreatedAt, "createdBy": c.CreatedBy,
		"now": now,
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (CREATE ops_capability SET key = $key, version = $version,
			name = $name, description = $description,
			input_schema = IF $hasInput THEN $inputSchema ELSE NONE END,
			output_schema = IF $hasOutput THEN $outputSchema ELSE NONE END,
			effect = $effect, risk = $risk, idempotent = $idempotent,
			timeout_sec = $timeoutSec, docs = $docs, source_skill = $sourceSkill,
			package_hash = $packageHash, created_at = $createdAt, created_by = $createdBy
			RETURN AFTER);`, Vars: vars},
		eventStmt(eventSpec{
			Kind: EventCapabilityRegistered, Actor: actor,
			Payload: map[string]any{"key": c.Key, "version": c.Version, "package_hash": c.PackageHash},
		}, vars),
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	var created []capabilityRow
	if err := s.runTx(ctx, queries, &created); err != nil {
		return Capability{}, mapQueryError(err)
	}
	if len(created) == 0 {
		return Capability{}, fmt.Errorf("创建 capability 后未返回行")
	}
	return created[0].capability(), nil
}

func (s *Store) GetCapability(ctx context.Context, key string, version int) (Capability, error) {
	rows, err := store.QueryMany[capabilityRow](ctx, s.db, `
		SELECT * FROM ops_capability WHERE key = $key AND version = $version LIMIT 1;`,
		map[string]any{"key": key, "version": version})
	if err != nil {
		return Capability{}, err
	}
	if len(rows) == 0 {
		return Capability{}, fmt.Errorf("%w: capability %s@%d", ErrNotFound, key, version)
	}
	return rows[0].capability(), nil
}

func (s *Store) ListCapabilities(ctx context.Context) ([]Capability, error) {
	rows, err := store.QueryMany[capabilityRow](ctx, s.db, `
		SELECT * FROM ops_capability ORDER BY key ASC, version DESC;`, nil)
	if err != nil {
		return nil, err
	}
	out := make([]Capability, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.capability())
	}
	return out, nil
}

// ---- adapters -------------------------------------------------------------

func (s *Store) RegisterAdapter(ctx context.Context, a Adapter, actor Actor) (Adapter, error) {
	if err := validateAdapter(a); err != nil {
		return Adapter{}, err
	}
	if _, err := s.GetCapability(ctx, a.Capability, a.CapabilityVersion); err != nil {
		if isNotFound(err) {
			return Adapter{}, fmt.Errorf("%w: adapter 指向的 capability %s@%d 不存在", ErrValidation, a.Capability, a.CapabilityVersion)
		}
		return Adapter{}, err
	}
	existing, err := s.GetAdapter(ctx, a.Key, a.Version)
	if err == nil {
		if sameAdapter(existing, a) {
			return existing, nil
		}
		return Adapter{}, fmt.Errorf("%w: adapter %s@%d 已注册且内容不同", ErrExists, a.Key, a.Version)
	}
	if !isNotFound(err) {
		return Adapter{}, err
	}
	now := time.Now().UTC()
	if a.CreatedAt.IsZero() {
		a.CreatedAt = now
	}
	args := a.ArgsTemplate
	if args == nil {
		args = []string{}
	}
	env := a.EnvAllowlist
	if env == nil {
		env = []string{}
	}
	vars := map[string]any{
		"key": a.Key, "version": a.Version, "capability": a.Capability,
		"capabilityVersion": a.CapabilityVersion, "kind": a.Kind, "command": a.Command,
		"argsTemplate": args, "url": a.URL, "method": a.Method,
		"hasHeadersRef": len(a.HeadersRef) > 0, "headersRef": stringMapAny(a.HeadersRef),
		"envAllowlist": env, "workdir": a.Workdir,
		"hasMounts": len(a.Mounts) > 0, "mounts": a.Mounts,
		"network": a.Network, "image": a.Image, "timeoutSec": a.TimeoutSec,
		"maxOutputBytes": a.MaxOutputBytes, "sourceSkill": a.SourceSkill,
		"packagePath": a.PackagePath, "packageHash": a.PackageHash,
		"createdAt": a.CreatedAt, "createdBy": a.CreatedBy, "now": now,
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (CREATE ops_adapter SET key = $key, version = $version,
			capability = $capability, capability_version = $capabilityVersion,
			kind = $kind, command = $command, args_template = $argsTemplate,
			url = $url, method = $method,
			headers_ref = IF $hasHeadersRef THEN $headersRef ELSE NONE END,
			env_allowlist = $envAllowlist, workdir = $workdir,
			mounts = IF $hasMounts THEN $mounts ELSE NONE END,
			network = $network, image = $image, timeout_sec = $timeoutSec,
			max_output_bytes = $maxOutputBytes, source_skill = $sourceSkill,
			package_path = $packagePath, package_hash = $packageHash,
			created_at = $createdAt, created_by = $createdBy RETURN AFTER);`, Vars: vars},
		eventStmt(eventSpec{
			Kind: EventAdapterRegistered, Actor: actor,
			Payload: map[string]any{
				"key": a.Key, "version": a.Version,
				"capability": a.Capability, "capability_version": a.CapabilityVersion,
			},
		}, vars),
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	var created []adapterRow
	if err := s.runTx(ctx, queries, &created); err != nil {
		return Adapter{}, mapQueryError(err)
	}
	if len(created) == 0 {
		return Adapter{}, fmt.Errorf("创建 adapter 后未返回行")
	}
	return created[0].adapter(), nil
}

func (s *Store) GetAdapter(ctx context.Context, key string, version int) (Adapter, error) {
	rows, err := store.QueryMany[adapterRow](ctx, s.db, `
		SELECT * FROM ops_adapter WHERE key = $key AND version = $version LIMIT 1;`,
		map[string]any{"key": key, "version": version})
	if err != nil {
		return Adapter{}, err
	}
	if len(rows) == 0 {
		return Adapter{}, fmt.Errorf("%w: adapter %s@%d", ErrNotFound, key, version)
	}
	return rows[0].adapter(), nil
}

func (s *Store) ListAdapters(ctx context.Context) ([]Adapter, error) {
	rows, err := store.QueryMany[adapterRow](ctx, s.db, `
		SELECT * FROM ops_adapter ORDER BY key ASC, version DESC;`, nil)
	if err != nil {
		return nil, err
	}
	out := make([]Adapter, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.adapter())
	}
	return out, nil
}

func isNotFound(err error) bool {
	return err != nil && strings.Contains(err.Error(), ErrNotFound.Error())
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func parseCursor(cursor string) int {
	n, err := strconv.Atoi(strings.TrimSpace(cursor))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// ---- profiles -------------------------------------------------------------

type profileRow struct {
	ID         *models.RecordID  `json:"id"`
	Key        string            `json:"key"`
	Project    string            `json:"project"`
	Env        string            `json:"env"`
	Bindings   []Binding         `json:"bindings"`
	Vars       map[string]any    `json:"vars"`
	SecretRefs map[string]string `json:"secret_refs"`
	Policy     map[string]any    `json:"policy"`
	Rev        int               `json:"rev"`
	CreatedAt  time.Time         `json:"created_at"`
	CreatedBy  string            `json:"created_by"`
	UpdatedAt  time.Time         `json:"updated_at"`
	UpdatedBy  string            `json:"updated_by"`
}

func (r profileRow) profile() Profile {
	bindings := r.Bindings
	if bindings == nil {
		bindings = []Binding{}
	}
	return Profile{
		ID: recordIDString(r.ID), Key: r.Key, Project: r.Project, Env: r.Env,
		Bindings: bindings, Vars: r.Vars, SecretRefs: r.SecretRefs, Policy: r.Policy,
		Rev: r.Rev, CreatedAt: r.CreatedAt, CreatedBy: r.CreatedBy,
		UpdatedAt: r.UpdatedAt, UpdatedBy: r.UpdatedBy,
	}
}

func bindingsToAny(bindings []Binding) []map[string]any {
	out := make([]map[string]any, 0, len(bindings))
	for _, b := range bindings {
		item := map[string]any{
			"capability": b.Capability, "capability_version": b.CapabilityVersion,
			"adapter": b.Adapter, "adapter_version": b.AdapterVersion,
		}
		if len(b.Config) > 0 {
			item["config"] = b.Config
		}
		out = append(out, item)
	}
	return out
}

func validateProfile(p Profile) error {
	if strings.TrimSpace(p.Key) == "" {
		return fmt.Errorf("%w: profile key 不能为空", ErrValidation)
	}
	if strings.TrimSpace(p.Project) == "" || strings.TrimSpace(p.Env) == "" {
		return fmt.Errorf("%w: profile 必须包含 project 与 env", ErrValidation)
	}
	for name, ref := range p.SecretRefs {
		if strings.TrimSpace(name) == "" || strings.TrimSpace(ref) == "" {
			return fmt.Errorf("%w: secret_refs 只能保存非空引用", ErrValidation)
		}
	}
	return nil
}

func (s *Store) validateProfileBindings(ctx context.Context, p Profile) error {
	for _, b := range p.Bindings {
		if strings.TrimSpace(b.Capability) == "" || b.CapabilityVersion <= 0 ||
			strings.TrimSpace(b.Adapter) == "" || b.AdapterVersion <= 0 {
			return fmt.Errorf("%w: binding 必须写明 capability 与 adapter 的版本", ErrValidation)
		}
		if _, err := s.GetCapability(ctx, b.Capability, b.CapabilityVersion); err != nil {
			if isNotFound(err) {
				return fmt.Errorf("%w: binding 能力 %s@%d 不存在", ErrValidation, b.Capability, b.CapabilityVersion)
			}
			return err
		}
		a, err := s.GetAdapter(ctx, b.Adapter, b.AdapterVersion)
		if err != nil {
			if isNotFound(err) {
				return fmt.Errorf("%w: binding 适配器 %s@%d 不存在", ErrValidation, b.Adapter, b.AdapterVersion)
			}
			return err
		}
		if a.Capability != b.Capability || a.CapabilityVersion != b.CapabilityVersion {
			return fmt.Errorf("%w: 适配器 %s@%d 不实现能力 %s@%d", ErrValidation,
				b.Adapter, b.AdapterVersion, b.Capability, b.CapabilityVersion)
		}
	}
	return nil
}

func profileVars(p Profile, now time.Time, create bool) map[string]any {
	vars := map[string]any{
		"key": p.Key, "project": p.Project, "env": p.Env,
		"bindings": bindingsToAny(p.Bindings),
		"hasVars":  len(p.Vars) > 0, "vars": optionalValue(len(p.Vars) > 0, p.Vars),
		"hasSecretRefs": len(p.SecretRefs) > 0, "secretRefs": stringMapAny(p.SecretRefs),
		"hasPolicy": len(p.Policy) > 0, "policy": optionalValue(len(p.Policy) > 0, p.Policy),
		"now": now,
	}
	if create {
		vars["createdAt"] = p.CreatedAt
		vars["createdBy"] = p.CreatedBy
	}
	vars["updatedAt"] = p.UpdatedAt
	vars["updatedBy"] = p.UpdatedBy
	return vars
}

func (s *Store) CreateProfile(ctx context.Context, p Profile, actor Actor) (Profile, error) {
	if err := validateProfile(p); err != nil {
		return Profile{}, err
	}
	if _, err := s.GetProfile(ctx, p.Key); err == nil {
		return Profile{}, fmt.Errorf("%w: profile %s", ErrExists, p.Key)
	} else if !isNotFound(err) {
		return Profile{}, err
	}
	if err := s.validateProfileBindings(ctx, p); err != nil {
		return Profile{}, err
	}
	now := time.Now().UTC()
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	if p.UpdatedAt.IsZero() {
		p.UpdatedAt = p.CreatedAt
	}
	if p.UpdatedBy == "" {
		p.UpdatedBy = p.CreatedBy
	}
	p.Rev = 1
	vars := profileVars(p, now, true)
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (CREATE ops_profile SET key = $key, project = $project, env = $env,
			bindings = $bindings,
			vars = IF $hasVars THEN $vars ELSE NONE END,
			secret_refs = IF $hasSecretRefs THEN $secretRefs ELSE NONE END,
			policy = IF $hasPolicy THEN $policy ELSE NONE END,
			rev = 1, created_at = $createdAt, created_by = $createdBy,
			updated_at = $updatedAt, updated_by = $updatedBy RETURN AFTER);`, Vars: vars},
		eventStmt(eventSpec{
			Kind: EventProfileCreated, ProfileKey: p.Key, Actor: actor,
			Payload: map[string]any{"project": p.Project, "env": p.Env, "rev": 1},
		}, vars),
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	var created []profileRow
	if err := s.runTx(ctx, queries, &created); err != nil {
		return Profile{}, mapQueryError(err)
	}
	if len(created) == 0 {
		return Profile{}, fmt.Errorf("创建 profile 后未返回行")
	}
	return created[0].profile(), nil
}

func (s *Store) UpdateProfile(ctx context.Context, p Profile, expectedRev int, actor Actor) (Profile, error) {
	if err := validateProfile(p); err != nil {
		return Profile{}, err
	}
	existing, err := s.GetProfile(ctx, p.Key)
	if err != nil {
		return Profile{}, err
	}
	if existing.Rev != expectedRev {
		return Profile{}, fmt.Errorf("%w: profile %s rev=%d, 期望 %d", ErrConflict, p.Key, existing.Rev, expectedRev)
	}
	if err := s.validateProfileBindings(ctx, p); err != nil {
		return Profile{}, err
	}
	now := time.Now().UTC()
	p.CreatedAt = existing.CreatedAt
	p.CreatedBy = existing.CreatedBy
	p.UpdatedAt = now
	if p.UpdatedBy == "" {
		p.UpdatedBy = existing.UpdatedBy
	}
	vars := profileVars(p, now, false)
	vars["expectedRev"] = expectedRev
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (UPDATE ops_profile SET project = $project, env = $env,
			bindings = $bindings,
			vars = IF $hasVars THEN $vars ELSE NONE END,
			secret_refs = IF $hasSecretRefs THEN $secretRefs ELSE NONE END,
			policy = IF $hasPolicy THEN $policy ELSE NONE END,
			rev = rev + 1, updated_at = $updatedAt, updated_by = $updatedBy
			WHERE key = $key AND rev = $expectedRev RETURN AFTER);`, Vars: vars},
		{SQL: `IF array::len($row) = 0 { THROW '` + markerRevConflict + `' };`, Vars: vars},
		eventStmt(eventSpec{
			Kind: EventProfileUpdated, ProfileKey: p.Key, Actor: actor, Reason: "更新 profile",
			Payload: map[string]any{"project": p.Project, "env": p.Env, "rev": expectedRev + 1},
		}, vars),
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	var updated []profileRow
	if err := s.runTx(ctx, queries, &updated); err != nil {
		return Profile{}, mapQueryError(err)
	}
	if len(updated) == 0 {
		return Profile{}, fmt.Errorf("%w: profile %s", ErrNotFound, p.Key)
	}
	return updated[0].profile(), nil
}

func (s *Store) GetProfile(ctx context.Context, key string) (Profile, error) {
	rows, err := store.QueryMany[profileRow](ctx, s.db, `
		SELECT * FROM ops_profile WHERE key = $key LIMIT 1;`, map[string]any{"key": key})
	if err != nil {
		return Profile{}, err
	}
	if len(rows) == 0 {
		return Profile{}, fmt.Errorf("%w: profile %s", ErrNotFound, key)
	}
	return rows[0].profile(), nil
}

func (s *Store) ListProfiles(ctx context.Context) ([]Profile, error) {
	rows, err := store.QueryMany[profileRow](ctx, s.db, `
		SELECT * FROM ops_profile ORDER BY key ASC;`, nil)
	if err != nil {
		return nil, err
	}
	out := make([]Profile, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.profile())
	}
	return out, nil
}

// ---- playbooks ------------------------------------------------------------

type playbookRow struct {
	ID          *models.RecordID `json:"id"`
	Key         string           `json:"key"`
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Rev         int              `json:"rev"`
	CreatedAt   time.Time        `json:"created_at"`
	CreatedBy   string           `json:"created_by"`
	UpdatedAt   time.Time        `json:"updated_at"`
	UpdatedBy   string           `json:"updated_by"`
}

func (r playbookRow) playbook() Playbook {
	return Playbook{
		ID: recordIDString(r.ID), Key: r.Key, Name: r.Name, Description: r.Description,
		Rev: r.Rev, CreatedAt: r.CreatedAt, CreatedBy: r.CreatedBy,
		UpdatedAt: r.UpdatedAt, UpdatedBy: r.UpdatedBy,
	}
}

type playbookVersionRow struct {
	ID                *models.RecordID `json:"id"`
	PlaybookKey       string           `json:"playbook_key"`
	Version           int              `json:"version"`
	Status            string           `json:"status"`
	Definition        map[string]any   `json:"definition"`
	ContentHash       string           `json:"content_hash"`
	ValidationSummary map[string]any   `json:"validation_summary"`
	ConfirmedAt       *time.Time       `json:"confirmed_at"`
	ConfirmedBy       string           `json:"confirmed_by"`
	Rev               int              `json:"rev"`
	CreatedAt         time.Time        `json:"created_at"`
	CreatedBy         string           `json:"created_by"`
}

func (r playbookVersionRow) version() PlaybookVersion {
	return PlaybookVersion{
		ID: recordIDString(r.ID), PlaybookKey: r.PlaybookKey, Version: r.Version,
		Status: r.Status, Definition: r.Definition, ContentHash: r.ContentHash,
		ValidationSummary: r.ValidationSummary, ConfirmedAt: r.ConfirmedAt,
		ConfirmedBy: r.ConfirmedBy, Rev: r.Rev, CreatedAt: r.CreatedAt, CreatedBy: r.CreatedBy,
	}
}

func validatePlaybook(p Playbook) error {
	if strings.TrimSpace(p.Key) == "" {
		return fmt.Errorf("%w: playbook key 不能为空", ErrValidation)
	}
	return nil
}

func validatePlaybookVersion(v PlaybookVersion) error {
	if strings.TrimSpace(v.PlaybookKey) == "" {
		return fmt.Errorf("%w: playbook version 缺少 playbook_key", ErrValidation)
	}
	if v.Version <= 0 {
		return fmt.Errorf("%w: playbook version 必须大于 0", ErrValidation)
	}
	if len(v.Definition) == 0 {
		return fmt.Errorf("%w: playbook definition 不能为空", ErrValidation)
	}
	switch v.Status {
	case PlaybookDraft, PlaybookConfirmed, PlaybookRetired:
	default:
		return fmt.Errorf("%w: playbook version status 无效", ErrValidation)
	}
	return nil
}

func definitionHash(definition map[string]any) string {
	raw, err := json.Marshal(definition)
	if err != nil {
		return sha256Hex(fmt.Sprintf("%v", definition))
	}
	return sha256Hex(string(raw))
}

func (s *Store) CreatePlaybook(ctx context.Context, p Playbook, actor Actor) (Playbook, error) {
	if err := validatePlaybook(p); err != nil {
		return Playbook{}, err
	}
	if _, err := s.GetPlaybook(ctx, p.Key); err == nil {
		return Playbook{}, fmt.Errorf("%w: playbook %s", ErrExists, p.Key)
	} else if !isNotFound(err) {
		return Playbook{}, err
	}
	now := time.Now().UTC()
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	p.UpdatedAt = p.CreatedAt
	if p.UpdatedBy == "" {
		p.UpdatedBy = p.CreatedBy
	}
	p.Rev = 1
	vars := map[string]any{
		"key": p.Key, "name": p.Name, "description": p.Description,
		"createdAt": p.CreatedAt, "createdBy": p.CreatedBy,
		"updatedAt": p.UpdatedAt, "updatedBy": p.UpdatedBy, "now": now,
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (CREATE ops_playbook SET key = $key, name = $name,
			description = $description, rev = 1, created_at = $createdAt,
			created_by = $createdBy, updated_at = $updatedAt, updated_by = $updatedBy
			RETURN AFTER);`, Vars: vars},
		eventStmt(eventSpec{
			Kind: EventPlaybookCreated, PlaybookKey: p.Key, Actor: actor,
			Payload: map[string]any{"name": p.Name, "rev": 1},
		}, vars),
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	var created []playbookRow
	if err := s.runTx(ctx, queries, &created); err != nil {
		return Playbook{}, mapQueryError(err)
	}
	if len(created) == 0 {
		return Playbook{}, fmt.Errorf("创建 playbook 后未返回行")
	}
	return created[0].playbook(), nil
}

func (s *Store) UpdatePlaybook(ctx context.Context, p Playbook, expectedRev int, actor Actor) (Playbook, error) {
	if err := validatePlaybook(p); err != nil {
		return Playbook{}, err
	}
	existing, err := s.GetPlaybook(ctx, p.Key)
	if err != nil {
		return Playbook{}, err
	}
	if existing.Rev != expectedRev {
		return Playbook{}, fmt.Errorf("%w: playbook %s rev=%d, 期望 %d", ErrConflict, p.Key, existing.Rev, expectedRev)
	}
	now := time.Now().UTC()
	p.CreatedAt = existing.CreatedAt
	p.CreatedBy = existing.CreatedBy
	p.UpdatedAt = now
	if p.UpdatedBy == "" {
		p.UpdatedBy = existing.UpdatedBy
	}
	vars := map[string]any{
		"key": p.Key, "name": p.Name, "description": p.Description,
		"updatedAt": p.UpdatedAt, "updatedBy": p.UpdatedBy,
		"expectedRev": expectedRev, "now": now,
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (UPDATE ops_playbook SET name = $name, description = $description,
			rev = rev + 1, updated_at = $updatedAt, updated_by = $updatedBy
			WHERE key = $key AND rev = $expectedRev RETURN AFTER);`, Vars: vars},
		{SQL: `IF array::len($row) = 0 { THROW '` + markerRevConflict + `' };`, Vars: vars},
		eventStmt(eventSpec{
			Kind: EventPlaybookUpdated, PlaybookKey: p.Key, Actor: actor,
			Payload: map[string]any{"rev": expectedRev + 1},
		}, vars),
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	var updated []playbookRow
	if err := s.runTx(ctx, queries, &updated); err != nil {
		return Playbook{}, mapQueryError(err)
	}
	if len(updated) == 0 {
		return Playbook{}, fmt.Errorf("%w: playbook %s", ErrNotFound, p.Key)
	}
	return updated[0].playbook(), nil
}

func (s *Store) GetPlaybook(ctx context.Context, key string) (Playbook, error) {
	rows, err := store.QueryMany[playbookRow](ctx, s.db, `
		SELECT * FROM ops_playbook WHERE key = $key LIMIT 1;`, map[string]any{"key": key})
	if err != nil {
		return Playbook{}, err
	}
	if len(rows) == 0 {
		return Playbook{}, fmt.Errorf("%w: playbook %s", ErrNotFound, key)
	}
	return rows[0].playbook(), nil
}

func (s *Store) ListPlaybooks(ctx context.Context) ([]Playbook, error) {
	rows, err := store.QueryMany[playbookRow](ctx, s.db, `
		SELECT * FROM ops_playbook ORDER BY key ASC;`, nil)
	if err != nil {
		return nil, err
	}
	out := make([]Playbook, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.playbook())
	}
	return out, nil
}

func (s *Store) CreatePlaybookVersion(ctx context.Context, v PlaybookVersion, actor Actor) (PlaybookVersion, error) {
	if _, err := s.GetPlaybook(ctx, v.PlaybookKey); err != nil {
		return PlaybookVersion{}, err
	}
	if v.Status == "" {
		v.Status = PlaybookDraft
	}
	if v.Status != PlaybookDraft {
		return PlaybookVersion{}, fmt.Errorf("%w: 新版本只能以 draft 创建", ErrValidation)
	}
	if err := validatePlaybookVersion(v); err != nil {
		return PlaybookVersion{}, err
	}
	if _, err := s.GetPlaybookVersion(ctx, v.PlaybookKey, v.Version); err == nil {
		return PlaybookVersion{}, fmt.Errorf("%w: playbook %s@%d", ErrExists, v.PlaybookKey, v.Version)
	} else if !isNotFound(err) {
		return PlaybookVersion{}, err
	}
	if v.ContentHash == "" {
		v.ContentHash = definitionHash(v.Definition)
	}
	now := time.Now().UTC()
	if v.CreatedAt.IsZero() {
		v.CreatedAt = now
	}
	v.Rev = 1
	v.ConfirmedAt = nil
	v.ConfirmedBy = ""
	vars := playbookVersionVars(v, now)
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (CREATE ops_playbook_version SET playbook_key = $playbookKey,
			version = $version, status = $status, definition = $definition,
			content_hash = $contentHash,
			validation_summary = IF $hasValidation THEN $validation ELSE NONE END,
			rev = 1, created_at = $createdAt, created_by = $createdBy RETURN AFTER);`, Vars: vars},
		eventStmt(eventSpec{
			Kind: EventPlaybookVersionDrafted, PlaybookKey: v.PlaybookKey,
			PlaybookVersion: v.Version, Actor: actor,
			Payload: map[string]any{"content_hash": v.ContentHash, "rev": 1},
		}, vars),
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	var created []playbookVersionRow
	if err := s.runTx(ctx, queries, &created); err != nil {
		return PlaybookVersion{}, mapQueryError(err)
	}
	if len(created) == 0 {
		return PlaybookVersion{}, fmt.Errorf("创建 playbook version 后未返回行")
	}
	return created[0].version(), nil
}

func playbookVersionVars(v PlaybookVersion, now time.Time) map[string]any {
	return map[string]any{
		"playbookKey": v.PlaybookKey, "version": v.Version, "status": v.Status,
		"definition": v.Definition, "contentHash": v.ContentHash,
		"hasValidation": len(v.ValidationSummary) > 0,
		"validation":    optionalValue(len(v.ValidationSummary) > 0, v.ValidationSummary),
		"createdAt":     v.CreatedAt, "createdBy": v.CreatedBy, "now": now,
	}
}

func (s *Store) UpdatePlaybookVersion(ctx context.Context, v PlaybookVersion, expectedRev int, actor Actor) (PlaybookVersion, error) {
	existing, err := s.GetPlaybookVersion(ctx, v.PlaybookKey, v.Version)
	if err != nil {
		return PlaybookVersion{}, err
	}
	if existing.Status != PlaybookDraft {
		return PlaybookVersion{}, fmt.Errorf("%w: playbook %s@%d 已是 %s", ErrImmutable, v.PlaybookKey, v.Version, existing.Status)
	}
	if existing.Rev != expectedRev {
		return PlaybookVersion{}, fmt.Errorf("%w: playbook %s@%d rev=%d, 期望 %d", ErrConflict, v.PlaybookKey, v.Version, existing.Rev, expectedRev)
	}
	v.Status = PlaybookDraft
	if err := validatePlaybookVersion(v); err != nil {
		return PlaybookVersion{}, err
	}
	v.ContentHash = definitionHash(v.Definition)
	now := time.Now().UTC()
	v.CreatedAt = existing.CreatedAt
	v.CreatedBy = existing.CreatedBy
	vars := playbookVersionVars(v, now)
	vars["expectedRev"] = expectedRev
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (UPDATE ops_playbook_version SET definition = $definition,
			content_hash = $contentHash,
			validation_summary = IF $hasValidation THEN $validation ELSE NONE END,
			rev = rev + 1
			WHERE playbook_key = $playbookKey AND version = $version
				AND status = 'draft' AND rev = $expectedRev RETURN AFTER);`, Vars: vars},
		{SQL: `IF array::len($row) = 0 { THROW '` + markerRevConflict + `' };`, Vars: vars},
		eventStmt(eventSpec{
			Kind: EventPlaybookVersionUpdated, PlaybookKey: v.PlaybookKey,
			PlaybookVersion: v.Version, Actor: actor,
			Payload: map[string]any{"content_hash": v.ContentHash, "rev": expectedRev + 1},
		}, vars),
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	var updated []playbookVersionRow
	if err := s.runTx(ctx, queries, &updated); err != nil {
		return PlaybookVersion{}, mapQueryError(err)
	}
	if len(updated) == 0 {
		return PlaybookVersion{}, fmt.Errorf("%w: playbook %s@%d", ErrNotFound, v.PlaybookKey, v.Version)
	}
	return updated[0].version(), nil
}

func (s *Store) ConfirmPlaybookVersion(ctx context.Context, key string, version, expectedRev int, confirmedBy string, summary map[string]any, actor Actor) (PlaybookVersion, error) {
	if strings.TrimSpace(confirmedBy) == "" {
		return PlaybookVersion{}, fmt.Errorf("%w: 确认版本必须记录 confirmed_by", ErrValidation)
	}
	existing, err := s.GetPlaybookVersion(ctx, key, version)
	if err != nil {
		return PlaybookVersion{}, err
	}
	if existing.Status == PlaybookConfirmed {
		return PlaybookVersion{}, fmt.Errorf("%w: playbook %s@%d 已确认", ErrImmutable, key, version)
	}
	if existing.Status != PlaybookDraft {
		return PlaybookVersion{}, fmt.Errorf("%w: playbook %s@%d 状态为 %s，不能确认", ErrImmutable, key, version, existing.Status)
	}
	if existing.Rev != expectedRev {
		return PlaybookVersion{}, fmt.Errorf("%w: playbook %s@%d rev=%d, 期望 %d", ErrConflict, key, version, existing.Rev, expectedRev)
	}
	now := time.Now().UTC()
	if len(summary) == 0 {
		summary = existing.ValidationSummary
	}
	vars := map[string]any{
		"playbookKey": key, "version": version, "expectedRev": expectedRev,
		"confirmedBy": confirmedBy, "confirmedAt": now,
		"hasValidation": len(summary) > 0, "validation": optionalValue(len(summary) > 0, summary),
		"now": now,
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (UPDATE ops_playbook_version SET status = 'confirmed',
			confirmed_at = $confirmedAt, confirmed_by = $confirmedBy,
			validation_summary = IF $hasValidation THEN $validation ELSE NONE END,
			rev = rev + 1
			WHERE playbook_key = $playbookKey AND version = $version
				AND status = 'draft' AND rev = $expectedRev RETURN AFTER);`, Vars: vars},
		{SQL: `IF array::len($row) = 0 { THROW '` + markerRevConflict + `' };`, Vars: vars},
		eventStmt(eventSpec{
			Kind: EventPlaybookVersionConfirmed, PlaybookKey: key, PlaybookVersion: version,
			Actor: actor, Reason: "确认剧本版本",
			Payload: map[string]any{"confirmed_by": confirmedBy, "rev": expectedRev + 1},
		}, vars),
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	var updated []playbookVersionRow
	if err := s.runTx(ctx, queries, &updated); err != nil {
		return PlaybookVersion{}, mapQueryError(err)
	}
	if len(updated) == 0 {
		return PlaybookVersion{}, fmt.Errorf("%w: playbook %s@%d", ErrNotFound, key, version)
	}
	return updated[0].version(), nil
}

func (s *Store) RetirePlaybookVersion(ctx context.Context, key string, version, expectedRev int, actor Actor, reason string) (PlaybookVersion, error) {
	existing, err := s.GetPlaybookVersion(ctx, key, version)
	if err != nil {
		return PlaybookVersion{}, err
	}
	if existing.Status != PlaybookConfirmed {
		return PlaybookVersion{}, fmt.Errorf("%w: playbook %s@%d 状态为 %s，不能退役", ErrConflict, key, version, existing.Status)
	}
	if existing.Rev != expectedRev {
		return PlaybookVersion{}, fmt.Errorf("%w: playbook %s@%d rev=%d, 期望 %d", ErrConflict, key, version, existing.Rev, expectedRev)
	}
	now := time.Now().UTC()
	vars := map[string]any{
		"playbookKey": key, "version": version, "expectedRev": expectedRev, "now": now,
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (UPDATE ops_playbook_version SET status = 'retired', rev = rev + 1
			WHERE playbook_key = $playbookKey AND version = $version
				AND status = 'confirmed' AND rev = $expectedRev RETURN AFTER);`, Vars: vars},
		{SQL: `IF array::len($row) = 0 { THROW '` + markerRevConflict + `' };`, Vars: vars},
		eventStmt(eventSpec{
			Kind: EventPlaybookVersionRetired, PlaybookKey: key, PlaybookVersion: version,
			Actor: actor, Reason: reason,
			Payload: map[string]any{"rev": expectedRev + 1},
		}, vars),
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	var updated []playbookVersionRow
	if err := s.runTx(ctx, queries, &updated); err != nil {
		return PlaybookVersion{}, mapQueryError(err)
	}
	if len(updated) == 0 {
		return PlaybookVersion{}, fmt.Errorf("%w: playbook %s@%d", ErrNotFound, key, version)
	}
	return updated[0].version(), nil
}

func (s *Store) GetPlaybookVersion(ctx context.Context, key string, version int) (PlaybookVersion, error) {
	rows, err := store.QueryMany[playbookVersionRow](ctx, s.db, `
		SELECT * FROM ops_playbook_version
		WHERE playbook_key = $key AND version = $version LIMIT 1;`,
		map[string]any{"key": key, "version": version})
	if err != nil {
		return PlaybookVersion{}, err
	}
	if len(rows) == 0 {
		return PlaybookVersion{}, fmt.Errorf("%w: playbook %s@%d", ErrNotFound, key, version)
	}
	return rows[0].version(), nil
}

func (s *Store) ListPlaybookVersions(ctx context.Context, key string) ([]PlaybookVersion, error) {
	rows, err := store.QueryMany[playbookVersionRow](ctx, s.db, `
		SELECT * FROM ops_playbook_version WHERE playbook_key = $key
		ORDER BY version DESC;`, map[string]any{"key": key})
	if err != nil {
		return nil, err
	}
	out := make([]PlaybookVersion, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.version())
	}
	return out, nil
}

func (s *Store) LatestConfirmedPlaybookVersion(ctx context.Context, key string) (PlaybookVersion, error) {
	rows, err := store.QueryMany[playbookVersionRow](ctx, s.db, `
		SELECT * FROM ops_playbook_version
		WHERE playbook_key = $key AND status = 'confirmed'
		ORDER BY version DESC LIMIT 1;`, map[string]any{"key": key})
	if err != nil {
		return PlaybookVersion{}, err
	}
	if len(rows) == 0 {
		return PlaybookVersion{}, fmt.Errorf("%w: playbook %s 没有已确认版本", ErrNotFound, key)
	}
	return rows[0].version(), nil
}

// ---- runs -----------------------------------------------------------------

type runRow struct {
	ID              *models.RecordID `json:"id"`
	PlaybookKey     string           `json:"playbook_key"`
	PlaybookVersion int              `json:"playbook_version"`
	ProfileKey      string           `json:"profile_key"`
	ProfileSnapshot map[string]any   `json:"profile_snapshot"`
	Params          map[string]any   `json:"params"`
	Status          string           `json:"status"`
	IdempotencyKey  string           `json:"idempotency_key"`
	TargetKey       string           `json:"target_key"`
	CurrentStep     string           `json:"current_step"`
	FailureStep     string           `json:"failure_step"`
	CancelReason    string           `json:"cancel_reason"`
	Summary         string           `json:"summary"`
	StartedAt       time.Time        `json:"started_at"`
	UpdatedAt       time.Time        `json:"updated_at"`
	EndedAt         *time.Time       `json:"ended_at"`
	SessionID       string           `json:"session_id"`
	TurnID          string           `json:"turn_id"`
	BotKey          string           `json:"bot_key"`
	WorkItemID      string           `json:"work_item_id"`
	StageRunID      string           `json:"stage_run_id"`
	DispatchID      string           `json:"dispatch_id"`
	Rev             int              `json:"rev"`
}

func (r runRow) run() Run {
	return Run{
		ID: recordIDString(r.ID), PlaybookKey: r.PlaybookKey, PlaybookVersion: r.PlaybookVersion,
		ProfileKey: r.ProfileKey, ProfileSnapshot: r.ProfileSnapshot, Params: r.Params,
		Status: r.Status, IdempotencyKey: r.IdempotencyKey, TargetKey: r.TargetKey,
		CurrentStep: r.CurrentStep, FailureStep: r.FailureStep, CancelReason: r.CancelReason,
		Summary: r.Summary, StartedAt: r.StartedAt, UpdatedAt: r.UpdatedAt, EndedAt: r.EndedAt,
		Actor: Actor{
			SessionID: r.SessionID, TurnID: r.TurnID, BotKey: r.BotKey,
			WorkItemID: r.WorkItemID, StageRunID: r.StageRunID, DispatchID: r.DispatchID,
		},
		Rev: r.Rev,
	}
}

func validRunStatus(status string) bool {
	switch status {
	case RunRunning, RunWaitingGate, RunInterrupted, RunSucceeded, RunFailed, RunRolledBack, RunCancelled:
		return true
	}
	return false
}

func validateRun(r Run) error {
	if strings.TrimSpace(r.PlaybookKey) == "" || r.PlaybookVersion <= 0 {
		return fmt.Errorf("%w: run 必须固定 playbook_key 与 playbook_version", ErrValidation)
	}
	if strings.TrimSpace(r.ProfileKey) == "" {
		return fmt.Errorf("%w: run 必须固定 profile_key", ErrValidation)
	}
	if !validRunStatus(r.Status) {
		return fmt.Errorf("%w: run status 无效", ErrValidation)
	}
	return nil
}

func (s *Store) CreateRun(ctx context.Context, r Run, actor Actor) (Run, error) {
	if r.Status == "" {
		r.Status = RunRunning
	}
	if actor == (Actor{}) {
		actor = r.Actor
	} else {
		r.Actor = actor
	}
	if err := validateRun(r); err != nil {
		return Run{}, err
	}
	pv, err := s.GetPlaybookVersion(ctx, r.PlaybookKey, r.PlaybookVersion)
	if err != nil {
		if isNotFound(err) {
			return Run{}, fmt.Errorf("%w: 剧本版本 %s@%d 不存在", ErrValidation, r.PlaybookKey, r.PlaybookVersion)
		}
		return Run{}, err
	}
	if pv.Status != PlaybookConfirmed {
		return Run{}, fmt.Errorf("%w: 剧本 %s@%d 状态为 %s，只有已确认版本可以启动",
			ErrValidation, r.PlaybookKey, r.PlaybookVersion, pv.Status)
	}
	if r.IdempotencyKey != "" {
		existing, err := s.findRunByIdempotency(ctx, r)
		if err == nil {
			return existing, nil
		}
		if !isNotFound(err) {
			return Run{}, err
		}
	}
	now := time.Now().UTC()
	if r.StartedAt.IsZero() {
		r.StartedAt = now
	}
	r.UpdatedAt = now
	if r.EndedAt != nil && r.EndedAt.IsZero() {
		r.EndedAt = nil
	}
	r.Rev = 1
	vars := map[string]any{
		"playbookKey": r.PlaybookKey, "playbookVersion": r.PlaybookVersion,
		"profileKey":  r.ProfileKey,
		"hasSnapshot": len(r.ProfileSnapshot) > 0,
		"snapshot":    optionalValue(len(r.ProfileSnapshot) > 0, r.ProfileSnapshot),
		"hasParams":   len(r.Params) > 0, "params": optionalValue(len(r.Params) > 0, r.Params),
		"status": r.Status, "idempotencyKey": r.IdempotencyKey, "targetKey": r.TargetKey,
		"currentStep": r.CurrentStep, "failureStep": r.FailureStep,
		"cancelReason": r.CancelReason, "summary": r.Summary,
		"startedAt": r.StartedAt, "updatedAt": r.UpdatedAt,
		"hasEndedAt": r.EndedAt != nil, "endedAt": timeOrZero(r.EndedAt),
		"hasIdemKey": r.IdempotencyKey != "", "now": now,
	}
	actorParams(vars, r.Actor)
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `IF $hasIdemKey AND array::len(SELECT VALUE id FROM ops_run
			WHERE idempotency_key = $idempotencyKey AND profile_key = $profileKey
				AND playbook_key = $playbookKey AND session_id = $actorSessionID
				AND turn_id = $actorTurnID AND bot_key = $actorBotKey
				AND work_item_id = $actorWorkItemID AND stage_run_id = $actorStageRunID
				AND dispatch_id = $actorDispatchID LIMIT 1) > 0 {
				THROW '` + markerExists + `'
			};`, Vars: vars},
		{SQL: `LET $row = (CREATE ops_run SET playbook_key = $playbookKey,
			playbook_version = $playbookVersion, profile_key = $profileKey,
			profile_snapshot = IF $hasSnapshot THEN $snapshot ELSE NONE END,
			params = IF $hasParams THEN $params ELSE NONE END,
			status = $status, idempotency_key = $idempotencyKey, target_key = $targetKey,
			current_step = $currentStep, failure_step = $failureStep,
			cancel_reason = $cancelReason, summary = $summary,
			started_at = $startedAt, updated_at = $updatedAt,
			ended_at = IF $hasEndedAt THEN $endedAt ELSE NONE END,
			session_id = $actorSessionID, turn_id = $actorTurnID, bot_key = $actorBotKey,
			work_item_id = $actorWorkItemID, stage_run_id = $actorStageRunID,
			dispatch_id = $actorDispatchID, rev = 1 RETURN AFTER);`, Vars: vars},
		eventStmt(eventSpec{
			Kind: EventRunStarted, RunFromRow: true, PlaybookKey: r.PlaybookKey,
			PlaybookVersion: r.PlaybookVersion, ProfileKey: r.ProfileKey, Actor: actor,
			Payload: map[string]any{"status": r.Status, "rev": 1},
		}, vars),
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	var created []runRow
	if err := s.runTx(ctx, queries, &created); err != nil {
		return Run{}, mapQueryError(err)
	}
	if len(created) == 0 {
		return Run{}, fmt.Errorf("创建 run 后未返回行")
	}
	return created[0].run(), nil
}

func timeOrZero(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

func (s *Store) findRunByIdempotency(ctx context.Context, r Run) (Run, error) {
	rows, err := store.QueryMany[runRow](ctx, s.db, `
		SELECT * FROM ops_run
		WHERE idempotency_key = $key AND profile_key = $profileKey
			AND playbook_key = $playbookKey AND session_id = $sessionID
			AND turn_id = $turnID AND bot_key = $botKey
			AND work_item_id = $workItemID AND stage_run_id = $stageRunID
			AND dispatch_id = $dispatchID
		ORDER BY started_at DESC LIMIT 1;`,
		map[string]any{
			"key": r.IdempotencyKey, "profileKey": r.ProfileKey, "playbookKey": r.PlaybookKey,
			"sessionID": r.Actor.SessionID, "turnID": r.Actor.TurnID, "botKey": r.Actor.BotKey,
			"workItemID": r.Actor.WorkItemID, "stageRunID": r.Actor.StageRunID,
			"dispatchID": r.Actor.DispatchID,
		})
	if err != nil {
		return Run{}, err
	}
	if len(rows) == 0 {
		return Run{}, fmt.Errorf("%w: idempotency_key %s", ErrNotFound, r.IdempotencyKey)
	}
	return rows[0].run(), nil
}

func (s *Store) FindRunByIdempotencyKey(ctx context.Context, key string) (Run, error) {
	rows, err := store.QueryMany[runRow](ctx, s.db, `
		SELECT * FROM ops_run WHERE idempotency_key = $key
		ORDER BY started_at DESC LIMIT 1;`, map[string]any{"key": key})
	if err != nil {
		return Run{}, err
	}
	if len(rows) == 0 {
		return Run{}, fmt.Errorf("%w: idempotency_key %s", ErrNotFound, key)
	}
	return rows[0].run(), nil
}

func (s *Store) GetRun(ctx context.Context, runID string) (Run, error) {
	ref := recordRef("ops_run", runID)
	rows, err := store.QueryMany[runRow](ctx, s.db, `
		SELECT * FROM ops_run WHERE id = type::record($id) LIMIT 1;`,
		map[string]any{"id": ref})
	if err != nil {
		return Run{}, err
	}
	if len(rows) == 0 {
		return Run{}, fmt.Errorf("%w: run %s", ErrNotFound, runID)
	}
	return rows[0].run(), nil
}

func (s *Store) UpdateRun(ctx context.Context, r Run, expectedRev int, actor Actor) (Run, error) {
	existing, err := s.GetRun(ctx, r.ID)
	if err != nil {
		return Run{}, err
	}
	if r.Status == "" {
		r.Status = existing.Status
	}
	if !validRunStatus(r.Status) {
		return Run{}, fmt.Errorf("%w: run status 无效", ErrValidation)
	}
	if existing.Rev != expectedRev {
		return Run{}, fmt.Errorf("%w: run %s rev=%d, 期望 %d", ErrConflict, existing.ID, existing.Rev, expectedRev)
	}
	now := time.Now().UTC()
	if r.EndedAt != nil && r.EndedAt.IsZero() {
		r.EndedAt = nil
	}
	vars := map[string]any{
		"runID": existing.ID, "expectedRev": expectedRev, "now": now,
		"status": r.Status, "currentStep": r.CurrentStep, "failureStep": r.FailureStep,
		"cancelReason": r.CancelReason, "summary": r.Summary, "endedAt": timeOrZero(r.EndedAt),
		"hasEndedAt": r.EndedAt != nil,
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (UPDATE ops_run SET status = $status, current_step = $currentStep,
			failure_step = $failureStep, cancel_reason = $cancelReason, summary = $summary,
			ended_at = IF $hasEndedAt THEN $endedAt ELSE NONE END,
			updated_at = $now, rev = rev + 1
			WHERE id = type::record($runID) AND rev = $expectedRev RETURN AFTER);`, Vars: vars},
		{SQL: `IF array::len($row) = 0 { THROW '` + markerRevConflict + `' };`, Vars: vars},
		eventStmt(eventSpec{
			Kind: EventRunUpdated, RunID: existing.ID,
			PlaybookKey: existing.PlaybookKey, PlaybookVersion: existing.PlaybookVersion,
			ProfileKey: existing.ProfileKey, Actor: actor, Reason: r.CancelReason,
			Payload: map[string]any{
				"status": r.Status, "current_step": r.CurrentStep,
				"failure_step": r.FailureStep, "rev": expectedRev + 1,
			},
		}, vars),
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	var updated []runRow
	if err := s.runTx(ctx, queries, &updated); err != nil {
		return Run{}, mapQueryError(err)
	}
	if len(updated) == 0 {
		return Run{}, fmt.Errorf("%w: run %s", ErrNotFound, existing.ID)
	}
	return updated[0].run(), nil
}

func (s *Store) ListRuns(ctx context.Context, filter RunFilter) ([]Run, error) {
	where := []string{}
	vars := map[string]any{
		"limit":  normalizeLimit(filter.Limit, 50),
		"offset": parseCursor(filter.Cursor),
	}
	if filter.ProfileKey != "" {
		where = append(where, "profile_key = $profileKey")
		vars["profileKey"] = filter.ProfileKey
	}
	if filter.Status != "" {
		where = append(where, "status = $status")
		vars["status"] = filter.Status
	}
	query := `SELECT * FROM ops_run`
	if len(where) > 0 {
		query += ` WHERE ` + strings.Join(where, " AND ")
	}
	query += ` ORDER BY started_at DESC LIMIT $limit START $offset;`
	rows, err := store.QueryMany[runRow](ctx, s.db, query, vars)
	if err != nil {
		return nil, err
	}
	out := make([]Run, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.run())
	}
	return out, nil
}

func (s *Store) ListRunsByStatus(ctx context.Context, status string) ([]Run, error) {
	if !validRunStatus(status) {
		return nil, fmt.Errorf("%w: run status 无效", ErrValidation)
	}
	rows, err := store.QueryMany[runRow](ctx, s.db, `
		SELECT * FROM ops_run WHERE status = $status ORDER BY started_at ASC;`,
		map[string]any{"status": status})
	if err != nil {
		return nil, err
	}
	out := make([]Run, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.run())
	}
	return out, nil
}

func normalizeLimit(limit, def int) int {
	if limit <= 0 {
		return def
	}
	if limit > 500 {
		return 500
	}
	return limit
}

// ---- step runs ------------------------------------------------------------

type stepRunRow struct {
	ID                *models.RecordID `json:"id"`
	Run               *models.RecordID `json:"run"`
	StepID            string           `json:"step_id"`
	Capability        string           `json:"capability"`
	CapabilityVersion int              `json:"capability_version"`
	Adapter           string           `json:"adapter"`
	AdapterVersion    int              `json:"adapter_version"`
	Attempt           int              `json:"attempt"`
	Status            string           `json:"status"`
	InputDigest       string           `json:"input_digest"`
	OutputSummary     string           `json:"output_summary"`
	ErrorKind         string           `json:"error_kind"`
	Retryable         bool             `json:"retryable"`
	Checkpoint        map[string]any   `json:"checkpoint"`
	EvidenceRefs      []string         `json:"evidence_refs"`
	StartedAt         time.Time        `json:"started_at"`
	EndedAt           *time.Time       `json:"ended_at"`
}

func (r stepRunRow) stepRun() StepRun {
	refs := r.EvidenceRefs
	if refs == nil {
		refs = []string{}
	}
	return StepRun{
		ID: recordIDString(r.ID), RunID: recordIDString(r.Run), StepID: r.StepID,
		Capability: r.Capability, CapabilityVersion: r.CapabilityVersion,
		Adapter: r.Adapter, AdapterVersion: r.AdapterVersion, Attempt: r.Attempt,
		Status: r.Status, InputDigest: r.InputDigest, OutputSummary: r.OutputSummary,
		ErrorKind: r.ErrorKind, Retryable: r.Retryable, Checkpoint: r.Checkpoint,
		EvidenceRefs: refs, StartedAt: r.StartedAt, EndedAt: r.EndedAt,
	}
}

func validStepStatus(status string) bool {
	switch status {
	case StepPending, StepRunning, StepSucceeded, StepFailed, StepSkipped,
		StepRolledBack, StepRollbackFailed, StepCancelled:
		return true
	}
	return false
}

func validateStepRun(sr StepRun) error {
	if strings.TrimSpace(sr.RunID) == "" || strings.TrimSpace(sr.StepID) == "" {
		return fmt.Errorf("%w: step run 必须包含 run_id 与 step_id", ErrValidation)
	}
	if sr.Attempt <= 0 {
		return fmt.Errorf("%w: step run attempt 必须大于 0", ErrValidation)
	}
	if !validStepStatus(sr.Status) {
		return fmt.Errorf("%w: step run status 无效", ErrValidation)
	}
	return nil
}

func (s *Store) CreateStepRun(ctx context.Context, sr StepRun, actor Actor) (StepRun, error) {
	if sr.Attempt == 0 {
		sr.Attempt = 1
	}
	if sr.Status == "" {
		sr.Status = StepPending
	}
	if err := validateStepRun(sr); err != nil {
		return StepRun{}, err
	}
	run, err := s.GetRun(ctx, sr.RunID)
	if err != nil {
		return StepRun{}, err
	}
	now := time.Now().UTC()
	if sr.StartedAt.IsZero() {
		sr.StartedAt = now
	}
	if sr.EndedAt != nil && sr.EndedAt.IsZero() {
		sr.EndedAt = nil
	}
	refs := sr.EvidenceRefs
	if refs == nil {
		refs = []string{}
	}
	vars := map[string]any{
		"runID": run.ID, "stepID": sr.StepID, "capability": sr.Capability,
		"capabilityVersion": sr.CapabilityVersion, "adapter": sr.Adapter,
		"adapterVersion": sr.AdapterVersion, "attempt": sr.Attempt, "status": sr.Status,
		"inputDigest": sr.InputDigest, "outputSummary": sr.OutputSummary,
		"errorKind": sr.ErrorKind, "retryable": sr.Retryable,
		"hasCheckpoint": len(sr.Checkpoint) > 0,
		"checkpoint":    optionalValue(len(sr.Checkpoint) > 0, sr.Checkpoint),
		"evidenceRefs":  refs, "startedAt": sr.StartedAt,
		"hasEndedAt": sr.EndedAt != nil, "endedAt": timeOrZero(sr.EndedAt), "now": now,
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (CREATE ops_step_run SET run = type::record($runID),
			step_id = $stepID, capability = $capability,
			capability_version = $capabilityVersion, adapter = $adapter,
			adapter_version = $adapterVersion, attempt = $attempt, status = $status,
			input_digest = $inputDigest, output_summary = $outputSummary,
			error_kind = $errorKind, retryable = $retryable,
			checkpoint = IF $hasCheckpoint THEN $checkpoint ELSE NONE END,
			evidence_refs = $evidenceRefs, started_at = $startedAt,
			ended_at = IF $hasEndedAt THEN $endedAt ELSE NONE END RETURN AFTER);`, Vars: vars},
		eventStmt(eventSpec{
			Kind: EventStepCreated, RunID: run.ID, StepID: sr.StepID, Actor: actor,
			Payload: map[string]any{"attempt": sr.Attempt, "status": sr.Status},
		}, vars),
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	var created []stepRunRow
	if err := s.runTx(ctx, queries, &created); err != nil {
		return StepRun{}, mapQueryError(err)
	}
	if len(created) == 0 {
		return StepRun{}, fmt.Errorf("创建 step run 后未返回行")
	}
	return created[0].stepRun(), nil
}

func (s *Store) UpdateStepRun(ctx context.Context, sr StepRun, actor Actor) (StepRun, error) {
	if sr.Attempt == 0 {
		sr.Attempt = 1
	}
	if err := validateStepRun(sr); err != nil {
		return StepRun{}, err
	}
	existing, err := s.GetStepRun(ctx, sr.RunID, sr.StepID, sr.Attempt)
	if err != nil {
		return StepRun{}, err
	}
	if sr.EndedAt != nil && sr.EndedAt.IsZero() {
		sr.EndedAt = nil
	}
	if sr.EvidenceRefs == nil {
		sr.EvidenceRefs = []string{}
	}
	vars := map[string]any{
		"runID": existing.RunID, "stepID": sr.StepID, "attempt": sr.Attempt,
		"status": sr.Status, "inputDigest": sr.InputDigest, "outputSummary": sr.OutputSummary,
		"errorKind": sr.ErrorKind, "retryable": sr.Retryable,
		"hasCheckpoint": len(sr.Checkpoint) > 0,
		"checkpoint":    optionalValue(len(sr.Checkpoint) > 0, sr.Checkpoint),
		"evidenceRefs":  sr.EvidenceRefs,
		"hasEndedAt":    sr.EndedAt != nil, "endedAt": timeOrZero(sr.EndedAt),
		"now": time.Now().UTC(),
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (UPDATE ops_step_run SET status = $status,
			input_digest = $inputDigest, output_summary = $outputSummary,
			error_kind = $errorKind, retryable = $retryable,
			checkpoint = IF $hasCheckpoint THEN $checkpoint ELSE NONE END,
			evidence_refs = $evidenceRefs,
			ended_at = IF $hasEndedAt THEN $endedAt ELSE NONE END
			WHERE run = type::record($runID) AND step_id = $stepID
				AND attempt = $attempt RETURN AFTER);`, Vars: vars},
		{SQL: `IF array::len($row) = 0 { THROW '` + markerNotFound + `' };`, Vars: vars},
		eventStmt(eventSpec{
			Kind: EventStepUpdated, RunID: existing.RunID, StepID: sr.StepID, Actor: actor,
			Payload: map[string]any{
				"attempt": sr.Attempt, "status": sr.Status,
				"error_kind": sr.ErrorKind, "retryable": sr.Retryable,
			},
		}, vars),
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	var updated []stepRunRow
	if err := s.runTx(ctx, queries, &updated); err != nil {
		return StepRun{}, mapQueryError(err)
	}
	if len(updated) == 0 {
		return StepRun{}, fmt.Errorf("%w: step run %s/%s#%d", ErrNotFound, existing.RunID, sr.StepID, sr.Attempt)
	}
	return updated[0].stepRun(), nil
}

func (s *Store) GetStepRun(ctx context.Context, runID, stepID string, attempt int) (StepRun, error) {
	ref := recordRef("ops_run", runID)
	rows, err := store.QueryMany[stepRunRow](ctx, s.db, `
		SELECT * FROM ops_step_run
		WHERE run = type::record($runID) AND step_id = $stepID AND attempt = $attempt LIMIT 1;`,
		map[string]any{"runID": ref, "stepID": stepID, "attempt": attempt})
	if err != nil {
		return StepRun{}, err
	}
	if len(rows) == 0 {
		return StepRun{}, fmt.Errorf("%w: step run %s/%s#%d", ErrNotFound, runID, stepID, attempt)
	}
	return rows[0].stepRun(), nil
}

func (s *Store) ListStepRuns(ctx context.Context, runID string) ([]StepRun, error) {
	ref := recordRef("ops_run", runID)
	rows, err := store.QueryMany[stepRunRow](ctx, s.db, `
		SELECT * FROM ops_step_run WHERE run = type::record($runID)
		ORDER BY started_at ASC, attempt ASC;`, map[string]any{"runID": ref})
	if err != nil {
		return nil, err
	}
	out := make([]StepRun, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.stepRun())
	}
	return out, nil
}

// ---- gates ----------------------------------------------------------------

type gateRow struct {
	ID          *models.RecordID `json:"id"`
	Run         *models.RecordID `json:"run"`
	StepID      string           `json:"step_id"`
	Status      string           `json:"status"`
	Prompt      string           `json:"prompt"`
	RiskSummary string           `json:"risk_summary"`
	RequestedAt time.Time        `json:"requested_at"`
	DecidedAt   *time.Time       `json:"decided_at"`
	DecidedBy   string           `json:"decided_by"`
	Comment     string           `json:"comment"`
	SessionID   string           `json:"session_id"`
	TurnID      string           `json:"turn_id"`
	BotKey      string           `json:"bot_key"`
	WorkItemID  string           `json:"work_item_id"`
	StageRunID  string           `json:"stage_run_id"`
	DispatchID  string           `json:"dispatch_id"`
}

func (r gateRow) gate() Gate {
	return Gate{
		ID: recordIDString(r.ID), RunID: recordIDString(r.Run), StepID: r.StepID,
		Status: r.Status, Prompt: r.Prompt, RiskSummary: r.RiskSummary,
		RequestedAt: r.RequestedAt, DecidedAt: r.DecidedAt, DecidedBy: r.DecidedBy,
		Comment: r.Comment,
		Actor: Actor{
			SessionID: r.SessionID, TurnID: r.TurnID, BotKey: r.BotKey,
			WorkItemID: r.WorkItemID, StageRunID: r.StageRunID, DispatchID: r.DispatchID,
		},
	}
}

func validateGate(g Gate) error {
	if strings.TrimSpace(g.RunID) == "" || strings.TrimSpace(g.StepID) == "" {
		return fmt.Errorf("%w: gate 必须包含 run_id 与 step_id", ErrValidation)
	}
	if g.Status != "" && g.Status != GatePending {
		return fmt.Errorf("%w: 新建确认点状态只能为 pending", ErrValidation)
	}
	return nil
}

func (s *Store) RequestGate(ctx context.Context, g Gate, actor Actor) (Gate, error) {
	if g.Status == "" {
		g.Status = GatePending
	}
	if err := validateGate(g); err != nil {
		return Gate{}, err
	}
	run, err := s.GetRun(ctx, g.RunID)
	if err != nil {
		return Gate{}, err
	}
	if actor == (Actor{}) {
		actor = g.Actor
	} else {
		g.Actor = actor
	}
	now := time.Now().UTC()
	if g.RequestedAt.IsZero() {
		g.RequestedAt = now
	}
	g.DecidedAt = nil
	g.DecidedBy = ""
	g.Comment = ""
	vars := map[string]any{
		"runID": run.ID, "stepID": g.StepID, "prompt": g.Prompt,
		"riskSummary": g.RiskSummary, "requestedAt": g.RequestedAt, "now": now,
	}
	actorParams(vars, g.Actor)
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `IF array::len(SELECT VALUE id FROM ops_gate
			WHERE run = type::record($runID) AND step_id = $stepID
				AND status = 'pending' LIMIT 1) > 0 {
				THROW '` + markerGatePending + `'
			};`, Vars: vars},
		{SQL: `LET $row = (CREATE ops_gate SET run = type::record($runID),
			step_id = $stepID, status = 'pending', prompt = $prompt,
			risk_summary = $riskSummary, requested_at = $requestedAt,
			session_id = $actorSessionID, turn_id = $actorTurnID, bot_key = $actorBotKey,
			work_item_id = $actorWorkItemID, stage_run_id = $actorStageRunID,
			dispatch_id = $actorDispatchID RETURN AFTER);`, Vars: vars},
		eventStmt(eventSpec{
			Kind: EventGateRequested, RunID: run.ID, StepID: g.StepID,
			GateFromRow: true, PlaybookKey: run.PlaybookKey,
			PlaybookVersion: run.PlaybookVersion, ProfileKey: run.ProfileKey,
			Actor: actor, Payload: map[string]any{"risk_summary": g.RiskSummary},
		}, vars),
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	var created []gateRow
	if err := s.runTx(ctx, queries, &created); err != nil {
		return Gate{}, mapQueryError(err)
	}
	if len(created) == 0 {
		return Gate{}, fmt.Errorf("创建 gate 后未返回行")
	}
	return created[0].gate(), nil
}

func normalizeGateDecision(decision string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(decision)) {
	case "approve", "approved":
		return GateApproved, nil
	case "reject", "rejected":
		return GateRejected, nil
	default:
		return "", fmt.Errorf("%w: gate 决定必须是 approve 或 reject", ErrValidation)
	}
}

func (s *Store) DecideGate(ctx context.Context, gateID, decision, comment, decidedBy string, actor Actor) (Gate, error) {
	status, err := normalizeGateDecision(decision)
	if err != nil {
		return Gate{}, err
	}
	if strings.TrimSpace(decidedBy) == "" {
		return Gate{}, fmt.Errorf("%w: 决定确认点必须记录决定人", ErrValidation)
	}
	existing, err := s.GetGate(ctx, gateID)
	if err != nil {
		return Gate{}, err
	}
	if existing.Status != GatePending {
		return Gate{}, fmt.Errorf("%w: gate %s 已经是 %s", ErrGateConflict, existing.ID, existing.Status)
	}
	run, err := s.GetRun(ctx, existing.RunID)
	if err != nil {
		return Gate{}, err
	}
	now := time.Now().UTC()
	vars := map[string]any{
		"gateID": existing.ID, "status": status, "comment": comment,
		"decidedBy": decidedBy, "now": now,
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (UPDATE ops_gate SET status = $status, decided_at = $now,
			decided_by = $decidedBy, comment = $comment
			WHERE id = type::record($gateID) AND status = 'pending' RETURN AFTER);`, Vars: vars},
		{SQL: `IF array::len($row) = 0 { THROW '` + markerGateConflict + `' };`, Vars: vars},
		eventStmt(eventSpec{
			Kind: EventGateDecided, RunID: run.ID, StepID: existing.StepID,
			GateID: existing.ID, PlaybookKey: run.PlaybookKey,
			PlaybookVersion: run.PlaybookVersion, ProfileKey: run.ProfileKey,
			Actor: actor, Reason: comment,
			Payload: map[string]any{
				"status": status, "decided_by": decidedBy, "comment": comment,
			},
		}, vars),
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	var updated []gateRow
	if err := s.runTx(ctx, queries, &updated); err != nil {
		return Gate{}, mapQueryError(err)
	}
	if len(updated) == 0 {
		return Gate{}, fmt.Errorf("%w: gate %s", ErrGateConflict, existing.ID)
	}
	return updated[0].gate(), nil
}

func (s *Store) CancelGate(ctx context.Context, gateID, reason string, actor Actor) (Gate, error) {
	existing, err := s.GetGate(ctx, gateID)
	if err != nil {
		return Gate{}, err
	}
	if existing.Status != GatePending {
		return Gate{}, fmt.Errorf("%w: gate %s 已经是 %s", ErrGateConflict, existing.ID, existing.Status)
	}
	run, err := s.GetRun(ctx, existing.RunID)
	if err != nil {
		return Gate{}, err
	}
	now := time.Now().UTC()
	vars := map[string]any{
		"gateID": existing.ID, "reason": reason, "now": now,
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (UPDATE ops_gate SET status = 'cancelled', decided_at = $now,
			comment = $reason
			WHERE id = type::record($gateID) AND status = 'pending' RETURN AFTER);`, Vars: vars},
		{SQL: `IF array::len($row) = 0 { THROW '` + markerGateConflict + `' };`, Vars: vars},
		eventStmt(eventSpec{
			Kind: EventGateCancelled, RunID: run.ID, StepID: existing.StepID,
			GateID: existing.ID, PlaybookKey: run.PlaybookKey,
			PlaybookVersion: run.PlaybookVersion, ProfileKey: run.ProfileKey,
			Actor: actor, Reason: reason,
			Payload: map[string]any{"status": GateCancelled, "reason": reason},
		}, vars),
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	var updated []gateRow
	if err := s.runTx(ctx, queries, &updated); err != nil {
		return Gate{}, mapQueryError(err)
	}
	if len(updated) == 0 {
		return Gate{}, fmt.Errorf("%w: gate %s", ErrGateConflict, existing.ID)
	}
	return updated[0].gate(), nil
}

func (s *Store) GetGate(ctx context.Context, gateID string) (Gate, error) {
	ref := recordRef("ops_gate", gateID)
	rows, err := store.QueryMany[gateRow](ctx, s.db, `
		SELECT * FROM ops_gate WHERE id = type::record($id) LIMIT 1;`,
		map[string]any{"id": ref})
	if err != nil {
		return Gate{}, err
	}
	if len(rows) == 0 {
		return Gate{}, fmt.Errorf("%w: gate %s", ErrNotFound, gateID)
	}
	return rows[0].gate(), nil
}

func (s *Store) ListGatesByRun(ctx context.Context, runID string) ([]Gate, error) {
	ref := recordRef("ops_run", runID)
	rows, err := store.QueryMany[gateRow](ctx, s.db, `
		SELECT * FROM ops_gate WHERE run = type::record($runID)
		ORDER BY requested_at ASC;`, map[string]any{"runID": ref})
	if err != nil {
		return nil, err
	}
	out := make([]Gate, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.gate())
	}
	return out, nil
}

func (s *Store) ListPendingGates(ctx context.Context) ([]Gate, error) {
	rows, err := store.QueryMany[gateRow](ctx, s.db, `
		SELECT * FROM ops_gate WHERE status = 'pending'
		ORDER BY requested_at ASC;`, nil)
	if err != nil {
		return nil, err
	}
	out := make([]Gate, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.gate())
	}
	return out, nil
}

// ---- evidence -------------------------------------------------------------

type evidenceRow struct {
	ID            *models.RecordID `json:"id"`
	Run           *models.RecordID `json:"run"`
	StepID        string           `json:"step_id"`
	Kind          string           `json:"kind"`
	MediaType     string           `json:"media_type"`
	Content       string           `json:"content"`
	OriginalBytes int              `json:"original_bytes"`
	Truncated     bool             `json:"truncated"`
	ContentSHA256 string           `json:"content_sha256"`
	CreatedAt     time.Time        `json:"created_at"`
}

func (r evidenceRow) evidence() Evidence {
	return Evidence{
		ID: recordIDString(r.ID), RunID: recordIDString(r.Run), StepID: r.StepID,
		Kind: r.Kind, MediaType: r.MediaType, Content: r.Content,
		OriginalBytes: r.OriginalBytes, Truncated: r.Truncated,
		ContentSHA256: r.ContentSHA256, CreatedAt: r.CreatedAt,
	}
}

func validEvidenceKind(kind string) bool {
	switch kind {
	case EvidencePlan, EvidenceStdout, EvidenceStderr, EvidenceSnapshot, EvidenceHTTPResponse:
		return true
	}
	return false
}

func (s *Store) CreateEvidence(ctx context.Context, e Evidence, actor Actor) (Evidence, error) {
	if strings.TrimSpace(e.RunID) == "" {
		return Evidence{}, fmt.Errorf("%w: evidence 必须包含 run_id", ErrValidation)
	}
	if !validEvidenceKind(e.Kind) {
		return Evidence{}, fmt.Errorf("%w: evidence kind 无效: %s", ErrValidation, e.Kind)
	}
	run, err := s.GetRun(ctx, e.RunID)
	if err != nil {
		return Evidence{}, err
	}
	now := time.Now().UTC()
	if e.MediaType == "" {
		e.MediaType = "text/plain"
	}
	if e.OriginalBytes == 0 {
		e.OriginalBytes = len(e.Content)
	}
	if e.ContentSHA256 == "" {
		e.ContentSHA256 = sha256Hex(e.Content)
	}
	if e.CreatedAt.IsZero() {
		e.CreatedAt = now
	}
	vars := map[string]any{
		"runID": run.ID, "stepID": e.StepID, "kind": e.Kind,
		"mediaType": e.MediaType, "content": e.Content,
		"originalBytes": e.OriginalBytes, "truncated": e.Truncated,
		"contentSHA256": e.ContentSHA256, "createdAt": e.CreatedAt, "now": now,
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (CREATE ops_evidence SET run = type::record($runID),
			step_id = $stepID, kind = $kind, media_type = $mediaType,
			content = $content, original_bytes = $originalBytes,
			truncated = $truncated, content_sha256 = $contentSHA256,
			created_at = $createdAt RETURN AFTER);`, Vars: vars},
		eventStmt(eventSpec{
			Kind: EventEvidenceRecorded, RunID: run.ID, StepID: e.StepID,
			PlaybookKey: run.PlaybookKey, PlaybookVersion: run.PlaybookVersion,
			ProfileKey: run.ProfileKey, Actor: actor,
			Payload: map[string]any{
				"kind": e.Kind, "media_type": e.MediaType,
				"original_bytes": e.OriginalBytes, "truncated": e.Truncated,
				"content_sha256": e.ContentSHA256,
			},
		}, vars),
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	var created []evidenceRow
	if err := s.runTx(ctx, queries, &created); err != nil {
		return Evidence{}, mapQueryError(err)
	}
	if len(created) == 0 {
		return Evidence{}, fmt.Errorf("创建 evidence 后未返回行")
	}
	return created[0].evidence(), nil
}

func (s *Store) GetEvidence(ctx context.Context, evidenceID string) (Evidence, error) {
	ref := recordRef("ops_evidence", evidenceID)
	rows, err := store.QueryMany[evidenceRow](ctx, s.db, `
		SELECT * FROM ops_evidence WHERE id = type::record($id) LIMIT 1;`,
		map[string]any{"id": ref})
	if err != nil {
		return Evidence{}, err
	}
	if len(rows) == 0 {
		return Evidence{}, fmt.Errorf("%w: evidence %s", ErrNotFound, evidenceID)
	}
	return rows[0].evidence(), nil
}

func (s *Store) ListEvidence(ctx context.Context, runID string, filter EvidenceFilter) ([]Evidence, error) {
	ref := recordRef("ops_run", runID)
	rows, err := store.QueryMany[evidenceRow](ctx, s.db, `
		SELECT * FROM ops_evidence WHERE run = type::record($runID)
		ORDER BY created_at ASC LIMIT $limit START $offset;`,
		map[string]any{
			"runID": ref, "limit": normalizeLimit(filter.Limit, 100),
			"offset": parseCursor(filter.Cursor),
		})
	if err != nil {
		return nil, err
	}
	out := make([]Evidence, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.evidence())
	}
	return out, nil
}

// ---- events ---------------------------------------------------------------

type eventRow struct {
	ID              *models.RecordID `json:"id"`
	TS              time.Time        `json:"ts"`
	Kind            string           `json:"kind"`
	Run             *models.RecordID `json:"run"`
	StepID          string           `json:"step_id"`
	GateID          *models.RecordID `json:"gate_id"`
	PlaybookKey     string           `json:"playbook_key"`
	PlaybookVersion int              `json:"playbook_version"`
	ProfileKey      string           `json:"profile_key"`
	SessionID       string           `json:"session_id"`
	TurnID          string           `json:"turn_id"`
	BotKey          string           `json:"bot_key"`
	WorkItemID      string           `json:"work_item_id"`
	StageRunID      string           `json:"stage_run_id"`
	DispatchID      string           `json:"dispatch_id"`
	Reason          string           `json:"reason"`
	Payload         map[string]any   `json:"payload"`
}

func (r eventRow) event() Event {
	return Event{
		ID: recordIDString(r.ID), TS: r.TS, Kind: r.Kind, RunID: recordIDString(r.Run),
		StepID: r.StepID, GateID: recordIDString(r.GateID),
		PlaybookKey: r.PlaybookKey, PlaybookVersion: r.PlaybookVersion,
		ProfileKey: r.ProfileKey,
		Actor: Actor{
			SessionID: r.SessionID, TurnID: r.TurnID, BotKey: r.BotKey,
			WorkItemID: r.WorkItemID, StageRunID: r.StageRunID, DispatchID: r.DispatchID,
		},
		Reason: r.Reason, Payload: r.Payload,
	}
}

// AppendEvent records a standalone audit event that is not tied to one of the
// ledger mutations above (for example an operator note or an engine signal).
func (s *Store) AppendEvent(ctx context.Context, e Event) (Event, error) {
	if strings.TrimSpace(e.Kind) == "" {
		return Event{}, fmt.Errorf("%w: event kind 不能为空", ErrValidation)
	}
	if e.TS.IsZero() {
		e.TS = time.Now().UTC()
	}
	runRef := recordRef("ops_run", e.RunID)
	gateRef := recordRef("ops_gate", e.GateID)
	payload := e.Payload
	if payload == nil {
		payload = map[string]any{}
	}
	vars := map[string]any{
		"ts": e.TS, "kind": e.Kind, "hasRun": e.RunID != "", "eventRun": runRef,
		"stepID": e.StepID, "hasGate": e.GateID != "", "eventGate": gateRef,
		"playbookKey": e.PlaybookKey, "playbookVersion": e.PlaybookVersion,
		"profileKey": e.ProfileKey, "reason": e.Reason,
		"hasPayload": len(payload) > 0, "payload": payload,
	}
	actorParams(vars, e.Actor)
	rows, err := store.QueryMany[eventRow](ctx, s.db, `
		CREATE ops_event SET ts = $ts, kind = $kind,
			run = IF $hasRun THEN type::record($eventRun) ELSE NONE END,
			step_id = $stepID,
			gate_id = IF $hasGate THEN type::record($eventGate) ELSE NONE END,
			playbook_key = $playbookKey, playbook_version = $playbookVersion,
			profile_key = $profileKey,
			session_id = $actorSessionID, turn_id = $actorTurnID, bot_key = $actorBotKey,
			work_item_id = $actorWorkItemID, stage_run_id = $actorStageRunID,
			dispatch_id = $actorDispatchID, reason = $reason,
			payload = IF $hasPayload THEN $payload ELSE NONE END;`, vars)
	if err != nil {
		return Event{}, mapQueryError(err)
	}
	if len(rows) == 0 {
		return Event{}, fmt.Errorf("写入 ops_event 后未返回行")
	}
	return rows[0].event(), nil
}

func (s *Store) ListEvents(ctx context.Context, filter EventFilter) ([]Event, error) {
	where := []string{}
	vars := map[string]any{
		"limit":  normalizeLimit(filter.Limit, 100),
		"offset": filter.Offset,
	}
	if vars["offset"].(int) < 0 {
		vars["offset"] = 0
	}
	if filter.RunID != "" {
		where = append(where, "run = type::record($runID)")
		vars["runID"] = recordRef("ops_run", filter.RunID)
	}
	if filter.Kind != "" {
		where = append(where, "kind = $kind")
		vars["kind"] = filter.Kind
	}
	query := `SELECT * FROM ops_event`
	if len(where) > 0 {
		query += ` WHERE ` + strings.Join(where, " AND ")
	}
	query += ` ORDER BY ts DESC, id DESC LIMIT $limit START $offset;`
	rows, err := store.QueryMany[eventRow](ctx, s.db, query, vars)
	if err != nil {
		return nil, err
	}
	out := make([]Event, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.event())
	}
	return out, nil
}

// ---- locks ----------------------------------------------------------------

type lockRow struct {
	ID          *models.RecordID `json:"id"`
	TargetKey   string           `json:"target_key"`
	RunID       string           `json:"run_id"`
	AcquiredAt  time.Time        `json:"acquired_at"`
	HeartbeatAt time.Time        `json:"heartbeat_at"`
	ExpiresAt   time.Time        `json:"expires_at"`
}

func (r lockRow) lock() Lock {
	return Lock{
		ID: recordIDString(r.ID), TargetKey: r.TargetKey, RunID: r.RunID,
		AcquiredAt: r.AcquiredAt, HeartbeatAt: r.HeartbeatAt, ExpiresAt: r.ExpiresAt,
	}
}

func (s *Store) AcquireLock(ctx context.Context, targetKey, runID string, ttl time.Duration, actor Actor) (Lock, error) {
	if strings.TrimSpace(targetKey) == "" {
		return Lock{}, fmt.Errorf("%w: lock target_key 不能为空", ErrValidation)
	}
	if strings.TrimSpace(runID) == "" {
		return Lock{}, fmt.Errorf("%w: lock run_id 不能为空", ErrValidation)
	}
	if ttl <= 0 {
		return Lock{}, fmt.Errorf("%w: lock ttl 必须大于 0", ErrValidation)
	}
	run, err := s.GetRun(ctx, runID)
	if err != nil {
		return Lock{}, err
	}
	now := time.Now().UTC()
	expiresAt := now.Add(ttl)
	vars := map[string]any{
		"targetKey": targetKey, "runID": run.ID, "now": now, "expiresAt": expiresAt,
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `DELETE ops_lock WHERE target_key = $targetKey AND expires_at <= $now;`, Vars: vars},
		{SQL: `IF array::len(SELECT VALUE id FROM ops_lock
			WHERE target_key = $targetKey AND expires_at > $now LIMIT 1) > 0 {
				THROW '` + markerLockConflict + `'
			};`, Vars: vars},
		{SQL: `LET $row = (CREATE ops_lock SET target_key = $targetKey,
			run_id = $runID, acquired_at = $now, heartbeat_at = $now,
			expires_at = $expiresAt RETURN AFTER);`, Vars: vars},
		eventStmt(eventSpec{
			Kind: EventLockAcquired, RunID: run.ID, PlaybookKey: run.PlaybookKey,
			PlaybookVersion: run.PlaybookVersion, ProfileKey: run.ProfileKey,
			Actor: actor,
			Payload: map[string]any{
				"target_key": targetKey, "expires_at": expiresAt,
			},
		}, vars),
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	var created []lockRow
	if err := s.runTx(ctx, queries, &created); err != nil {
		if errors.Is(err, ErrLockConflict) || errors.Is(err, ErrExists) {
			return Lock{}, s.activeLockConflict(ctx, targetKey)
		}
		return Lock{}, mapQueryError(err)
	}
	if len(created) == 0 {
		return Lock{}, fmt.Errorf("创建 lock 后未返回行")
	}
	return created[0].lock(), nil
}

func (s *Store) activeLockConflict(ctx context.Context, targetKey string) error {
	holder, err := s.GetLock(ctx, targetKey)
	if err != nil {
		return fmt.Errorf("%w: 目标 %s 锁定冲突", ErrLockConflict, targetKey)
	}
	return &LockConflictError{
		TargetKey: targetKey, RunID: holder.RunID, ExpiresAt: holder.ExpiresAt,
	}
}

func (s *Store) GetLock(ctx context.Context, targetKey string) (Lock, error) {
	rows, err := store.QueryMany[lockRow](ctx, s.db, `
		SELECT * FROM ops_lock WHERE target_key = $targetKey LIMIT 1;`,
		map[string]any{"targetKey": targetKey})
	if err != nil {
		return Lock{}, err
	}
	if len(rows) == 0 {
		return Lock{}, fmt.Errorf("%w: lock %s", ErrNotFound, targetKey)
	}
	return rows[0].lock(), nil
}

func (s *Store) HeartbeatLock(ctx context.Context, targetKey, runID string, ttl time.Duration, actor Actor) (Lock, error) {
	if strings.TrimSpace(targetKey) == "" || strings.TrimSpace(runID) == "" {
		return Lock{}, fmt.Errorf("%w: lock target_key 与 run_id 不能为空", ErrValidation)
	}
	if ttl <= 0 {
		return Lock{}, fmt.Errorf("%w: lock ttl 必须大于 0", ErrValidation)
	}
	existing, err := s.GetLock(ctx, targetKey)
	if err != nil {
		return Lock{}, err
	}
	now := time.Now().UTC()
	if existing.RunID != recordRef("ops_run", runID) && existing.RunID != runID {
		return Lock{}, &LockConflictError{
			TargetKey: targetKey, RunID: existing.RunID, ExpiresAt: existing.ExpiresAt,
		}
	}
	if !existing.ExpiresAt.After(now) {
		return Lock{}, &LockConflictError{
			TargetKey: targetKey, RunID: existing.RunID, ExpiresAt: existing.ExpiresAt,
		}
	}
	run, err := s.GetRun(ctx, existing.RunID)
	if err != nil {
		return Lock{}, err
	}
	expiresAt := now.Add(ttl)
	vars := map[string]any{
		"targetKey": targetKey, "runID": existing.RunID, "now": now,
		"expiresAt": expiresAt,
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (UPDATE ops_lock SET heartbeat_at = $now, expires_at = $expiresAt
			WHERE target_key = $targetKey AND run_id = $runID AND expires_at > $now
			RETURN AFTER);`, Vars: vars},
		{SQL: `IF array::len($row) = 0 { THROW '` + markerLockConflict + `' };`, Vars: vars},
		eventStmt(eventSpec{
			Kind: EventLockRenewed, RunID: run.ID, PlaybookKey: run.PlaybookKey,
			PlaybookVersion: run.PlaybookVersion, ProfileKey: run.ProfileKey,
			Actor: actor,
			Payload: map[string]any{
				"target_key": targetKey, "expires_at": expiresAt,
			},
		}, vars),
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	var updated []lockRow
	if err := s.runTx(ctx, queries, &updated); err != nil {
		if errors.Is(err, ErrLockConflict) {
			return Lock{}, s.activeLockConflict(ctx, targetKey)
		}
		return Lock{}, mapQueryError(err)
	}
	if len(updated) == 0 {
		return Lock{}, fmt.Errorf("%w: lock %s", ErrNotFound, targetKey)
	}
	return updated[0].lock(), nil
}

func (s *Store) ReleaseLock(ctx context.Context, targetKey, runID string, actor Actor) error {
	if strings.TrimSpace(targetKey) == "" || strings.TrimSpace(runID) == "" {
		return fmt.Errorf("%w: lock target_key 与 run_id 不能为空", ErrValidation)
	}
	existing, err := s.GetLock(ctx, targetKey)
	if err != nil {
		return err
	}
	if existing.RunID != recordRef("ops_run", runID) && existing.RunID != runID {
		return &LockConflictError{
			TargetKey: targetKey, RunID: existing.RunID, ExpiresAt: existing.ExpiresAt,
		}
	}
	run, err := s.GetRun(ctx, existing.RunID)
	if err != nil && !isNotFound(err) {
		return err
	}
	now := time.Now().UTC()
	vars := map[string]any{
		"targetKey": targetKey, "runID": existing.RunID, "now": now,
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (DELETE ops_lock
			WHERE target_key = $targetKey AND run_id = $runID RETURN BEFORE);`, Vars: vars},
		{SQL: `IF array::len($row) = 0 { THROW '` + markerNotFound + `' };`, Vars: vars},
		eventStmt(eventSpec{
			Kind: EventLockReleased, RunID: existing.RunID, PlaybookKey: run.PlaybookKey,
			PlaybookVersion: run.PlaybookVersion, ProfileKey: run.ProfileKey,
			Actor: actor, Payload: map[string]any{"target_key": targetKey},
		}, vars),
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	if err := s.runTx(ctx, queries, nil); err != nil {
		return mapQueryError(err)
	}
	return nil
}

func (s *Store) ListLocks(ctx context.Context) ([]Lock, error) {
	rows, err := store.QueryMany[lockRow](ctx, s.db, `
		SELECT * FROM ops_lock ORDER BY expires_at ASC;`, nil)
	if err != nil {
		return nil, err
	}
	out := make([]Lock, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.lock())
	}
	return out, nil
}
