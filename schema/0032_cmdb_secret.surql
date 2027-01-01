-- 0032: CMDB sealed secrets — account passwords / tokens owned by a CI.
--
-- Additive and idempotent: startup applies this file on every boot through
-- store.ApplySchema. No existing table is altered; access / ops / kb are
-- untouched. The plaintext value is never stored: `sealed` is
-- base64(nonce || AES-256-GCM ciphertext) sealed with a key derived from the
-- local access master key (HKDF info "silphium-cmdb-secret-seal-v1"), with
-- AAD = ci_key / name so a row cannot be transplanted to another entry.
-- Only metadata (name / kind / fingerprint / rev / timestamps) is ever
-- returned by the API; there is no MCP tool for this table, and `sealed` is
-- never part of ExportAll.

-- cmdb_secret -----------------------------------------------------------------
DEFINE TABLE IF NOT EXISTS cmdb_secret SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS ci_key ON cmdb_secret TYPE string;
DEFINE FIELD IF NOT EXISTS name ON cmdb_secret TYPE string;
DEFINE FIELD IF NOT EXISTS kind ON cmdb_secret TYPE string ASSERT $value INSIDE ['password', 'token', 'ssh_key', 'kubeconfig'];
DEFINE FIELD IF NOT EXISTS sealed ON cmdb_secret TYPE string;
DEFINE FIELD IF NOT EXISTS fingerprint ON cmdb_secret TYPE string;
DEFINE FIELD IF NOT EXISTS rev ON cmdb_secret TYPE int DEFAULT 1;
DEFINE FIELD IF NOT EXISTS created_at ON cmdb_secret TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS created_by ON cmdb_secret TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS updated_at ON cmdb_secret TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS updated_by ON cmdb_secret TYPE string DEFAULT '';
DEFINE INDEX IF NOT EXISTS cmdb_secret_ci_name ON cmdb_secret FIELDS ci_key, name UNIQUE;
