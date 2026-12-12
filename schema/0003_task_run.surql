-- silphium schema migration 0003
--
-- M3: tool calling + task execution.
-- 1. run_event.type ASSERT 放开，加 tool.call / tool.result。
-- 2. 建 task_run 表（plan.md 第四节）。

USE NS silphium DB main;

-- run_event.type 现在接受工具事件。
-- SurrealDB 4.0 的 ASSERT 不能直接改，所以用 REMOVE + DEFINE 重写。
-- REMOVE FIELD 没有 IF EXISTS，所以先检查字段是否存在。
-- 实际上 DEFINE FIELD IF NOT EXISTS 会覆盖，所以直接 DEFINE 即可。
DEFINE FIELD IF NOT EXISTS type ON run_event TYPE string ASSERT $value INSIDE ['run.start', 'text.delta', 'tool.call', 'tool.result', 'memory.proposed', 'run.end', 'error'];

-- task_run ---------------------------------------------------------------
-- 一次 exec_task 的归属。run_event.run 指向这里的 id。

DEFINE TABLE IF NOT EXISTS task_run SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS session ON task_run TYPE record<session>;
DEFINE FIELD IF NOT EXISTS turn ON task_run TYPE record<turn>;
DEFINE FIELD IF NOT EXISTS instruction ON task_run TYPE string;
DEFINE FIELD IF NOT EXISTS workdir ON task_run TYPE string;
DEFINE FIELD IF NOT EXISTS status ON task_run TYPE string DEFAULT 'running' ASSERT $value INSIDE ['running', 'done', 'failed', 'aborted'];
DEFINE FIELD IF NOT EXISTS steps ON task_run TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS cost ON task_run TYPE float DEFAULT 0.0;
DEFINE FIELD IF NOT EXISTS env ON task_run TYPE option<string>;
DEFINE FIELD IF NOT EXISTS started_at ON task_run TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS finished_at ON task_run TYPE option<datetime>;
DEFINE INDEX IF NOT EXISTS task_run_session ON task_run FIELDS session;
DEFINE INDEX IF NOT EXISTS task_run_turn ON task_run FIELDS turn;
