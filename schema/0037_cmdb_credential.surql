-- 0037: CMDB CI type whitelist gains `credential` — a shared credential
-- holder CI (attrs e.g. username / host_pattern; the password stays sealed in
-- its cmdb_secret) that several `database` CIs reference through
-- attrs.password_secret.
--
-- Relaxing an existing field uses OVERWRITE without MIGRATE (see 0005/0024):
-- the stored rows already carry a whitelisted type, so rewriting the
-- definition changes nothing on disk and re-running is idempotent.
DEFINE FIELD OVERWRITE type ON cmdb_ci TYPE string ASSERT $value INSIDE ['service', 'host', 'database', 'kube_cluster', 'kube_namespace', 'workload', 'domain', 'credential'];
