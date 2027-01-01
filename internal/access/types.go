package access

import "time"

const (
	TargetKindSSH = "ssh"
	TargetKindDB  = "db"
	TargetKindK8s = "k8s"
)

const (
	ProtocolSSH        = "ssh"
	ProtocolPostgres   = "postgres"
	ProtocolMySQL      = "mysql"
	ProtocolKubernetes = "k8s"
)

const (
	EnginePostgres   = "postgres"
	EngineMySQL      = "mysql"
	EngineClickHouse = "clickhouse"
	EngineMSSQL      = "mssql"
	EngineSQLite     = "sqlite"
	EngineSurrealDB  = "surrealdb"
	EngineTrino      = "trino"
	EngineRedis      = "redis"
)

const (
	ModeExec  = "exec"
	ModeShell = "shell"
	ModeSFTP  = "sftp"
	ModeQuery = "query"
	ModeK8s   = "k8s"
)

const (
	EffectRead        = "read"
	EffectWrite       = "write"
	EffectDestructive = "destructive"
)

const (
	StatusPending         = "pending"
	StatusWaitingApproval = "waiting_approval"
	StatusActive          = "active"
	StatusClosed          = "closed"
	StatusFailed          = "failed"
	StatusDenied          = "denied"
	StatusCancelled       = "cancelled"
	StatusInterrupted     = "interrupted"
)

const (
	HostKeyPending  = "pending"
	HostKeyTrusted  = "trusted"
	HostKeyRejected = "rejected"
)

const (
	EventSessionCreated     = "session.created"
	EventSessionAuthorized  = "session.authorized"
	EventSessionDenied      = "session.denied"
	EventApprovalRequested  = "approval_requested"
	EventApprovalDecided    = "approval_decided"
	EventConnected          = "connected"
	EventHostKeyUntrusted   = "host_key.untrusted"
	EventHostKeyTrusted     = "host_key.trusted"
	EventCommandStarted     = "command.started"
	EventCommandCompleted   = "command.completed"
	EventQueryExecuted      = "query.executed"
	EventK8sExecuted        = "k8s.executed"
	EventFileTransferred    = "file.transferred"
	EventSessionClosed      = "session.closed"
	EventSessionFailed      = "session.failed"
	EventSessionCancelled   = "session.cancelled"
	EventSessionInterrupted = "session.interrupted"
)

const (
	AuthPassword   = "password"
	AuthSSHKey     = "ssh_key"
	AuthDBPassword = "db_password"
	AuthDBToken    = "db_token"
	AuthKubeconfig = "kubeconfig"
)

const (
	FormatExecJSONL = "exec-jsonl"
)

// TraceContext binds an access session to the AI conversation that requested
// it. Ad-hoc CLI calls still carry an actor, but writes may require context.
type TraceContext struct {
	Actor      string `json:"actor,omitempty"`
	SessionID  string `json:"session_id,omitempty"`
	TurnID     string `json:"turn_id,omitempty"`
	RunID      string `json:"run_id,omitempty"`
	StepID     string `json:"step_id,omitempty"`
	ProfileKey string `json:"profile_key,omitempty"`
}

type Target struct {
	ID          string            `json:"id,omitempty"`
	Key         string            `json:"key"`
	Kind        string            `json:"kind"`
	Name        string            `json:"name,omitempty"`
	Project     string            `json:"project,omitempty"`
	Env         string            `json:"env,omitempty"`
	Address     string            `json:"address,omitempty"`
	Port        int               `json:"port,omitempty"`
	Engine      string            `json:"engine,omitempty"`
	Database    string            `json:"database,omitempty"`
	KubeContext string            `json:"kube_context,omitempty"`
	GatewayKey  string            `json:"gateway_key,omitempty"`
	TLS         bool              `json:"tls,omitempty"`
	TLSMode     string            `json:"tls_mode,omitempty"`
	TLSName     string            `json:"tls_name,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
	Enabled     bool              `json:"enabled"`
	CreatedAt   time.Time         `json:"created_at"`
	CreatedBy   string            `json:"created_by,omitempty"`
	UpdatedAt   time.Time         `json:"updated_at"`
	UpdatedBy   string            `json:"updated_by,omitempty"`
}

type Account struct {
	ID        string    `json:"id,omitempty"`
	Key       string    `json:"key"`
	TargetKey string    `json:"target_key"`
	AuthType  string    `json:"auth_type"`
	Username  string    `json:"username,omitempty"`
	SecretRef string    `json:"secret_ref"`
	Default   bool      `json:"default"`
	Enabled   bool      `json:"enabled"`
	CreatedAt time.Time `json:"created_at"`
	CreatedBy string    `json:"created_by,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
	UpdatedBy string    `json:"updated_by,omitempty"`
}

type Grant struct {
	ID              string     `json:"id,omitempty"`
	Key             string     `json:"key"`
	TargetKey       string     `json:"target_key"`
	AccountKey      string     `json:"account_key,omitempty"`
	ProfileKey      string     `json:"profile_key,omitempty"`
	Effect          string     `json:"effect"`
	ArgvAllow       [][]string `json:"argv_allow,omitempty"`
	ArgvDeny        []string   `json:"argv_deny,omitempty"`
	QueryAllow      []string   `json:"query_allow,omitempty"`
	QueryDeny       []string   `json:"query_deny,omitempty"`
	KubeNamespaces  []string   `json:"kube_namespaces,omitempty"`
	KubeResources   []string   `json:"kube_resources,omitempty"`
	KubeVerbs       []string   `json:"kube_verbs,omitempty"`
	KubeDeny        []string   `json:"kube_deny,omitempty"`
	AllowShell      bool       `json:"allow_shell"`
	AllowPTY        bool       `json:"allow_pty"`
	AllowSFTP       bool       `json:"allow_sftp"`
	RequireApproval bool       `json:"require_approval"`
	Enabled         bool       `json:"enabled"`
	CreatedAt       time.Time  `json:"created_at"`
	CreatedBy       string     `json:"created_by,omitempty"`
	UpdatedAt       time.Time  `json:"updated_at"`
	UpdatedBy       string     `json:"updated_by,omitempty"`
}

type Ticket struct {
	ID         string     `json:"id,omitempty"`
	Key        string     `json:"key"`
	SessionKey string     `json:"session_key"`
	TargetKey  string     `json:"target_key"`
	AccountKey string     `json:"account_key,omitempty"`
	Effect     string     `json:"effect"`
	ExpiresAt  time.Time  `json:"expires_at"`
	UsedAt     *time.Time `json:"used_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
}

type Session struct {
	ID                 string         `json:"id,omitempty"`
	Key                string         `json:"key"`
	TraceSession       string         `json:"trace_session,omitempty"`
	TraceTurn          string         `json:"trace_turn,omitempty"`
	TraceRun           string         `json:"trace_run,omitempty"`
	TraceStep          string         `json:"trace_step,omitempty"`
	Actor              string         `json:"actor,omitempty"`
	ProfileKey         string         `json:"profile_key,omitempty"`
	TargetKey          string         `json:"target_key"`
	AccountKey         string         `json:"account_key,omitempty"`
	Protocol           string         `json:"protocol"`
	Mode               string         `json:"mode"`
	Status             string         `json:"status"`
	Effect             string         `json:"effect"`
	Command            string         `json:"command,omitempty"`
	PolicySnapshot     map[string]any `json:"policy_snapshot,omitempty"`
	ApprovalRef        string         `json:"approval_ref,omitempty"`
	HostKeyFingerprint string         `json:"host_key_fingerprint,omitempty"`
	HostKeyAddress     string         `json:"host_key_address,omitempty"`
	GatewayKey         string         `json:"gateway_key,omitempty"`
	StartedAt          *time.Time     `json:"started_at,omitempty"`
	EndedAt            *time.Time     `json:"ended_at,omitempty"`
	ExitCode           int            `json:"exit_code"`
	ErrorKind          string         `json:"error_kind,omitempty"`
	Error              string         `json:"error,omitempty"`
	BytesIn            int            `json:"bytes_in"`
	BytesOut           int            `json:"bytes_out"`
	Truncated          bool           `json:"truncated"`
	RecordingKey       string         `json:"recording_key,omitempty"`
	EventSeq           int            `json:"event_seq,omitempty"`
	CreatedAt          time.Time      `json:"created_at"`
	UpdatedAt          time.Time      `json:"updated_at"`
}

type Event struct {
	ID         string         `json:"id,omitempty"`
	SessionKey string         `json:"session_key"`
	Seq        int            `json:"seq"`
	TS         time.Time      `json:"ts"`
	Kind       string         `json:"kind"`
	Actor      string         `json:"actor,omitempty"`
	Payload    map[string]any `json:"payload,omitempty"`
}

type Recording struct {
	ID         string    `json:"id,omitempty"`
	Key        string    `json:"key"`
	SessionKey string    `json:"session_key"`
	Format     string    `json:"format"`
	Path       string    `json:"path"`
	SHA256     string    `json:"sha256"`
	Size       int       `json:"size"`
	Encrypted  bool      `json:"encrypted"`
	KeyID      string    `json:"key_id,omitempty"`
	WrappedKey string    `json:"-"` // never expose wrapped key material in API output
	DurationMS int       `json:"duration_ms"`
	Truncated  bool      `json:"truncated"`
	CreatedAt  time.Time `json:"created_at"`
}

type RecordingView struct {
	SessionKey string `json:"session_key"`
	Format     string `json:"format"`
	Content    string `json:"content"`
	SHA256     string `json:"sha256"`
	Size       int    `json:"size"`
	Truncated  bool   `json:"truncated"`
}

type HostKey struct {
	ID          string     `json:"id,omitempty"`
	Key         string     `json:"key"`
	SessionKey  string     `json:"session_key"`
	TargetKey   string     `json:"target_key,omitempty"`
	Address     string     `json:"address"`
	Algorithm   string     `json:"algorithm"`
	Fingerprint string     `json:"fingerprint"`
	Status      string     `json:"status"`
	FirstSeen   time.Time  `json:"first_seen"`
	ApprovedAt  *time.Time `json:"approved_at,omitempty"`
	ApprovedBy  string     `json:"approved_by,omitempty"`
}

type Gateway struct {
	ID        string    `json:"id,omitempty"`
	Key       string    `json:"key"`
	Name      string    `json:"name,omitempty"`
	Address   string    `json:"address"`
	Port      int       `json:"port"`
	Username  string    `json:"username,omitempty"`
	AuthType  string    `json:"auth_type"`
	SecretRef string    `json:"secret_ref,omitempty"`
	Enabled   bool      `json:"enabled"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type ExecRequest struct {
	TargetKey    string      `json:"target"`
	CI           string      `json:"ci,omitempty"`
	AccountKey   string      `json:"account,omitempty"`
	Argv         []string    `json:"argv,omitempty"`
	Effect       string      `json:"effect,omitempty"`
	TimeoutSec   int         `json:"timeout_sec,omitempty"`
	Interactive  bool        `json:"interactive,omitempty"`
	Shell        bool        `json:"shell,omitempty"`
	SFTP         bool        `json:"sftp,omitempty"`
	Input        []byte      `json:"input,omitempty"`
	SFTPOp       string      `json:"sftp_op,omitempty"`
	RemotePath   string      `json:"remote_path,omitempty"`
	RemotePathTo string      `json:"remote_path_to,omitempty"`
	Content      []byte      `json:"content,omitempty"`
	Query        string      `json:"query,omitempty"`
	K8s          *K8sRequest `json:"k8s,omitempty"`
}

type SFTPEntry struct {
	Name      string    `json:"name"`
	Path      string    `json:"path,omitempty"`
	Size      uint64    `json:"size,omitempty"`
	Mode      uint32    `json:"mode,omitempty"`
	ModTime   time.Time `json:"mod_time,omitempty"`
	Directory bool      `json:"directory,omitempty"`
	Symlink   bool      `json:"symlink,omitempty"`
}

type SFTPResult struct {
	Operation string      `json:"operation"`
	Path      string      `json:"path"`
	PathTo    string      `json:"path_to,omitempty"`
	Content   []byte      `json:"content,omitempty"`
	Size      int         `json:"size,omitempty"`
	SHA256    string      `json:"sha256,omitempty"`
	Entry     *SFTPEntry  `json:"entry,omitempty"`
	Entries   []SFTPEntry `json:"entries,omitempty"`
	Truncated bool        `json:"truncated,omitempty"`
}

type DBResult struct {
	Engine       string   `json:"engine"`
	Columns      []string `json:"columns,omitempty"`
	Rows         [][]any  `json:"rows,omitempty"`
	RowCount     int      `json:"row_count"`
	AffectedRows int64    `json:"affected_rows,omitempty"`
	CommandTag   string   `json:"command_tag,omitempty"`
	Truncated    bool     `json:"truncated,omitempty"`
}

type K8sRequest struct {
	Verb       string   `json:"verb"`
	Resource   string   `json:"resource"`
	APIGroup   string   `json:"api_group,omitempty"`
	APIVersion string   `json:"api_version,omitempty"`
	Namespace  string   `json:"namespace,omitempty"`
	Name       string   `json:"name,omitempty"`
	Container  string   `json:"container,omitempty"`
	Command    []string `json:"command,omitempty"`
	Port       int      `json:"port,omitempty"`
	Path       string   `json:"path,omitempty"`
	PatchType  string   `json:"patch_type,omitempty"`
	Body       string   `json:"body,omitempty"`
}

type K8sResult struct {
	Verb        string `json:"verb"`
	Resource    string `json:"resource"`
	APIGroup    string `json:"api_group,omitempty"`
	Namespace   string `json:"namespace,omitempty"`
	Name        string `json:"name,omitempty"`
	StatusCode  int    `json:"status_code"`
	ContentType string `json:"content_type,omitempty"`
	Body        string `json:"body,omitempty"`
	Truncated   bool   `json:"truncated,omitempty"`
}

type ExecResult struct {
	Session         Session     `json:"session"`
	Stdout          string      `json:"stdout,omitempty"`
	Stderr          string      `json:"stderr,omitempty"`
	ExitCode        int         `json:"exit_code"`
	Truncated       bool        `json:"truncated"`
	StdoutTruncated bool        `json:"stdout_truncated,omitempty"`
	StderrTruncated bool        `json:"stderr_truncated,omitempty"`
	StdoutBytes     int         `json:"stdout_bytes"`
	StderrBytes     int         `json:"stderr_bytes"`
	InputBytes      int         `json:"input_bytes,omitempty"`
	OutputSHA256    string      `json:"output_sha256,omitempty"`
	Recording       *Recording  `json:"recording,omitempty"`
	SFTP            *SFTPResult `json:"sftp,omitempty"`
	DB              *DBResult   `json:"db,omitempty"`
	K8s             *K8sResult  `json:"k8s,omitempty"`
}

type SessionFilter struct {
	TargetKey string
	Status    string
	TraceID   string
	Limit     int
}

type Decision struct {
	Allow            bool     `json:"allow"`
	Effect           string   `json:"effect"`
	RequiresApproval bool     `json:"requires_approval"`
	Reason           string   `json:"reason,omitempty"`
	GrantKey         string   `json:"grant_key,omitempty"`
	MatchedRule      string   `json:"matched_rule,omitempty"`
	Constraints      []string `json:"constraints,omitempty"`
}
