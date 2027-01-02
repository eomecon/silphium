# 模型用量归属（usage）验收记录

日期 2027-01-02；版本 **0.17.0**（已发布，tag `v0.17.0`）；实测环境：kube 网关 `0.0.0.0:20188`（PID 3765730，0.17.0 实测二进制由工作区构建 `-X main.version=0.17.0`），嵌入前端资产 `assets/index-BQTiNzlm.js`、`assets/index-IyxrPgKi.css`（与本机 `web/dist` 一致）；家里 Mac 经 `http://127.0.0.1:20188`（SSH 隧道）访问，办公室 Mac 直连 `10.0.2.253:20188`。

## 自动化验证（全部 PASS）

| 命令 | 结果 |
|------|------|
| `make check`（fmt-check / vet / test / lint） | PASS，`0 issues.`（2027-01-02 18:58，含既有全部包测试） |
| `cd web && bun run typecheck` | PASS（`tsc --noEmit` 无输出） |
| `make check-ui`（`scripts/check_page_layout.py`） | `OK: 页面外壳符合布局约定（铺满主区 + 单行 PageHeader 或桌面窗口标题工具栏）` |
| `python3 ~/.agents/skills/ct-indie/scripts/check_design_thin.py docs/spec/usage/usage.md` | `OK: 开发设计非薄（1 个文件）` |
| `python3 ~/.agents/skills/ct-ui/scripts/check_frontend_bdd.py docs/spec/usage/usage.feature.md --page docs/spec/usage/usage.page.md --project .` | `OK: 前端 BDD 断言可判定`（rc=0） |
| `SILPHIUM_TEST_ENDPOINT=ws://127.0.0.1:20199 go test ./internal/store/` | PASS（临时内存 SurrealDB 4.0.2；含新增 `TestGatewayUsageRollupAndMonth`：滚动汇总绝对值幂等、按天去重、最近明细带归属、旧列迁移） |
| 迁移实测（另起临时库，旧 `gateway_usage` 已有行） | 0039 首次应用成功，旧行四列补 `''`；重跑无报错、不重复迁移 |

新测试清单：

- `internal/gateway/usage_attribution_test.go`：`TestProxyAttributesUsageToDeviceTokenAndBoundProvider`（家里/办公室/未绑定 token、显式模型覆盖、`X-Silphium-Feature` 白名单、用量字段逐项）、`TestBoundProviderUnavailableIsAnErrorNotAFallback`（不存在 / 已禁用 → 503，不转发不记用量）、`TestBuildFeatureCompleterCarriesAttribution`（研判/周报标签、落库 caller=local、失败与空 usage 不记）、`TestTokenRenameBindAndCallerFallback`、`TestBuildUsageReportAggregatesAndConcludes`、`TestUsageConclusionEmptyMonth`、`TestRenderUsageExport`（CSV 列头与 BOM、Markdown 内容）、`TestParseUsageMonth`、`TestUsageReportAndExportEndpoints`（200 / 400 / 503、附件头）。
- `internal/llm/complete_test.go`：`TestCompleteParsesUsage`（`Reply.Usage` 解析与缺省零值）。
- `internal/store/gateway_usage_test.go`：`TestGatewayUsageRollupAndMonth`（集成）。

## 实机配置（kube）

- `~/.silphium/config.toml`（备份 `config.toml.bak-20270102-before-usage-attribution`）：`ha-gateway` 加 `account = "company"`、`default_model = "qwen/deepseek-v4.1-flash"`；`token-bailian` 加 `account = "personal"`、`default_model = "deepseek-v4.1-flash-1214"`；网关 `default_model` 仍是 `token-bailian/deepseek-v4.1-flash-1214`。
- `silphium gateway tokens list`：
  - `03acdf99` → 名称「家里 Mac」、默认厂商 `token-bailian`
  - `2266eedc` → 名称「办公室 Mac」、默认厂商 `ha-gateway`
- kube 二进制备份 `~/.local/bin/silphium.bak-0.17.0-pre-usage-20270102`。

## 实机核对

- **家里 Mac（个人账号）**：`POST http://10.0.2.253:20188/v1/chat/completions`（Authorization: Bearer 家里 token；模型 `silphium`；`X-Silphium-Feature: report`）→ 上游返回 `deepseek-v4.1-flash-1214`、usage 51 tokens。报表新增行：`personal / 家里 Mac / report / token-bailian / bailian / deepseek-v4.1-flash-1214 / 1 次 / 51 tokens`；本会话经同一 token 的 Claude Code 请求记 `chat`（`家里 Mac / token-bailian / personal`）。
- **办公室 Mac（公司账号）**：从 dawning 读 `~/.claude/settings.json` 的 token（`ANTHROPIC_BASE_URL=http://10.0.2.253:20188`、`ANTHROPIC_MODEL=silphium`）直连 kube → 上游返回 `deepseek-v4.1-flash`（ha-gateway 的 `qwen/deepseek-v4.1-flash`）、usage 38 tokens。报表新增行：`company / 办公室 Mac / chat / ha-gateway / generic / qwen/deepseek-v4.1-flash / 1 次 / 38 tokens`。
- **月度报表（2027-01，`GET /api/usage/report?month=2027-01`）**：账号汇总 `个人账号 15 次 / 3,410,685 tokens（0.3%）`、`公司账号 1 次 / 38 tokens（0.0%）`、`未标注 7,342 次 / 1,103,489,389 tokens（99.7%）`；结论句：`个人账号占全部 tokens 的 0.3%；公司账号占 0.0%，去向：对话 100.0%。未标注占全部 tokens 的 99.7%（0.17.0 之前的历史记录，无来源字段）。`
- **导出**：`GET /api/usage/export?month=2027-01&format=csv` → `Content-Disposition: attachment; filename="silphium-usage-2027-01.csv"`、`text/csv; charset=utf-8`、带 UTF-8 BOM，列头 `月份,账号,账号标签,来源,功能,厂商,模型,供应商,请求数,prompt_tokens,completion_tokens,total_tokens,cached_tokens,cache_write_tokens`；`format=md` → `text/markdown; charset=utf-8`，含账号汇总、结论、明细与脚注；`format=pdf` / `month=2027-13` → 400。
- **模型页实看（Playwright，`http://127.0.0.1:20188/ui/settings/models`）**：`#usage-title` 区渲染月份下拉（2027 年 1 月 … 2026 年 8 月）、导出 CSV / 导出 Markdown 两个链接（`/api/usage/export?month=2027-01&format=csv|md`）、三块账号汇总、结论句、按功能拆分表与明细表；数据与接口一致。页面唯一 console error 是既有的厂商「百炼用量」配额查询 502（`/api/providers/token-bailian/usage`，见下）。

## 与卡片的出入 / 未做

- **未配置 `usage_secret_ref`**：kube 上没有百炼 AK/SK 密钥可挂（CMDB 仅有一条无关的 `service:aliyun-yitushenghua` 的 `aliyun_aksk`），所以 `token-bailian` / `ha-gateway` 的 `usage_secret_ref` 为空，模型页「百炼用量」配额条查询返回 502（既有能力，不影响归属报表）；另 kube 的公司账号是 `ha-gateway` 中转（vendor=generic），不是第二条百炼条目。要挂百炼用量查询需提供个人百炼的 AK/SK 存进 CMDB 后设 `usage_secret_ref`。
- **未入账**：网关内置网页对话（core.Chat 直连）与记忆抽取的直连调用没有用量字段，不进 `gateway_usage`，报表脚注已写明。
- **历史行**：0.17.0 之前的 7,342 条 `gateway_usage` 归「未标注」，不猜测回填；因此 2027-01 整月的「个人账号占比」被历史量摊薄到 0.3%，看 0.17.0 之后（按来源）的增量才是本次要证明的口径。
- **未点验**：模型页月份切换只验了接口 `month=2026-12` 路径（单测）与下拉渲染，未在浏览器里手动切一次月；「导出 CSV / 导出 Markdown」未在浏览器里实际点下载（链接与响应头已核）。
- **发布**：与另一会话的数据库查询共享凭据 CI（提交 `fc4a411`）一起发布 0.17.0 —— release 提交 `4d8e46a`，tag `v0.17.0` 已推 GitHub / GitCode / Gitee；`make release-build` 六平台产物、`make release-upload`：GitHub 7 资产、GitCode 7 资产成功，Gitee 只传上 `checksums.txt`（附件配额 1 GB 已满，release 页 `https://gitee.com/eomecon/silphium/releases/v0.17.0`，id `1562596`）；GitHub `https://github.com/eomecon/silphium/releases/tag/v0.17.0`、GitCode `https://gitcode.com/eomecon/silphium/releases/v0.17.0`。kube 实机核对原本用合并工作区构建（PID 3765730），上传后已换为官方 `silphium_0.17.0_linux_amd64.tar.gz`（sha256 `23803e75…`，备份 `~/.local/bin/silphium.bak-0.17.0-merged-20270102`），PID 3853382，`silphium version` = 0.17.0，UI 资产 `index-BQTiNzlm.js` / `index-IyxrPgKi.css` 一致，`/api/usage/report` 与 CSV 导出正常。GitCode / Gitee 的 `main` 上各有平台自动提交 `0189057 docs: 适配本站的 README（由 silphium 仓自动生成）`（只加 `README.osc.md`），未合并回本地 main，这两个远端的 main 未更新（tag 与 release 已推）。
