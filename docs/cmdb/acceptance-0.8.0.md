# CMDB M1（0.8.0）验收记录

- 日期：2027-01-01
- 环境：macOS / arm64，Go 1.27.5，本地 SurrealDB `ws://127.0.0.1:20180`
- 依据：[产品设计稿](../spec/cmdb/01-product-design.md)（F1–F13、R1–R12、验收 A1–A9）、[技术设计稿](../spec/cmdb/02-technical-design.md)（T1–T11）
- 范围：M1（0.8.0）的 P0 需求与 A1–A9。PRD 标为 P1 的 Web 管理页（F12）与导出（F13）不阻塞发布，随 0.8.x 补。

## 走查方式

A1–A9 以自动化脚本走查为主，全部跑在真实 SurrealDB 上（各自独立 namespace，不碰 `silphium/main`）：

- `internal/gateway/cmdb_integration_test.go` 的 `TestCMDBGatewayAcceptance`：经真实 HTTP 路由（`/api/cmdb/*`、`/api/access/*`）从 seed 走到事件审计。
- `internal/cmdb/integration_test.go`：服务层真库覆盖（schema 约束、CI 生命周期与并发 CAS、搜索、关系与绑定、上下文包、seed 幂等）。
- 无库走查：`internal/cmdb/{validate,seed,neighbors}_test.go`、`internal/gateway/cmdb_api_test.go`、`cmd/silphium/cmdb_cli_test.go`、`cmd/silphium/cmdb_mcp_test.go`（MCP 协议层用 `httptest` 网关，不需要真库）。

复现命令：

```sh
SILPHIUM_TEST_ENDPOINT=ws://127.0.0.1:20180 go test \
  ./internal/cmdb/ ./internal/gateway/ ./internal/access/ ./internal/ops/ ./cmd/silphium/ -count=1
```

本次结果：以上 5 个包全部 `ok`；`go test ./... -count=1`、`go vet ./...`、`golangci-lint run ./internal/cmdb/... ./internal/gateway/... ./cmd/silphium/...`（0 issues）、`gofmt -l` 均通过。

## 逐条结果（A1–A9）

| 编号 | 实际走查 | 证据 | 结果 |
|---|---|---|---|
| A1 | 3 个 access target（ssh / db / k8s 各一）→ 第一次 `seed` 只输出 3 条待建、不写库；`seed --apply` 建 3 个 CI（`host:` / `db:` / `k8s:` 前缀，类型 `host` / `database` / `kube_cluster`）与 3 条 `access_target` link（`role=access`、`source=imported`），未知 kind 跳过并记原因；再次 `--apply` 0 新增 0 修改，手工登记的冲突 CI 不被覆盖 | `TestProposeSeedMapping`、`TestSeedIntegration`（真库：dry-run / apply / 二次 apply `CreatedCIs=0 CreatedLinks=0` 且全部 `ExistingCI && ExistingLink`）、`TestCMDBGatewayAcceptance`（HTTP：`POST /api/cmdb/seed` 干跑 → apply → 再次 apply）、`TestCMDBCLIWriteCommands`（`cmdb seed` 表格与 `--apply` 摘要） | PASS |
| A2 | 登记 `service:payment-api`（project=pay env=prod owner=team-pay label tier=core）→ `rel add depends_on service:ledger`、`rel add runs_on host:web-01` → `link add access_target web-01`、`link add doc doc:abc --role runbook`；`search q=payment env=prod` 命中；`context service:payment-api` 返回邻居 `service:ledger` 与 `host:web-01`、target 摘要（key / kind / address:port / enabled）与文档条目（id / title / role）；响应中无任何凭据、账号或 `secret_ref` | `TestCMDBGatewayAcceptance`（HTTP：创建、关系、绑定、搜索、context；响应不含 `secret` / 凭据字段）、`TestServiceIntegrationSearch`（q / env / label / owner / type / status 过滤与精确命中优先）、`TestServiceIntegrationContext`（邻居、target 摘要、文档标题与 `missing` 降级） | PASS |
| A3 | `access target list --ci service:payment-api` 只返回 `web-01`；MCP `access_list_targets {"ci":"service:payment-api"}` 同结果；不带参数时与 0.8 之前一致；`access target add … --ci <ci_key>` 先校验 CI 再写 target 并绑 link | `TestAccessTargetCLIListFiltersAndAddCI`（CLI：`--ci/--project/--env/--kind/--q` 透传，无过滤不发查询串，`add --ci` 请求体带 `ci_key`）、`TestAccessTargetsCIFilter`（HTTP：`?ci=` 有绑定 / 未知 CI 空列表 / 与 `project,env,kind,q` 组合；无 CMDB 时忽略 `ci`）、`TestAccessTargetPostWithCIKey`（未知 CI → 404 且不写 target）、`TestAccessMCPListTargetsFilters`（MCP 参数透传）、`TestCMDBGatewayAcceptance`（HTTP：`?ci=` 只返回绑定的 target） | PASS |
| A4 | `cmdb_neighbors service:payment-api --depth 1` 只有 `service:ledger` 与 `host:web-01`；`--depth 2` 还包含 `ledger` 的邻居 `db:pay-main`；`depth=9` 钳制到 2；节点上限 200、边上限 500，超出 `truncated: true` 且不产生指向集合外节点的悬空边 | `TestServiceIntegrationRelsAndLinks`（真库 depth 1 / 2 / 9 与 `rel` 过滤、未知 root 404、非法 rel 400）、`TestWalkNeighborsDepth`、`TestWalkNeighborsCycleNoDuplicates`、`TestWalkNeighborsTruncatedByNodes`、`TestWalkNeighborsTruncatedByEdges`、`TestCMDBGatewayAcceptance`（HTTP neighbors） | PASS |
| A5 | 两个终端对同一 CI 以 `--rev 1` 并发更新：恰好一个成功（rev→2），另一个 `ErrRevConflict` 不覆盖；HTTP 过期 rev 返回 409 且响应带当前 `rev`；patch 无变化不提 rev | `TestServiceIntegrationCIConcurrentCAS`（真库两 goroutine 同 rev 并发，一成一败）、`TestCMDBGatewayAcceptance`（HTTP：过期 rev → 409 带当前 rev；正确 rev → rev=2；无变化 patch 保持 rev=2） | PASS |
| A6 | 退役后默认搜索不出现、`status=retired` / `all` 可见；`show` / `events` 仍可见；对 retired CI 新增 link / rel 被拒（`ErrRetired` / HTTP 409）；`ci restore` 后恢复 active | `TestServiceIntegrationSearch`（默认排除 retired，`status=retired`、`status=all` 均可见）、`TestServiceIntegrationRelsAndLinks`（retired CI 加 link / rel → `ErrRetired`）、`TestServiceIntegrationCI`（retire → restore，同状态 no-op）、`TestCMDBGatewayAcceptance`（HTTP：retired 加 rel → 409；restore → active） | PASS |
| A7 | 依次创建、更新、加关系、加绑定、删除绑定 / 关系、退役、恢复 → `cmdb events <key>` 依次可见对应事件，每条带 `actor`、`detail`，CI 事件另带 `rev` | `TestCMDBGatewayAcceptance`（HTTP：`ci_created`/`ci_updated`/`rel_added`/`link_added` 计数与字段；`link_removed`/`rel_removed` 的 `actor=carol`）、`TestServiceIntegrationCI`（真库事件序列 `ci_created, ci_updated, ci_retired, ci_restored` 与 actor）、`TestCMDBCLIReadCommands`（`cmdb events` 输出） | PASS |
| A8 | 重复 `rel add` 同一三元组 → 409；把同一 `access_target` 绑到第二个 CI → 409（`target_already_linked`）；`rel add` 指向不存在的 CI → 404；冲突在单条写入语句返回，原数据不变 | `TestServiceIntegrationRelsAndLinks`（重复 rel `ErrConflict`、未知 CI `ErrNotFound`、同 target 第二 CI `ErrConflict` 含 `target_already_linked`）、`TestCMDBGatewayAcceptance`（HTTP：重复 rel 409、已绑 target 409、未知 target / CI 404）、`TestCMDBErrorMapping` | PASS |
| A9 | `silphium mcp cmdb` 启动并调用 4 个只读工具（`cmdb_search` / `cmdb_get` / `cmdb_neighbors` / `cmdb_context`）均正常返回；调用写工具名（如 `cmdb_delete`）返回 unknown tool；`tools/list` 恰好 4 个只读工具 | `TestCMDBMCPToolsAreReadOnly`、`TestCMDBMCPProxyAndValidation`（initialize / tools/list / tools/call 往返、`cmdb_delete` → unknown tool、缺参 / 越界 / 未知参数拒绝）、`TestCMDBMCPGatewayErrorBecomesToolError` | PASS |

## 设计待确认点实测结论

- **K5**：SurrealDB 的 `INSERT IGNORE` 遇到唯一索引冲突时返回空结果（不报错），seed 与并发创建据此判断「已存在」——已由 `TestSchemaIntegrationConstraints` / `TestServiceIntegrationCI` 在真库确认。
- **K1**：`UPDATE … WHERE rev = $rev` 单语句 CAS 在并发下恰好一成一败——已由 `TestServiceIntegrationCIConcurrentCAS` 确认。
- **Q5 / R8**：`doc` 绑定不校验文档存在，`context` 中找不到标题的文档标 `missing: true`——已由 `TestServiceIntegrationContext` 确认。

## 说明

- A1 的 HTTP 走查用 2 个 target（ssh + db），3 种 kind（含 k8s 与未知 kind 跳过）由 `TestSeedIntegration` / `TestProposeSeedMapping` 覆盖，两者共用同一个 `proposeSeed` 与 `Seed` 实现。
- A9 的 MCP 走查经 `handleCMDBMCPLine`（与 stdio 入口同一处理器）转发到 `httptest` 网关：工具层只做参数校验与 HTTP 转发，不直接触库。
- 0.8.0 发布时未做（P1，不阻塞发布）：Web `/ui/cmdb` 只读页（F12）、`cmdb export`（F13）；两者已在 0.8.1 补齐，见下节。

## 0.8.1 补全（P1：F12 / F13）

| 项 | 走查 | 证据 | 结果 |
|---|---|---|---|
| F13 导出 | `silphium cmdb export [--format json]` → `GET /api/cmdb/export` 导出全部 CI（含 retired）、Rel、Link，按 key 稳定排序、不设上限；`--format` 非 json 报错 | `TestServiceIntegrationExport`（真库：4 个 CI 含 retired 及其 labels / attrs、1 条 Rel、1 条 Link，顺序稳定）、`TestCMDBGatewayAcceptance`（真库 HTTP：退役后导出包含 retired CI，删净 Rel 后 `rels=[]`，Link 3 条）、`TestCMDBExportHandler`（空导出仍输出三个数组、错误码映射）、`TestCMDBCLIExport`（`--format json` 与非法格式） | PASS |
| F12 Web `/ui/cmdb` | 只读页：列表 + 搜索（q / 类型 / 状态 / env / project / owner）+ 详情（属性、邻居 1–2 跳与按关系过滤、绑定的 access 目标与文档含 `missing` 标记、变更事件）；侧边栏新增「CMDB」入口。仅调用 GET 接口，不提供任何写操作 | `web/src/pages/CMDBPage.tsx`、`web/src/api/cmdb.ts`、`web/src/router.tsx`、`web/src/components/AppShell.tsx`、`web/src/styles.css`；`make web-build`（tsc --noEmit + vite build）通过；用测试 namespace 起临时 Gateway 以无头浏览器走查：列表显示 4 个 active CI、`状态=全部` 显示 5 个含 retired、搜索 `ledger` 过滤到 1 个、详情显示 `web-01` 目标与 `doc:abc`（missing / runbook）、邻居 1 跳 4 节点 3 边、2 跳 4 节点 4 边、事件列表正常 | PASS |

