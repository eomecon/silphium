-- 0026: runs interrupted by a gateway restart become resumable in place.
--
-- Relaxing an existing field uses OVERWRITE without MIGRATE, per 0024.

USE NS silphium DB main;

DEFINE FIELD OVERWRITE status ON ops_run TYPE string DEFAULT 'running' ASSERT $value INSIDE ['running', 'waiting_gate', 'interrupted', 'succeeded', 'failed', 'rolled_back', 'cancelled'];
