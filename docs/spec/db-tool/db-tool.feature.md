# 数据库工具（db）— 行为描述

记的是查库、改库这件事：数据库连接信息已经记在 CMDB 的 `database` CI 里，密码封存在同一个 CI 的 `cmdb_secret` 里（多台库共用同一套账号时，密码封存在一个 `credential` CI 里、由这些 `database` CI 引用）；silphium 的「访问」本来就管着受控连接、授权、人工审批、会话与录像。这一版把 mink 的 8 种引擎接进「访问」的数据库通道，让操作者或任意 agent 按 CI 查询与修改数据库，改、删和判定不出的语句必须由人批准。

产品说明与开发设计见 [db-tool.md](db-tool.md)。

```mermaid
flowchart TD
  A[在 CMDB 登记 database CI 与 cmdb_secret] --> B[操作者或 agent 按 CI 发起一条语句]
  B --> C{CI 存在、type=database、active?}
  C -->|否| C1[拒绝：not_found / not_database / retired]
  C -->|是| D{engine 与 attrs 合法?}
  D -->|否| D1[拒绝：unsupported_engine / invalid_attr]
  D -->|是| E[派生或更新 access target、账号、默认 grant 与 link]
  E --> F{sqlpolicy 分类}
  F -->|解析失败或多语句| F1[拒绝：denied，不执行]
  F -->|read / write / destructive| G{grant 判定}
  G -->|无匹配 grant| G1[拒绝：denied，记会话]
  G -->|read 直通| I[解析 cmdb 密钥并连接执行]
  G -->|write 或 destructive| H[进入 waiting_approval 会话]
  H -->|批准| I
  H -->|拒绝 / 超时 / 取消| H1[不执行：approval_rejected / timeout / session_closed]
  I --> J{连接与语句成功?}
  J -->|否| J1[失败并记会话：connect_failed / exec_failed / secret_unavailable]
  J -->|是| K[脱敏结果与加密录像，返回结果与会话]
```

## 场景

### 只读查询

  Scenario: 按 database CI 执行只读语句
    Given CMDB 里有一个 active 的 database CI，attrs 带 engine、address、port、database、username
    When 操作者或 agent 用这个 CI 的 key 发起一条 select 语句
    Then 派生或更新这条 CI 对应的 access target 与默认账号
    And 语句按 read 分类命中读 grant 直接执行
    And 返回结构化结果与会话 key，不进入人工审批
    And 访问会话、事件与加密录像里留下这次查询

  Scenario: 列出 database CI 不含密钥值
    When 操作者执行 silphium tool db list 或 agent 调用 MCP 工具 db_list
    Then 返回 CMDB 里的 database CI、引擎、目标、库名、用户名、是否配置密钥与是否就绪
    And 响应里没有任何密钥值

### 改删与审批

  Scenario: 写语句等待人工审批后执行
    Given 一个就绪的 database CI
    When 发起一条 update 或 insert 语句
    Then 语句按 write 分类命中写 grant 并进入 waiting_approval 会话
    And 在 /ui/access 或 silphium access approve 批准之前不执行
    And 批准后执行并返回结果，会话与录像记录这次查询

  Scenario: 破坏语句审批被拒绝不执行
    Given 一个就绪的 database CI
    When 发起一条 delete 或 drop 语句
    Then 语句按 destructive 分类进入 waiting_approval 会话
    And 审批被拒绝时返回 approval_rejected
    And 语句不执行，会话记下拒绝

  Scenario: 审批等待超时取消
    Given 一个进入 waiting_approval 的会话
    When 5 分钟内没有人批准或拒绝
    Then 返回 timeout 并取消会话
    And 语句不执行

  Scenario: 判不出类型的语句按 destructive 审批
    Given 一个就绪的 database CI
    When 发起一条未知关键字或未知 Redis 命令的语句
    Then 按 destructive 分类进入 waiting_approval，而不是直接放行

  Scenario: 多语句或解析失败被拒绝
    Given 一个就绪的 database CI
    When 发起一条包含多条语句或无法解析的语句
    Then 返回 denied，不执行也不进入人工审批

### 凭据与 CMDB

  Scenario: 密码来自同 CI 的 cmdb_secret
    Given database CI 配了 password_secret 或同 CI 有名为 password 的 cmdb_secret
    Then 派生账号的 secret_ref 指向 cmdb://<ci-key>/<name>
    And 执行时通过访问既有通道解密，账号与日志里只有引用没有密钥值

  Scenario: 多台库共用同一套账号密码
    Given 一个 credential CI 的 attrs 写了用户名与 host_pattern=db-*.haochang.tv，它的 cmdb_secret 里有 password
    And 两个 database CI 的地址匹配 db-*.haochang.tv，password_secret 都指向 cmdb://<credential-ci>/password 且没写 username
    When 分别按这两个 database CI 发起查询
    Then 两个派生账号的 secret_ref 都是 cmdb://<credential-ci>/password，用户名都继承凭据 CI 的用户名
    And 凭据 CI 与每个派生 target 之间各有一条 role=credential 的 cmdb_link
    And 轮换时只改 credential CI 的 password 一次，两个 CI 的下一次查询都用新密码

  Scenario: 引用凭据 CI 不合法时不派生
    Given database CI 的 password_secret 指向不存在、不是 credential 类型或已退役的 CI，或数据库地址不匹配凭据 CI 的 host_pattern
    When 发起查询
    Then 返回 invalid_attr
    And 不派生 target、不连接

  Scenario: database CI 写了 username 时以它为准
    Given database CI 既写了 username 又引用了带 username 的 credential CI
    When 派生账号
    Then 账号用户名取 database CI 自己的 username

  Scenario: 显式密码引用失败不回退空密码
    Given database CI 的 password_secret 指向一个不存在的密钥
    When 发起查询
    Then 返回 secret_unavailable
    And 不会回退到空密码连接

  Scenario: CI 不存在、类型不对或已退役
    When 按一个不存在、type 不是 database 或已退役的 CI 发起查询
    Then 分别返回 not_found、not_database、retired
    And 不派生也不连接

  Scenario: 不支持的引擎或缺失属性
    Given 一个 database CI 的 engine 不在 8 个引擎里，或缺少 address、sqlite 缺 database、端口越界
    When 发起查询
    Then 返回 unsupported_engine 或 invalid_attr
    And 不派生也不连接

  Scenario: 修改 CI 属性后派生目标更新
    Given 已按一个 database CI 执行过查询并派生了 access target
    When 操作者把 CI 的 database 或 tls 属性改掉
    And 再次按这个 CI 发起查询
    Then 派生 target 的对应字段更新为新的值
    And 操作者改过的派生 grant 不被覆盖

### 边界与保护

  Scenario: 同 key 非派生 target 冲突
    Given access 里已有一个同 key 的人工登记 target，且没有 cmdb_derived 标签
    When 按这个 CI 发起查询
    Then 返回 target_conflict
    And 不覆盖人工登记的目标

  Scenario: 查询会话与录像在访问页可查
    Given 一次查询已经执行
    When 打开 /ui/access 或执行 silphium access show、events、recording
    Then 能看到会话的时间线、事件与加密录像里的脱敏结果
    And 没有新增的查询日志表

### 工具面与工程

  Scenario: 内置注册 silphium-db 与 skill
    When gateway 启动
    Then mcp_server 里有 key 为 silphium-db 的内置行与同名 skill
    And 自家 chat 与 SDLC agent 能调用 db_list 与 db_query

  Scenario: 六平台纯 Go 编译
    When 用 CGO_ENABLED=0 为 linux、darwin、windows 的 amd64 与 arm64 构建
    Then 六个组合全部编译通过（M0 已实测）
