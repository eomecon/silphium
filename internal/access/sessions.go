package access

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/surrealdb/surrealdb.go/v2"
	"github.com/surrealdb/surrealdb.go/v2/pkg/models"

	"github.com/eomecon/silphium/internal/store"
)

type sessionRow struct {
	ID                 *models.RecordID `json:"id,omitempty"`
	Key                string           `json:"key"`
	TraceSession       string           `json:"trace_session"`
	TraceTurn          string           `json:"trace_turn"`
	TraceRun           string           `json:"trace_run"`
	TraceStep          string           `json:"trace_step"`
	Actor              string           `json:"actor"`
	ProfileKey         string           `json:"profile_key"`
	TargetKey          string           `json:"target_key"`
	AccountKey         string           `json:"account_key"`
	Protocol           string           `json:"protocol"`
	Mode               string           `json:"mode"`
	Status             string           `json:"status"`
	Effect             string           `json:"effect"`
	Command            string           `json:"command"`
	PolicySnapshot     map[string]any   `json:"policy_snapshot"`
	ApprovalRef        string           `json:"approval_ref"`
	HostKeyFingerprint string           `json:"host_key_fingerprint"`
	HostKeyAddress     string           `json:"host_key_address"`
	GatewayKey         string           `json:"gateway_key"`
	StartedAt          *time.Time       `json:"started_at"`
	EndedAt            *time.Time       `json:"ended_at"`
	ExitCode           int              `json:"exit_code"`
	ErrorKind          string           `json:"error_kind"`
	Error              string           `json:"error"`
	BytesIn            int              `json:"bytes_in"`
	BytesOut           int              `json:"bytes_out"`
	Truncated          bool             `json:"truncated"`
	RecordingKey       string           `json:"recording_key"`
	EventSeq           int              `json:"event_seq"`
	CreatedAt          time.Time        `json:"created_at"`
	UpdatedAt          time.Time        `json:"updated_at"`
}

func (r sessionRow) session() Session {
	snapshot := make(map[string]any, len(r.PolicySnapshot))
	for k, v := range r.PolicySnapshot {
		snapshot[k] = v
	}
	return Session{
		ID: recordID(r.ID), Key: r.Key, TraceSession: r.TraceSession, TraceTurn: r.TraceTurn,
		TraceRun: r.TraceRun, TraceStep: r.TraceStep, Actor: r.Actor, ProfileKey: r.ProfileKey,
		TargetKey: r.TargetKey, AccountKey: r.AccountKey, Protocol: r.Protocol, Mode: r.Mode,
		Status: r.Status, Effect: r.Effect, Command: r.Command, PolicySnapshot: snapshot,
		ApprovalRef: r.ApprovalRef, HostKeyFingerprint: r.HostKeyFingerprint,
		HostKeyAddress: r.HostKeyAddress, GatewayKey: r.GatewayKey, StartedAt: r.StartedAt,
		EndedAt: r.EndedAt, ExitCode: r.ExitCode, ErrorKind: r.ErrorKind, Error: r.Error,
		BytesIn: r.BytesIn, BytesOut: r.BytesOut, Truncated: r.Truncated,
		RecordingKey: r.RecordingKey, EventSeq: r.EventSeq,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

type eventRow struct {
	ID         *models.RecordID `json:"id,omitempty"`
	SessionKey string           `json:"session_key"`
	Seq        int              `json:"seq"`
	TS         time.Time        `json:"ts"`
	Kind       string           `json:"kind"`
	Actor      string           `json:"actor"`
	Payload    map[string]any   `json:"payload"`
}

func (r eventRow) event() Event {
	payload := make(map[string]any, len(r.Payload))
	for k, v := range r.Payload {
		payload[k] = v
	}
	return Event{
		ID: recordID(r.ID), SessionKey: r.SessionKey, Seq: r.Seq, TS: r.TS,
		Kind: r.Kind, Actor: r.Actor, Payload: payload,
	}
}

type recordingRow struct {
	ID         *models.RecordID `json:"id,omitempty"`
	Key        string           `json:"key"`
	SessionKey string           `json:"session_key"`
	Format     string           `json:"format"`
	Path       string           `json:"path"`
	SHA256     string           `json:"sha256"`
	Size       int              `json:"size"`
	Encrypted  bool             `json:"encrypted"`
	KeyID      string           `json:"key_id"`
	WrappedKey string           `json:"wrapped_key"`
	DurationMS int              `json:"duration_ms"`
	Truncated  bool             `json:"truncated"`
	CreatedAt  time.Time        `json:"created_at"`
}

func (r recordingRow) recording() Recording {
	return Recording{
		ID: recordID(r.ID), Key: r.Key, SessionKey: r.SessionKey, Format: r.Format,
		Path: r.Path, SHA256: r.SHA256, Size: r.Size, Encrypted: r.Encrypted,
		KeyID: r.KeyID, WrappedKey: r.WrappedKey, DurationMS: r.DurationMS,
		Truncated: r.Truncated, CreatedAt: r.CreatedAt,
	}
}

type hostKeyRow struct {
	ID          *models.RecordID `json:"id,omitempty"`
	Key         string           `json:"key"`
	SessionKey  string           `json:"session_key"`
	TargetKey   string           `json:"target_key"`
	Address     string           `json:"address"`
	Algorithm   string           `json:"algorithm"`
	Fingerprint string           `json:"fingerprint"`
	Status      string           `json:"status"`
	FirstSeen   time.Time        `json:"first_seen"`
	ApprovedAt  *time.Time       `json:"approved_at"`
	ApprovedBy  string           `json:"approved_by"`
}

func (r hostKeyRow) hostKey() HostKey {
	return HostKey{
		ID: recordID(r.ID), Key: r.Key, SessionKey: r.SessionKey, TargetKey: r.TargetKey,
		Address: r.Address, Algorithm: r.Algorithm, Fingerprint: r.Fingerprint,
		Status: r.Status, FirstSeen: r.FirstSeen, ApprovedAt: r.ApprovedAt, ApprovedBy: r.ApprovedBy,
	}
}

func newSessionKey() string {
	return randomID("as_", 12)
}

func (s *Store) CreateSession(ctx context.Context, sess Session, actor string, payload map[string]any) (Session, error) {
	now := time.Now().UTC()
	if sess.Key == "" {
		sess.Key = newSessionKey()
	}
	if !recordingKeyPattern.MatchString(sess.Key) {
		return Session{}, fmt.Errorf("%w: session key 无效", ErrValidation)
	}
	if sess.TargetKey == "" {
		return Session{}, fmt.Errorf("%w: session 缺少 target_key", ErrValidation)
	}
	if !validEffect(sess.Effect) {
		sess.Effect = EffectRead
	}
	if sess.Protocol == "" {
		sess.Protocol = ProtocolSSH
	}
	if sess.Mode == "" {
		sess.Mode = ModeExec
	}
	if sess.PolicySnapshot == nil {
		sess.PolicySnapshot = map[string]any{}
	}
	if payload == nil {
		payload = map[string]any{}
	}
	actor = strings.TrimSpace(actor)
	if actor == "" {
		actor = sess.Actor
	}
	vars := map[string]any{
		"key": sess.Key, "traceSession": sess.TraceSession, "traceTurn": sess.TraceTurn,
		"traceRun": sess.TraceRun, "traceStep": sess.TraceStep, "actor": actor,
		"profileKey": sess.ProfileKey, "targetKey": sess.TargetKey, "accountKey": sess.AccountKey,
		"protocol": sess.Protocol, "mode": sess.Mode, "status": StatusPending, "effect": sess.Effect,
		"command": sess.Command, "policy": sess.PolicySnapshot, "now": now, "payload": payload,
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (CREATE access_session SET key = $key, trace_session = $traceSession,
			trace_turn = $traceTurn, trace_run = $traceRun, trace_step = $traceStep,
			actor = $actor, profile_key = $profileKey, target_key = $targetKey,
			account_key = $accountKey, protocol = $protocol, mode = $mode, status = $status,
			effect = $effect, command = $command, policy_snapshot = $policy,
			event_seq = 1, created_at = $now, updated_at = $now RETURN AFTER);`, Vars: vars},
		{SQL: `CREATE access_event SET session_key = $key, seq = 1, ts = $now,
			kind = ` + quoteLiteral(EventSessionCreated) + `, actor = $actor, payload = $payload;`, Vars: vars},
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	var rows []sessionRow
	if err := s.runTx(ctx, queries, &rows); err != nil {
		return Session{}, mapQueryError(err)
	}
	if len(rows) == 0 {
		return Session{}, fmt.Errorf("创建 session 后未返回行")
	}
	return rows[0].session(), nil
}

func (s *Store) GetSession(ctx context.Context, key string) (Session, error) {
	rows, err := store.QueryMany[sessionRow](ctx, s.db,
		`SELECT * FROM access_session WHERE key = $key LIMIT 1;`, map[string]any{"key": key})
	if err != nil {
		return Session{}, err
	}
	if len(rows) == 0 {
		return Session{}, fmt.Errorf("%w: session %s", ErrNotFound, key)
	}
	return rows[0].session(), nil
}

func (s *Store) ListSessions(ctx context.Context, filter SessionFilter) ([]Session, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	vars := map[string]any{
		"target": strings.TrimSpace(filter.TargetKey),
		"status": strings.TrimSpace(filter.Status),
		"trace":  strings.TrimSpace(filter.TraceID),
		"limit":  limit,
	}
	rows, err := store.QueryMany[sessionRow](ctx, s.db, `
		SELECT * FROM access_session
		WHERE ($target = '' OR target_key = $target)
			AND ($status = '' OR status = $status)
			AND ($trace = '' OR trace_session = $trace)
		ORDER BY created_at DESC LIMIT $limit;`, vars)
	if err != nil {
		return nil, err
	}
	out := make([]Session, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.session())
	}
	return out, nil
}

func (s *Store) DenySession(ctx context.Context, key, reason, actor string) (Session, error) {
	now := time.Now().UTC()
	if strings.TrimSpace(reason) == "" {
		reason = "policy denied"
	}
	vars := map[string]any{
		"key": key, "now": now, "reason": reason, "actor": actor,
		"payload": map[string]any{"reason": reason},
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (UPDATE access_session SET status = '` + StatusDenied + `',
			ended_at = $now, error_kind = 'denied', error = $reason,
			event_seq = event_seq + 1, updated_at = $now
			WHERE key = $key AND status = '` + StatusPending + `' RETURN AFTER);`, Vars: vars},
		{SQL: `IF array::len($row) = 0 { THROW '` + markerConflict + `' };`, Vars: vars},
		{SQL: `CREATE access_event SET session_key = $key, seq = $row[0].event_seq, ts = $now,
			kind = ` + quoteLiteral(EventSessionDenied) + `, actor = $actor, payload = $payload;`, Vars: vars},
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	return s.finishSessionTx(ctx, queries)
}

func (s *Store) MarkWaitingApproval(ctx context.Context, key, actor, reason string) (Session, error) {
	now := time.Now().UTC()
	vars := map[string]any{
		"key": key, "now": now, "actor": actor,
		"payload": map[string]any{"reason": reason, "approval_ref": key},
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (UPDATE access_session SET status = '` + StatusWaitingApproval + `',
			approval_ref = $key, event_seq = event_seq + 1, updated_at = $now
			WHERE key = $key AND status = '` + StatusPending + `' RETURN AFTER);`, Vars: vars},
		{SQL: `IF array::len($row) = 0 { THROW '` + markerConflict + `' };`, Vars: vars},
		{SQL: `CREATE access_event SET session_key = $key, seq = $row[0].event_seq, ts = $now,
			kind = ` + quoteLiteral(EventApprovalRequested) + `, actor = $actor, payload = $payload;`, Vars: vars},
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	return s.finishSessionTx(ctx, queries)
}

func (s *Store) AuthorizeDirect(ctx context.Context, key, actor, grantKey string) (Session, error) {
	now := time.Now().UTC()
	vars := map[string]any{
		"key": key, "now": now, "actor": actor,
		"payload": map[string]any{"grant_key": grantKey, "decision": "allowed"},
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (UPDATE access_session SET status = '` + StatusActive + `',
			event_seq = event_seq + 1, updated_at = $now
			WHERE key = $key AND status = '` + StatusPending + `' RETURN AFTER);`, Vars: vars},
		{SQL: `IF array::len($row) = 0 { THROW '` + markerConflict + `' };`, Vars: vars},
		{SQL: `CREATE access_event SET session_key = $key, seq = $row[0].event_seq, ts = $now,
			kind = ` + quoteLiteral(EventSessionAuthorized) + `, actor = $actor, payload = $payload;`, Vars: vars},
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	return s.finishSessionTx(ctx, queries)
}

func (s *Store) ApproveSession(ctx context.Context, key, actor, comment string) (Session, error) {
	now := time.Now().UTC()
	vars := map[string]any{
		"key": key, "now": now, "actor": actor,
		"payload": map[string]any{"decision": "approved", "comment": comment},
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (UPDATE access_session SET status = '` + StatusActive + `',
			event_seq = event_seq + 1, updated_at = $now
			WHERE key = $key AND status = '` + StatusWaitingApproval + `' RETURN AFTER);`, Vars: vars},
		{SQL: `IF array::len($row) = 0 { THROW '` + markerConflict + `' };`, Vars: vars},
		{SQL: `CREATE access_event SET session_key = $key, seq = $row[0].event_seq, ts = $now,
			kind = ` + quoteLiteral(EventApprovalDecided) + `, actor = $actor, payload = $payload;`, Vars: vars},
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	return s.finishSessionTx(ctx, queries)
}

func (s *Store) RejectSession(ctx context.Context, key, actor, reason string) (Session, error) {
	now := time.Now().UTC()
	if strings.TrimSpace(reason) == "" {
		reason = "rejected"
	}
	vars := map[string]any{
		"key": key, "now": now, "actor": actor, "reason": reason,
		"payload": map[string]any{"decision": "rejected", "comment": reason},
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (UPDATE access_session SET status = '` + StatusDenied + `',
			ended_at = $now, error_kind = 'approval_rejected', error = $reason,
			event_seq = event_seq + 1, updated_at = $now
			WHERE key = $key AND status = '` + StatusWaitingApproval + `' RETURN AFTER);`, Vars: vars},
		{SQL: `IF array::len($row) = 0 { THROW '` + markerConflict + `' };`, Vars: vars},
		{SQL: `CREATE access_event SET session_key = $key, seq = $row[0].event_seq, ts = $now,
			kind = ` + quoteLiteral(EventApprovalDecided) + `, actor = $actor, payload = $payload;`, Vars: vars},
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	return s.finishSessionTx(ctx, queries)
}

func (s *Store) UpdateSessionRedaction(ctx context.Context, key, actor, command string, payload map[string]any) error {
	now := time.Now().UTC()
	if payload == nil {
		payload = map[string]any{}
	}
	vars := map[string]any{
		"key": key, "now": now, "actor": actor, "command": command, "payload": payload,
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `UPDATE access_session SET command = $command, updated_at = $now WHERE key = $key;`, Vars: vars},
		{SQL: `UPDATE access_event SET payload = $payload WHERE session_key = $key AND seq = 1;`, Vars: vars},
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
	}
	if err := s.runTx(ctx, queries, nil); err != nil {
		return err
	}
	return nil
}

func (s *Store) MarkConnected(ctx context.Context, key, address, fingerprint, gateway, actor string) (Session, error) {
	now := time.Now().UTC()
	vars := map[string]any{
		"key": key, "now": now, "actor": actor, "address": address,
		"fingerprint": fingerprint, "gateway": gateway,
		"payload": map[string]any{"address": address, "fingerprint": fingerprint, "gateway_key": gateway},
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (UPDATE access_session SET started_at = $now,
			host_key_address = $address, host_key_fingerprint = $fingerprint,
			gateway_key = $gateway, event_seq = event_seq + 1, updated_at = $now
			WHERE key = $key AND status = '` + StatusActive + `' RETURN AFTER);`, Vars: vars},
		{SQL: `IF array::len($row) = 0 { THROW '` + markerConflict + `' };`, Vars: vars},
		{SQL: `CREATE access_event SET session_key = $key, seq = $row[0].event_seq, ts = $now,
			kind = ` + quoteLiteral(EventConnected) + `, actor = $actor, payload = $payload;`, Vars: vars},
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	return s.finishSessionTx(ctx, queries)
}

func (s *Store) MarkCommandStarted(ctx context.Context, key, command, actor string, argv []string) (Session, error) {
	now := time.Now().UTC()
	vars := map[string]any{
		"key": key, "now": now, "actor": actor, "command": command,
		"payload": map[string]any{"command": command, "argv": argv},
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (UPDATE access_session SET command = $command,
			event_seq = event_seq + 1, updated_at = $now
			WHERE key = $key AND status = '` + StatusActive + `' RETURN AFTER);`, Vars: vars},
		{SQL: `IF array::len($row) = 0 { THROW '` + markerConflict + `' };`, Vars: vars},
		{SQL: `CREATE access_event SET session_key = $key, seq = $row[0].event_seq, ts = $now,
			kind = ` + quoteLiteral(EventCommandStarted) + `, actor = $actor, payload = $payload;`, Vars: vars},
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	return s.finishSessionTx(ctx, queries)
}

func (s *Store) RecordFileTransferred(ctx context.Context, key string, payload map[string]any, actor string) (Session, error) {
	return s.RecordEvent(ctx, key, EventFileTransferred, payload, actor)
}

func (s *Store) RecordQueryExecuted(ctx context.Context, key string, payload map[string]any, actor string) (Session, error) {
	return s.RecordEvent(ctx, key, EventQueryExecuted, payload, actor)
}

func (s *Store) RecordK8sExecuted(ctx context.Context, key string, payload map[string]any, actor string) (Session, error) {
	return s.RecordEvent(ctx, key, EventK8sExecuted, payload, actor)
}

func (s *Store) RecordEvent(ctx context.Context, key, kind string, payload map[string]any, actor string) (Session, error) {
	now := time.Now().UTC()
	if payload == nil {
		payload = map[string]any{}
	}
	vars := map[string]any{
		"key": key, "now": now, "actor": actor, "payload": payload,
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (UPDATE access_session SET event_seq = event_seq + 1,
			updated_at = $now
			WHERE key = $key AND status = '` + StatusActive + `' RETURN AFTER);`, Vars: vars},
		{SQL: `IF array::len($row) = 0 { THROW '` + markerConflict + `' };`, Vars: vars},
		{SQL: `CREATE access_event SET session_key = $key, seq = $row[0].event_seq, ts = $now,
			kind = ` + quoteLiteral(kind) + `, actor = $actor, payload = $payload;`, Vars: vars},
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	return s.finishSessionTx(ctx, queries)
}

type CompleteUpdate struct {
	ExitCode  int
	BytesIn   int
	BytesOut  int
	Truncated bool
}

func (s *Store) CompleteSession(ctx context.Context, key string, update CompleteUpdate, rec Recording, actor string) (Session, error) {
	now := time.Now().UTC()
	if rec.Key == "" {
		rec.Key = "rec_" + key
	}
	if rec.SessionKey == "" {
		rec.SessionKey = key
	}
	if rec.Format == "" {
		rec.Format = FormatExecJSONL
	}
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = now
	}
	vars := map[string]any{
		"key": key, "now": now, "actor": actor, "exitCode": update.ExitCode,
		"bytesIn": update.BytesIn, "bytesOut": update.BytesOut, "truncated": update.Truncated,
		"recordingKey": rec.Key, "recFormat": rec.Format, "recPath": rec.Path,
		"recSHA": rec.SHA256, "recSize": rec.Size, "recEncrypted": rec.Encrypted,
		"recKeyID": rec.KeyID, "recWrapped": rec.WrappedKey, "recDuration": rec.DurationMS,
		"recTruncated": rec.Truncated,
		"completedPayload": map[string]any{
			"exit_code": update.ExitCode, "bytes_in": update.BytesIn, "bytes_out": update.BytesOut,
			"truncated": update.Truncated,
		},
		"closedPayload": map[string]any{
			"exit_code": update.ExitCode, "recording_key": rec.Key,
			"recording_sha256": rec.SHA256, "recording_size": rec.Size,
		},
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (UPDATE access_session SET status = '` + StatusClosed + `',
			ended_at = $now, exit_code = $exitCode, bytes_in = $bytesIn, bytes_out = $bytesOut,
			truncated = $truncated, recording_key = $recordingKey,
			error_kind = '', error = '', event_seq = event_seq + 2, updated_at = $now
			WHERE key = $key AND status = '` + StatusActive + `' RETURN AFTER);`, Vars: vars},
		{SQL: `IF array::len($row) = 0 { THROW '` + markerConflict + `' };`, Vars: vars},
		{SQL: `CREATE access_recording SET key = $recordingKey, session_key = $key,
			format = $recFormat, path = $recPath, sha256 = $recSHA, size = $recSize,
			encrypted = $recEncrypted, key_id = $recKeyID, wrapped_key = $recWrapped,
			duration_ms = $recDuration, truncated = $recTruncated, created_at = $now;`, Vars: vars},
		{SQL: `CREATE access_event SET session_key = $key, seq = $row[0].event_seq - 1, ts = $now,
			kind = ` + quoteLiteral(EventCommandCompleted) + `, actor = $actor, payload = $completedPayload;`, Vars: vars},
		{SQL: `CREATE access_event SET session_key = $key, seq = $row[0].event_seq, ts = $now,
			kind = ` + quoteLiteral(EventSessionClosed) + `, actor = $actor, payload = $closedPayload;`, Vars: vars},
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	return s.finishSessionTx(ctx, queries)
}

type FailUpdate struct {
	ErrorKind string
	Error     string
	BytesIn   int
	BytesOut  int
	Truncated bool
}

func (s *Store) FailSession(ctx context.Context, key string, update FailUpdate, rec *Recording, actor string) (Session, error) {
	now := time.Now().UTC()
	if update.ErrorKind == "" {
		update.ErrorKind = "failed"
	}
	payload := map[string]any{"error_kind": update.ErrorKind, "error": update.Error}
	vars := map[string]any{
		"key": key, "now": now, "actor": actor, "errorKind": update.ErrorKind,
		"errorMsg": update.Error, "bytesIn": update.BytesIn, "bytesOut": update.BytesOut,
		"truncated": update.Truncated, "payload": payload,
	}
	recordingSQL := `LET $no_recording = true;`
	if rec != nil {
		if rec.Key == "" {
			rec.Key = "rec_" + key
		}
		if rec.SessionKey == "" {
			rec.SessionKey = key
		}
		if rec.Format == "" {
			rec.Format = FormatExecJSONL
		}
		if rec.CreatedAt.IsZero() {
			rec.CreatedAt = now
		}
		vars["recordingKey"] = rec.Key
		vars["recFormat"] = rec.Format
		vars["recPath"] = rec.Path
		vars["recSHA"] = rec.SHA256
		vars["recSize"] = rec.Size
		vars["recEncrypted"] = rec.Encrypted
		vars["recKeyID"] = rec.KeyID
		vars["recWrapped"] = rec.WrappedKey
		vars["recDuration"] = rec.DurationMS
		vars["recTruncated"] = rec.Truncated
		payload["recording_key"] = rec.Key
		recordingSQL = `CREATE access_recording SET key = $recordingKey, session_key = $key,
			format = $recFormat, path = $recPath, sha256 = $recSHA, size = $recSize,
			encrypted = $recEncrypted, key_id = $recKeyID, wrapped_key = $recWrapped,
			duration_ms = $recDuration, truncated = $recTruncated, created_at = $now;`
	}
	setRecording := ``
	if rec != nil {
		setRecording = `, recording_key = $recordingKey`
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (UPDATE access_session SET status = '` + StatusFailed + `',
			ended_at = $now, error_kind = $errorKind, error = $errorMsg,
			bytes_in = $bytesIn, bytes_out = $bytesOut, truncated = $truncated` + setRecording + `,
			event_seq = event_seq + 1, updated_at = $now
			WHERE key = $key AND status INSIDE ['` + StatusActive + `', '` + StatusPending + `', '` + StatusWaitingApproval + `']
			RETURN AFTER);`, Vars: vars},
		{SQL: `IF array::len($row) = 0 { THROW '` + markerConflict + `' };`, Vars: vars},
		{SQL: recordingSQL, Vars: vars},
		{SQL: `CREATE access_event SET session_key = $key, seq = $row[0].event_seq, ts = $now,
			kind = ` + quoteLiteral(EventSessionFailed) + `, actor = $actor, payload = $payload;`, Vars: vars},
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	return s.finishSessionTx(ctx, queries)
}

func (s *Store) RecordHostKeyFailure(ctx context.Context, key, targetKey string, hk HostKey, errKind, errMsg, actor string) (Session, error) {
	now := time.Now().UTC()
	if hk.Key == "" {
		hk.Key = randomID("hk_", 12)
	}
	status := HostKeyPending
	if hk.Status != "" {
		status = hk.Status
	}
	payload := map[string]any{
		"address": hk.Address, "algorithm": hk.Algorithm, "fingerprint": hk.Fingerprint,
		"host_key_status": status, "error_kind": errKind, "error": errMsg,
	}
	vars := map[string]any{
		"key": key, "now": now, "actor": actor, "errKind": errKind, "errMsg": errMsg,
		"hkKey": hk.Key, "targetKey": targetKey, "address": hk.Address,
		"algorithm": hk.Algorithm, "fingerprint": hk.Fingerprint, "hkStatus": status,
		"payload": payload,
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (UPDATE access_session SET status = '` + StatusFailed + `',
			ended_at = $now, error_kind = $errKind, error = $errMsg,
			host_key_address = $address, host_key_fingerprint = $fingerprint,
			event_seq = event_seq + 1, updated_at = $now
			WHERE key = $key AND status INSIDE ['` + StatusActive + `', '` + StatusPending + `', '` + StatusWaitingApproval + `']
			RETURN AFTER);`, Vars: vars},
		{SQL: `IF array::len($row) = 0 { THROW '` + markerConflict + `' };`, Vars: vars},
		{SQL: `CREATE access_host_key SET key = $hkKey, session_key = $key, target_key = $targetKey,
			address = $address, algorithm = $algorithm, fingerprint = $fingerprint,
			status = $hkStatus, first_seen = $now;`, Vars: vars},
		{SQL: `CREATE access_event SET session_key = $key, seq = $row[0].event_seq, ts = $now,
			kind = ` + quoteLiteral(EventHostKeyUntrusted) + `, actor = $actor, payload = $payload;`, Vars: vars},
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	return s.finishSessionTx(ctx, queries)
}

func (s *Store) CancelSession(ctx context.Context, key, actor, reason string) (Session, error) {
	now := time.Now().UTC()
	if strings.TrimSpace(reason) == "" {
		reason = "cancelled"
	}
	vars := map[string]any{
		"key": key, "now": now, "actor": actor, "reason": reason,
		"payload": map[string]any{"reason": reason},
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (UPDATE access_session SET status = '` + StatusCancelled + `',
			ended_at = $now, error_kind = 'cancelled', error = $reason,
			event_seq = event_seq + 1, updated_at = $now
			WHERE key = $key AND status INSIDE ['` + StatusPending + `', '` + StatusWaitingApproval + `', '` + StatusActive + `']
			RETURN AFTER);`, Vars: vars},
		{SQL: `IF array::len($row) = 0 { THROW '` + markerConflict + `' };`, Vars: vars},
		{SQL: `CREATE access_event SET session_key = $key, seq = $row[0].event_seq, ts = $now,
			kind = ` + quoteLiteral(EventSessionCancelled) + `, actor = $actor, payload = $payload;`, Vars: vars},
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	return s.finishSessionTx(ctx, queries)
}

func (s *Store) CompleteCancelledSession(ctx context.Context, key string, update CompleteUpdate, rec Recording, actor string) (Session, error) {
	now := time.Now().UTC()
	if rec.Key == "" {
		rec.Key = "rec_" + key
	}
	if rec.SessionKey == "" {
		rec.SessionKey = key
	}
	if rec.Format == "" {
		rec.Format = FormatExecJSONL
	}
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = now
	}
	vars := map[string]any{
		"key": key, "now": now, "actor": actor, "exitCode": update.ExitCode,
		"bytesIn": update.BytesIn, "bytesOut": update.BytesOut, "truncated": update.Truncated,
		"recordingKey": rec.Key, "recFormat": rec.Format, "recPath": rec.Path,
		"recSHA": rec.SHA256, "recSize": rec.Size, "recEncrypted": rec.Encrypted,
		"recKeyID": rec.KeyID, "recWrapped": rec.WrappedKey, "recDuration": rec.DurationMS,
		"recTruncated": rec.Truncated,
		"payload": map[string]any{
			"cancelled": true, "exit_code": update.ExitCode, "recording_key": rec.Key,
			"recording_sha256": rec.SHA256, "recording_size": rec.Size,
		},
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (UPDATE access_session SET recording_key = $recordingKey,
			bytes_in = $bytesIn, bytes_out = $bytesOut, truncated = $truncated,
			event_seq = event_seq + 1, updated_at = $now
			WHERE key = $key AND status = '` + StatusCancelled + `' AND recording_key = ''
			RETURN AFTER);`, Vars: vars},
		{SQL: `IF array::len($row) = 0 { THROW '` + markerConflict + `' };`, Vars: vars},
		{SQL: `CREATE access_recording SET key = $recordingKey, session_key = $key,
			format = $recFormat, path = $recPath, sha256 = $recSHA, size = $recSize,
			encrypted = $recEncrypted, key_id = $recKeyID, wrapped_key = $recWrapped,
			duration_ms = $recDuration, truncated = $recTruncated, created_at = $now;`, Vars: vars},
		{SQL: `CREATE access_event SET session_key = $key, seq = $row[0].event_seq, ts = $now,
			kind = ` + quoteLiteral(EventSessionClosed) + `, actor = $actor, payload = $payload;`, Vars: vars},
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	return s.finishSessionTx(ctx, queries)
}

func (s *Store) InterruptStaleSessions(ctx context.Context, actor string) (int, error) {
	rows, err := store.QueryMany[sessionRow](ctx, s.db, `
		SELECT * FROM access_session
		WHERE status INSIDE ['pending', 'waiting_approval', 'active']
		ORDER BY created_at ASC LIMIT 500;`, nil)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, row := range rows {
		now := time.Now().UTC()
		reason := "gateway restarted while session was " + row.Status
		vars := map[string]any{
			"key": row.Key, "oldStatus": row.Status, "now": now, "actor": actor,
			"reason": reason, "payload": map[string]any{"previous_status": row.Status, "reason": reason},
		}
		queries := []surrealdb.QueryStmt{
			{SQL: `BEGIN TRANSACTION;`, Vars: vars},
			{SQL: `LET $row = (UPDATE access_session SET status = '` + StatusInterrupted + `',
				ended_at = $now, error_kind = 'interrupted', error = $reason,
				event_seq = event_seq + 1, updated_at = $now
				WHERE key = $key AND status = $oldStatus RETURN AFTER);`, Vars: vars},
			{SQL: `IF array::len($row) = 0 { THROW '` + markerConflict + `' };`, Vars: vars},
			{SQL: `CREATE access_event SET session_key = $key, seq = $row[0].event_seq, ts = $now,
				kind = ` + quoteLiteral(EventSessionInterrupted) + `, actor = $actor, payload = $payload;`, Vars: vars},
			{SQL: `COMMIT TRANSACTION;`, Vars: vars},
			{SQL: `RETURN $row;`, Vars: vars},
		}
		if _, err := s.finishSessionTx(ctx, queries); err == nil {
			count++
		} else if !errors.Is(err, ErrConflict) {
			return count, err
		}
	}
	return count, nil
}

func (s *Store) finishSessionTx(ctx context.Context, queries []surrealdb.QueryStmt) (Session, error) {
	var rows []sessionRow
	if err := s.runTx(ctx, queries, &rows); err != nil {
		return Session{}, mapQueryError(err)
	}
	if len(rows) == 0 {
		return Session{}, fmt.Errorf("session 事务未返回行")
	}
	return rows[0].session(), nil
}

func (s *Store) ListEvents(ctx context.Context, sessionKey string) ([]Event, error) {
	rows, err := store.QueryMany[eventRow](ctx, s.db,
		`SELECT * FROM access_event WHERE session_key = $key ORDER BY seq ASC LIMIT 2000;`,
		map[string]any{"key": sessionKey})
	if err != nil {
		return nil, err
	}
	out := make([]Event, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.event())
	}
	return out, nil
}

func (s *Store) GetRecording(ctx context.Context, sessionKey string) (Recording, error) {
	rows, err := store.QueryMany[recordingRow](ctx, s.db,
		`SELECT * FROM access_recording WHERE session_key = $key LIMIT 1;`,
		map[string]any{"key": sessionKey})
	if err != nil {
		return Recording{}, err
	}
	if len(rows) == 0 {
		return Recording{}, fmt.Errorf("%w: recording for session %s", ErrNotFound, sessionKey)
	}
	return rows[0].recording(), nil
}

func (s *Store) TrustedHostKeys(ctx context.Context, address string) ([]HostKey, error) {
	rows, err := store.QueryMany[hostKeyRow](ctx, s.db, `
		SELECT * FROM access_host_key
		WHERE address = $address AND status = 'trusted'
		ORDER BY approved_at DESC LIMIT 50;`, map[string]any{"address": address})
	if err != nil {
		return nil, err
	}
	out := make([]HostKey, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.hostKey())
	}
	return out, nil
}

func (s *Store) TrustHostKey(ctx context.Context, sessionKey, actor string) (HostKey, error) {
	rows, err := store.QueryMany[hostKeyRow](ctx, s.db, `
		SELECT * FROM access_host_key
		WHERE session_key = $key AND status = 'pending'
		ORDER BY first_seen DESC LIMIT 1;`, map[string]any{"key": sessionKey})
	if err != nil {
		return HostKey{}, err
	}
	if len(rows) == 0 {
		return HostKey{}, fmt.Errorf("%w: 没有待信任的主机密钥", ErrNotFound)
	}
	hk := rows[0].hostKey()
	now := time.Now().UTC()
	vars := map[string]any{
		"sessionKey": sessionKey, "hkKey": hk.Key, "now": now, "actor": actor,
		"payload": map[string]any{
			"address": hk.Address, "algorithm": hk.Algorithm, "fingerprint": hk.Fingerprint,
		},
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $hk = (UPDATE access_host_key SET status = 'trusted',
			approved_at = $now, approved_by = $actor
			WHERE key = $hkKey AND status = 'pending' RETURN AFTER);`, Vars: vars},
		{SQL: `IF array::len($hk) = 0 { THROW '` + markerConflict + `' };`, Vars: vars},
		{SQL: `LET $sess = (UPDATE access_session SET event_seq = event_seq + 1, updated_at = $now
			WHERE key = $sessionKey RETURN AFTER);`, Vars: vars},
		{SQL: `IF array::len($sess) = 0 { THROW '` + markerNotFound + `' };`, Vars: vars},
		{SQL: `CREATE access_event SET session_key = $sessionKey, seq = $sess[0].event_seq, ts = $now,
			kind = ` + quoteLiteral(EventHostKeyTrusted) + `, actor = $actor, payload = $payload;`, Vars: vars},
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $hk;`, Vars: vars},
	}
	var updated []hostKeyRow
	if err := s.runTx(ctx, queries, &updated); err != nil {
		return HostKey{}, mapQueryError(err)
	}
	if len(updated) == 0 {
		return HostKey{}, fmt.Errorf("信任主机密钥后未返回行")
	}
	return updated[0].hostKey(), nil
}

func (s *Store) IssueTicket(ctx context.Context, sessionKey, targetKey, accountKey, effect string, ttl time.Duration) (string, error) {
	if ttl <= 0 {
		ttl = 2 * time.Minute
	}
	raw, err := randomBytes(32)
	if err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(token))
	tokenHash := hex.EncodeToString(sum[:])
	now := time.Now().UTC()
	key := randomID("tk_", 10)
	vars := map[string]any{
		"key": key, "tokenHash": tokenHash, "sessionKey": sessionKey, "targetKey": targetKey,
		"accountKey": accountKey, "effect": effect, "expiresAt": now.Add(ttl), "now": now,
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `CREATE access_ticket SET key = $key, token_hash = $tokenHash,
			session_key = $sessionKey, target_key = $targetKey, account_key = $accountKey,
			effect = $effect, expires_at = $expiresAt, created_at = $now;`, Vars: vars},
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
	}
	if err := s.runTx(ctx, queries, nil); err != nil {
		return "", mapQueryError(err)
	}
	return token, nil
}

func (s *Store) ConsumeTicket(ctx context.Context, token, sessionKey string) error {
	if token == "" || sessionKey == "" {
		return fmt.Errorf("%w: ticket 或 session 为空", ErrDenied)
	}
	sum := sha256.Sum256([]byte(token))
	tokenHash := hex.EncodeToString(sum[:])
	now := time.Now().UTC()
	vars := map[string]any{"tokenHash": tokenHash, "sessionKey": sessionKey, "now": now}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $row = (UPDATE access_ticket SET used_at = $now
			WHERE token_hash = $tokenHash AND session_key = $sessionKey
				AND used_at IS NONE AND expires_at > $now RETURN AFTER);`, Vars: vars},
		{SQL: `IF array::len($row) = 0 { THROW '` + markerTicketInvalid + `' };`, Vars: vars},
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
	}
	return s.runTx(ctx, queries, nil)
}

func quoteLiteral(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "\\'") + "'"
}
