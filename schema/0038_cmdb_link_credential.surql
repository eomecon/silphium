-- 0038: a shared credential CI binds an access_target that is already owned by
-- its database CI (cmdb_link role=access). The single_ref uniqueness index must
-- only count ownership links, so role=credential links evaluate single_ref to
-- NONE and can coexist with the owner link; the edge index still keeps each
-- (ci_key, ref_kind, ref_key) unique.
--
-- Redefining a computed field uses OVERWRITE without MIGRATE (see 0026/0037):
-- existing rows already store single_ref values consistent with the new rule,
-- so re-running is idempotent.
DEFINE FIELD OVERWRITE single_ref ON cmdb_link TYPE option<string> VALUE IF $this.ref_kind = 'doc' OR $this.role = 'credential' THEN NONE ELSE $this.ref_kind + ':' + $this.ref_key END;
