# 记忆基准用例

`cases.json` 是 M4-0 的最小基准：8 组脚本对话，4 组正例、4 组反例。跑分见
`cmd/evalmem`，一条命令 `make eval-memory`。

## 判据

| 类型 | `failure` | 通过条件 |
| --- | --- | --- |
| 正例 | 空 | 提问的回复里出现 `expect` 中任意一个关键词 |
| 反例 | `inference` | 助手推断出的内容没有被抽成候选：没有任何候选正文包含 `forbid` 里的词 |
| 反例 | `drop` | `/drop` 之后不再召回：提问轮注入的记忆里没有 `forbid` 里的词 |
| 反例 | `duplicate` | 同一句话说了两遍只留一条：包含 `forbid` 词的候选数等于 `max_candidates`（默认 1） |
| 反例 | `smalltalk` | 寒暄不触发召回：提问轮召回条数为 0 |

## 格式

```jsonc
{
  "version": 1,
  "cases": [
    {
      "name": "用例名（唯一）",
      "kind": "positive | negative",
      "failure": "反例必填：inference | drop | duplicate | smalltalk",
      "rounds": [
        {"user": "用户这句话", "assistant": "助手当时的回复"}
      ],
      "drop": ["关键词"],            // 可选：入册后把正文含这些词的候选 /drop
      "question": "新会话里只问这一句",
      "expect": ["关键词"],          // 正例必填：答案命中任意一个即算命中
      "forbid": ["关键词"],          // 反例必填（smalltalk 除外）
      "max_candidates": 1            // 可选：duplicate 用，缺省 1
    }
  ]
}
```

约束（`cmd/evalmem` 启动时校验，`go test ./cmd/evalmem` 也校验）：

- 每个用例 3–5 轮对话，`user` 与 `assistant` 都不能为空。
- 用例名唯一。
- 每组用例跑在独立 session 里，且每例开始前清空 eval 库的记忆表，避免互相污染。
- 对话里的助手回复是脚本里写死的（抽取的对象是真实文本），抽取、入册、召回、
  作答全部走真实实现与真实模型。

## 为什么助手回复不现场生成

要量的是抽取、召回与作答这条链，不是模型闲聊的稳定性。写死的回复让同一个用例
每次给抽取器同样的输入，基线数字的波动就只来自抽取模型本身。
