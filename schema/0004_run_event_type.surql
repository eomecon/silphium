-- silphium schema migration 0004
--
-- 修 run_event.type 的 ASSERT。0003 想用 DEFINE FIELD IF NOT EXISTS 加上
-- tool.call / tool.result，但 IF NOT EXISTS 在字段已存在时整条跳过（4.0.2 实测），
-- 老库仍然是 0001 的 5 个值，工具事件写入被 schema 拒绝。
--
-- 用 OVERWRITE 重写定义：只换定义、不动已存的数据，重复执行结果相同。
-- 不用 REMOVE FIELD：兼容级别 4 下它会清掉已存行的该字段值，之后再加回必填字段
-- 还得配 MIGRATE EXISTING ROWS。

USE NS silphium DB main;

DEFINE FIELD OVERWRITE type ON run_event TYPE string ASSERT $value INSIDE ['run.start', 'text.delta', 'tool.call', 'tool.result', 'memory.proposed', 'run.end', 'error'];
