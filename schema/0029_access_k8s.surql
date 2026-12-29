-- 0029: Kubernetes access broker fields — namespace/resource/verb allow
-- lists and regex deny rules on grants. Additive and idempotent.

USE NS silphium DB main;

DEFINE FIELD IF NOT EXISTS kube_namespaces ON access_grant TYPE array<string> DEFAULT [];
DEFINE FIELD IF NOT EXISTS kube_resources ON access_grant TYPE array<string> DEFAULT [];
DEFINE FIELD IF NOT EXISTS kube_verbs ON access_grant TYPE array<string> DEFAULT [];
DEFINE FIELD IF NOT EXISTS kube_deny ON access_grant TYPE array<string> DEFAULT [];
