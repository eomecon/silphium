# Ops 编排夹具

本目录是 `docs/spec/ops-orchestration/ops-playbook.md` 的验收样例，不是运行数据。

- `aws-cli-kit/`：带 `SKILL.md` 与可选 `ops.toml` 的技能包；声明只读能力、写入能力与 `cli` 适配器。不包含凭证、账号或真实命令输出。
- `playbooks/aws-account-preflight.json`：只读预检剧本样例，带账号断言。
- `playbooks/aws-ecs-guarded-scale.json`：非生产/生产可用的受保护写入样例，包含人工确认点、验证后断言和 `on_failure` 回滚。回滚受主写入步骤的人工确认授权，仍须在 Docker sandbox 执行并记录证据。

夹具只表达契约形状；字段以 T3/T4 实现时的校验器为准，任何与设计不一致之处先改文档和夹具再写实现。
