-- 0027: access broker ledger — targets, accounts, grants, tickets, sessions,
-- events, encrypted recordings, host-key trust, and jump gateways.
--
-- All definitions are additive and idempotent: startup applies this file on
-- every boot through store.ApplySchema. Sessions and events are never
-- physically deleted; status changes and events carry the audit trail.

USE NS silphium DB main;

-- access_target --------------------------------------------------------------

DEFINE TABLE IF NOT EXISTS access_target SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS key ON access_target TYPE string;
DEFINE FIELD IF NOT EXISTS kind ON access_target TYPE string ASSERT $value INSIDE ['ssh', 'db', 'k8s'];
DEFINE FIELD IF NOT EXISTS name ON access_target TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS project ON access_target TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS env ON access_target TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS address ON access_target TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS port ON access_target TYPE int DEFAULT 22;
DEFINE FIELD IF NOT EXISTS engine ON access_target TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS database ON access_target TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS kube_context ON access_target TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS gateway_key ON access_target TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS labels ON access_target TYPE object FLEXIBLE DEFAULT {};
DEFINE FIELD IF NOT EXISTS enabled ON access_target TYPE bool DEFAULT true;
DEFINE FIELD IF NOT EXISTS created_at ON access_target TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS created_by ON access_target TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS updated_at ON access_target TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS updated_by ON access_target TYPE string DEFAULT '';
DEFINE INDEX IF NOT EXISTS access_target_key ON access_target FIELDS key UNIQUE;

-- access_account -------------------------------------------------------------

DEFINE TABLE IF NOT EXISTS access_account SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS key ON access_account TYPE string;
DEFINE FIELD IF NOT EXISTS target_key ON access_account TYPE string;
DEFINE FIELD IF NOT EXISTS auth_type ON access_account TYPE string ASSERT $value INSIDE ['password', 'ssh_key', 'ssh_cert', 'db_password', 'db_token', 'kubeconfig'];
DEFINE FIELD IF NOT EXISTS username ON access_account TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS secret_ref ON access_account TYPE string;
DEFINE FIELD IF NOT EXISTS is_default ON access_account TYPE bool DEFAULT false;
DEFINE FIELD IF NOT EXISTS enabled ON access_account TYPE bool DEFAULT true;
DEFINE FIELD IF NOT EXISTS created_at ON access_account TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS created_by ON access_account TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS updated_at ON access_account TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS updated_by ON access_account TYPE string DEFAULT '';
DEFINE INDEX IF NOT EXISTS access_account_key ON access_account FIELDS key UNIQUE;
DEFINE INDEX IF NOT EXISTS access_account_target ON access_account FIELDS target_key;

-- access_grant ---------------------------------------------------------------

DEFINE TABLE IF NOT EXISTS access_grant SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS key ON access_grant TYPE string;
DEFINE FIELD IF NOT EXISTS target_key ON access_grant TYPE string;
DEFINE FIELD IF NOT EXISTS account_key ON access_grant TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS profile_key ON access_grant TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS effect ON access_grant TYPE string ASSERT $value INSIDE ['read', 'write', 'destructive'];
DEFINE FIELD IF NOT EXISTS argv_allow ON access_grant TYPE array<array<string>> DEFAULT [];
DEFINE FIELD IF NOT EXISTS argv_deny ON access_grant TYPE array<string> DEFAULT [];
DEFINE FIELD IF NOT EXISTS allow_shell ON access_grant TYPE bool DEFAULT false;
DEFINE FIELD IF NOT EXISTS allow_pty ON access_grant TYPE bool DEFAULT false;
DEFINE FIELD IF NOT EXISTS allow_sftp ON access_grant TYPE bool DEFAULT false;
DEFINE FIELD IF NOT EXISTS require_approval ON access_grant TYPE bool DEFAULT false;
DEFINE FIELD IF NOT EXISTS enabled ON access_grant TYPE bool DEFAULT true;
DEFINE FIELD IF NOT EXISTS created_at ON access_grant TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS created_by ON access_grant TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS updated_at ON access_grant TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS updated_by ON access_grant TYPE string DEFAULT '';
DEFINE INDEX IF NOT EXISTS access_grant_key ON access_grant FIELDS key UNIQUE;
DEFINE INDEX IF NOT EXISTS access_grant_target ON access_grant FIELDS target_key;

-- access_ticket --------------------------------------------------------------

DEFINE TABLE IF NOT EXISTS access_ticket SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS key ON access_ticket TYPE string;
DEFINE FIELD IF NOT EXISTS token_hash ON access_ticket TYPE string;
DEFINE FIELD IF NOT EXISTS session_key ON access_ticket TYPE string;
DEFINE FIELD IF NOT EXISTS target_key ON access_ticket TYPE string;
DEFINE FIELD IF NOT EXISTS account_key ON access_ticket TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS effect ON access_ticket TYPE string DEFAULT 'read';
DEFINE FIELD IF NOT EXISTS expires_at ON access_ticket TYPE datetime;
DEFINE FIELD IF NOT EXISTS used_at ON access_ticket TYPE option<datetime>;
DEFINE FIELD IF NOT EXISTS created_at ON access_ticket TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS access_ticket_key ON access_ticket FIELDS key UNIQUE;
DEFINE INDEX IF NOT EXISTS access_ticket_token_hash ON access_ticket FIELDS token_hash UNIQUE;
DEFINE INDEX IF NOT EXISTS access_ticket_session ON access_ticket FIELDS session_key;

-- access_session -------------------------------------------------------------

DEFINE TABLE IF NOT EXISTS access_session SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS key ON access_session TYPE string;
DEFINE FIELD IF NOT EXISTS trace_session ON access_session TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS trace_turn ON access_session TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS trace_run ON access_session TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS trace_step ON access_session TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS actor ON access_session TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS profile_key ON access_session TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS target_key ON access_session TYPE string;
DEFINE FIELD IF NOT EXISTS account_key ON access_session TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS protocol ON access_session TYPE string DEFAULT 'ssh';
DEFINE FIELD IF NOT EXISTS mode ON access_session TYPE string DEFAULT 'exec';
DEFINE FIELD IF NOT EXISTS status ON access_session TYPE string ASSERT $value INSIDE ['pending', 'waiting_approval', 'active', 'closed', 'failed', 'denied', 'cancelled', 'interrupted'];
DEFINE FIELD IF NOT EXISTS effect ON access_session TYPE string ASSERT $value INSIDE ['read', 'write', 'destructive'];
DEFINE FIELD IF NOT EXISTS command ON access_session TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS policy_snapshot ON access_session TYPE object FLEXIBLE DEFAULT {};
DEFINE FIELD IF NOT EXISTS approval_ref ON access_session TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS host_key_fingerprint ON access_session TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS host_key_address ON access_session TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS gateway_key ON access_session TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS started_at ON access_session TYPE option<datetime>;
DEFINE FIELD IF NOT EXISTS ended_at ON access_session TYPE option<datetime>;
DEFINE FIELD IF NOT EXISTS exit_code ON access_session TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS error_kind ON access_session TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS error ON access_session TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS bytes_in ON access_session TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS bytes_out ON access_session TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS truncated ON access_session TYPE bool DEFAULT false;
DEFINE FIELD IF NOT EXISTS recording_key ON access_session TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS event_seq ON access_session TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS created_at ON access_session TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS updated_at ON access_session TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS access_session_key ON access_session FIELDS key UNIQUE;
DEFINE INDEX IF NOT EXISTS access_session_trace ON access_session FIELDS trace_session;
DEFINE INDEX IF NOT EXISTS access_session_target ON access_session FIELDS target_key;
DEFINE INDEX IF NOT EXISTS access_session_status ON access_session FIELDS status;
DEFINE INDEX IF NOT EXISTS access_session_created_at ON access_session FIELDS created_at;

-- access_event ---------------------------------------------------------------

DEFINE TABLE IF NOT EXISTS access_event SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS session_key ON access_event TYPE string;
DEFINE FIELD IF NOT EXISTS seq ON access_event TYPE int;
DEFINE FIELD IF NOT EXISTS ts ON access_event TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS kind ON access_event TYPE string;
DEFINE FIELD IF NOT EXISTS actor ON access_event TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS payload ON access_event TYPE object FLEXIBLE DEFAULT {};
DEFINE INDEX IF NOT EXISTS access_event_session_seq ON access_event FIELDS session_key, seq UNIQUE;
DEFINE INDEX IF NOT EXISTS access_event_session_kind ON access_event FIELDS session_key, kind;

-- access_recording -----------------------------------------------------------

DEFINE TABLE IF NOT EXISTS access_recording SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS key ON access_recording TYPE string;
DEFINE FIELD IF NOT EXISTS session_key ON access_recording TYPE string;
DEFINE FIELD IF NOT EXISTS format ON access_recording TYPE string DEFAULT 'exec-jsonl';
DEFINE FIELD IF NOT EXISTS path ON access_recording TYPE string;
DEFINE FIELD IF NOT EXISTS sha256 ON access_recording TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS size ON access_recording TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS encrypted ON access_recording TYPE bool DEFAULT true;
DEFINE FIELD IF NOT EXISTS key_id ON access_recording TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS wrapped_key ON access_recording TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS duration_ms ON access_recording TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS truncated ON access_recording TYPE bool DEFAULT false;
DEFINE FIELD IF NOT EXISTS created_at ON access_recording TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS access_recording_key ON access_recording FIELDS key UNIQUE;
DEFINE INDEX IF NOT EXISTS access_recording_session ON access_recording FIELDS session_key UNIQUE;

-- access_host_key ------------------------------------------------------------

DEFINE TABLE IF NOT EXISTS access_host_key SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS key ON access_host_key TYPE string;
DEFINE FIELD IF NOT EXISTS session_key ON access_host_key TYPE string;
DEFINE FIELD IF NOT EXISTS target_key ON access_host_key TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS address ON access_host_key TYPE string;
DEFINE FIELD IF NOT EXISTS algorithm ON access_host_key TYPE string;
DEFINE FIELD IF NOT EXISTS fingerprint ON access_host_key TYPE string;
DEFINE FIELD IF NOT EXISTS status ON access_host_key TYPE string ASSERT $value INSIDE ['pending', 'trusted', 'rejected'];
DEFINE FIELD IF NOT EXISTS first_seen ON access_host_key TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS approved_at ON access_host_key TYPE option<datetime>;
DEFINE FIELD IF NOT EXISTS approved_by ON access_host_key TYPE string DEFAULT '';
DEFINE INDEX IF NOT EXISTS access_host_key_key ON access_host_key FIELDS key UNIQUE;
DEFINE INDEX IF NOT EXISTS access_host_key_address ON access_host_key FIELDS address;
DEFINE INDEX IF NOT EXISTS access_host_key_session ON access_host_key FIELDS session_key;

-- access_gateway -------------------------------------------------------------

DEFINE TABLE IF NOT EXISTS access_gateway SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS key ON access_gateway TYPE string;
DEFINE FIELD IF NOT EXISTS name ON access_gateway TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS address ON access_gateway TYPE string;
DEFINE FIELD IF NOT EXISTS port ON access_gateway TYPE int DEFAULT 22;
DEFINE FIELD IF NOT EXISTS username ON access_gateway TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS auth_type ON access_gateway TYPE string DEFAULT 'ssh_key';
DEFINE FIELD IF NOT EXISTS secret_ref ON access_gateway TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS enabled ON access_gateway TYPE bool DEFAULT true;
DEFINE FIELD IF NOT EXISTS created_at ON access_gateway TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS updated_at ON access_gateway TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS access_gateway_key ON access_gateway FIELDS key UNIQUE;
