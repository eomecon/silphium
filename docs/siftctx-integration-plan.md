# Siftctx 风格工具输出压缩集成方案

## 背景

**Siftctx** 是一个本地代理，通过内容感知的压缩减少编码代理的 token 消耗。核心设计：
- 压缩工具输出（日志、JSON、代码、散文）
- 保留重要信息（错误、警告、匹配查询的内容）
- 确定性压缩（相同输入 → 相同输出，prompt cache 友好）
- 无损可恢复（存储原始内容，可检索）

**Silphium** 现状：
- 工具输出通过 `formatResult()` 格式化，每部分限制 2000 字符
- `trimTools()` 将旧工具输出替换为 stub：`[工具输出已省略 N 字符]`
- 所有输出保存在 `run_event` 表，可通过 `search_turns` 检索
- 没有内容感知的压缩，只是简单截断或替换

## 目标

在 silphium 中集成 siftctx 风格的智能压缩，减少 token 消耗，同时：
1. 保留重要信息（错误、最终状态、关键输出）
2. 保持可恢复性（通过 `search_turns` 检索原始内容）
3. 不破坏现有架构
4. 配置灵活（可开关、调整阈值）

## 架构设计

### 集成点选择

**推荐：在 `chat.go:execute()` 中压缩**

```
工具执行 → output
    ↓
[NEW] compress.Output(output, queryTerms)
    ↓
返回压缩后的 output
    ↓
作为 tool role 消息发送给模型
```

**理由**：
- 统一入口：所有工具输出都经过这里
- 时机合适：在输出进入消息之前压缩
- 不影响 compact：压缩和摘要是两个独立的优化
- 可测试：压缩逻辑独立，易于单元测试

**不选择其他方案的原因**：
- ❌ 在 `formatResult()` 中压缩：只适用于 exec_task，不适用于其他工具
- ❌ 增强 `trimTools()`：这是事后处理，压缩时机太晚
- ❌ 添加代理层：silphium 直接调用 API，不需要代理

### 模块设计

创建 `internal/compress/` 包：

```
internal/compress/
├── compress.go      # 主入口：Output() 函数
├── detect.go        # 内容类型检测
├── lines.go         # 日志/命令输出压缩
├── json.go          # JSON 压缩
├── code.go          # 代码压缩
├── prose.go         # 散文压缩
├── important.go     # 重要信息识别（错误、警告等）
└── compress_test.go # 单元测试
```

### 核心接口

```go
package compress

// Options 配置压缩行为
type Options struct {
    MinRunes       int      // 最小阈值，低于此值不压缩（默认 1500）
    MaxRunes       int      // 最大阈值，超过此值强制压缩（默认 5000）
    KeepRecent     int      // 保护最近 N 个工具结果不压缩（默认 4）
    QueryTerms     []string // 用户查询词，匹配的内容优先保留
    ToolName       string   // 工具名称，用于判断是否保护（如 read、edit）
}

// Result 压缩结果
type Result struct {
    Compressed string // 压缩后的内容
    Original   string // 原始内容（用于存储）
    Kind       string // 内容类型：lines/json/code/prose
    Saved      int    // 节省的字符数
    Ref        string // 引用 ID（SHA256 前 16 位）
}

// Output 压缩工具输出
// 如果内容小于 MinRunes 或工具受保护，返回原始内容
func Output(content string, opts Options) Result
```

### 内容检测

```go
package compress

// Kind 检测内容类型
func Kind(text string) string {
    stripped := strings.TrimSpace(text)
    
    // JSON：以 { 或 [ 开头
    if len(stripped) > 0 && (stripped[0] == '{' || stripped[0] == '[') {
        if json.Valid([]byte(stripped)) {
            return "json"
        }
    }
    
    lines := strings.Split(text, "\n")
    sample := lines[:min(300, len(lines))]
    
    // 代码：包含函数定义、类定义、import 等
    if looksLikeCode(sample) {
        return "code"
    }
    
    // 日志：包含时间戳、日志级别
    if looksLikeLog(sample) {
        return "lines"
    }
    
    // 默认：散文或普通文本
    return "prose"
}
```

### 压缩策略

#### 1. 日志/命令输出（lines）

保留：
- 前 15 行 + 后 15 行
- 包含错误/警告的行 + 上下文（前后 2 行）
- 匹配用户查询词的行 + 上下文
- 重复的错误模式只保留前 2 个

```go
func compressLines(text string, terms []string) string {
    lines := strings.Split(text, "\n")
    keep := make(map[int]bool)
    
    // 头尾
    for i := 0; i < 15 && i < len(lines); i++ {
        keep[i] = true
    }
    for i := max(0, len(lines)-15); i < len(lines); i++ {
        keep[i] = true
    }
    
    // 重要行（错误、警告）
    for i, line := range lines {
        if isImportant(line) {
            for j := max(0, i-2); j <= min(len(lines)-1, i+2); j++ {
                keep[j] = true
            }
        }
    }
    
    // 匹配查询词
    for i, line := range lines {
        if matchesTerms(line, terms) {
            for j := max(0, i-2); j <= min(len(lines)-1, i+2); j++ {
                keep[j] = true
            }
        }
    }
    
    // 生成输出，省略的行用摘要替代
    return buildOutput(lines, keep)
}
```

#### 2. JSON

保留：
- 数组的前 5 个 + 后 2 个元素
- 包含错误/查询词的元素
- 异常值（与其他元素不同的）
- 所有键名

```go
func compressJSON(text string, terms []string) string {
    var data interface{}
    json.Unmarshal([]byte(text), &data)
    
    compressed := shrink(data, terms)
    result, _ := json.Marshal(compressed)
    
    return string(result)
}

func shrink(value interface{}, terms []string) interface{} {
    switch v := value.(type) {
    case []interface{}:
        if len(v) > 12 {
            // 保留头尾 + 匹配项
            keep := make(map[int]bool)
            for i := 0; i < 5; i++ {
                keep[i] = true
            }
            for i := len(v) - 2; i < len(v); i++ {
                keep[i] = true
            }
            // 添加匹配项和异常值
            addMatchesAndOutliers(v, keep, terms)
            
            return filterAndShrink(v, keep, terms)
        }
        return filterAndShrink(v, nil, terms)
    case map[string]interface{}:
        result := make(map[string]interface{})
        for k, val := range v {
            result[k] = shrink(val, terms)
        }
        return result
    case string:
        if len(v) > 2000 {
            return v[:1000] + " [... " + strconv.Itoa(len(v)-2000) + " chars omitted ...] " + v[len(v)-1000:]
        }
        return v
    default:
        return v
    }
}
```

#### 3. 代码

保留：
- import 语句
- 函数/类签名
- 文档字符串
- 折叠函数体（6 行以上）
- 如果函数体包含查询词，保留不折叠

```go
func compressCode(text string, terms []string) string {
    lines := strings.Split(text, "\n")
    
    // 检测语言
    if isPython(lines) {
        return compressPython(lines, terms)
    }
    return compressBraceLanguage(lines, terms)
}

func compressPython(lines []string, terms []string) string {
    // 使用 ast 解析（需要 Go 的 Python 解析器，或用正则启发式）
    // 简化版：检测 def/class，折叠缩进块
    
    var out []string
    i := 0
    for i < len(lines) {
        line := lines[i]
        
        // 检测函数定义
        if strings.HasPrefix(strings.TrimSpace(line), "def ") {
            out = append(out, line)
            i++
            
            // 收集函数体
            var body []string
            for i < len(lines) && (strings.HasPrefix(lines[i], "    ") || strings.TrimSpace(lines[i]) == "") {
                body = append(body, lines[i])
                i++
            }
            
            // 如果函数体超过 6 行且不包含查询词，折叠
            if len(body) > 6 && !containsTerms(body, terms) {
                out = append(out, "    # [siftctx: "+strconv.Itoa(len(body))+" lines of body omitted]")
                out = append(out, "    ...")
            } else {
                out = append(out, body...)
            }
        } else {
            out = append(out, line)
            i++
        }
    }
    
    return strings.Join(out, "\n")
}
```

#### 4. 散文

保留：
- 标题行
- 开头 3 句 + 结尾 2 句
- 包含错误/查询词的句子
- 包含数字、代码、URL 的句子
- 使用 TF-IDF 评分，保留最重要的 35%

```go
func compressProse(text string, terms []string) string {
    sentences := splitSentences(text)
    if len(sentences) < 6 {
        return text
    }
    
    // 评分
    scores := make([]float64, len(sentences))
    for i, s := range sentences {
        scores[i] = scoreSentence(i, len(sentences), s, terms)
    }
    
    // 选择最重要的句子
    budget := int(float64(len(text)) * 0.35)
    kept := selectTopSentences(sentences, scores, budget)
    
    // 按原始顺序输出
    return buildProseOutput(sentences, kept)
}
```

### 重要信息识别

```go
// 错误关键词
var importantKeywords = []string{
    "error", "errors", "fatal", "exception", "traceback",
    "fail", "failed", "failure", "panic", "critical",
    "warn", "warning", "denied", "refused", "timeout",
}

func isImportant(line string) bool {
    lower := strings.ToLower(line)
    for _, kw := range importantKeywords {
        if strings.Contains(lower, kw) {
            return true
        }
    }
    // 测试失败标记
    if strings.Contains(line, "✖") || strings.Contains(line, "✗") || strings.Contains(line, "×") {
        return true
    }
    return false
}

func matchesTerms(line string, terms []string) bool {
    lower := strings.ToLower(line)
    for _, t := range terms {
        if strings.Contains(lower, strings.ToLower(t)) {
            return true
        }
    }
    return false
}
```

### 集成到 chat.go

```go
func (c *Chat) execute(ctx context.Context, call llm.ToolCall, args string) (string, error) {
    // ... 现有逻辑 ...
    
    output, err := c.invoke(ctx, call, args)
    
    // [NEW] 压缩工具输出
    if err == nil && c.Compressor != nil {
        result := c.Compressor.Compress(output, compress.Options{
            MinRunes:   1500,
            MaxRunes:   5000,
            QueryTerms: c.extractQueryTerms(), // 从用户最新消息提取
            ToolName:   call.Name,
        })
        
        if result.Saved > 0 {
            // 记录压缩信息（可选：存储到数据库）
            c.emit(ctx, Event{
                Type: EventToolCompressed,
                Payload: map[string]interface{}{
                    "tool":     call.Name,
                    "kind":     result.Kind,
                    "saved":    result.Saved,
                    "ref":      result.Ref,
                    "original": len(output),
                },
            })
        }
        
        output = result.Compressed
    }
    
    // ... 继续现有逻辑 ...
}

// extractQueryTerms 从用户最新消息提取关键词
func (c *Chat) extractQueryTerms() []string {
    if len(c.History) == 0 {
        return nil
    }
    lastUser := c.History[len(c.History)-1]
    if lastUser.Role != "user" {
        return nil
    }
    
    // 提取 3+ 字符的单词，过滤停用词
    words := regexp.MustCompile(`\b[A-Za-z_][A-Za-z0-9_\-]{2,}\b`).FindAllString(lastUser.Content, -1)
    stopwords := map[string]bool{"the": true, "and": true, "for": true, "with": true, /* ... */}
    
    var terms []string
    for _, w := range words {
        if !stopwords[strings.ToLower(w)] {
            terms = append(terms, w)
        }
    }
    return terms
}
```

### 配置

在 `cmd/silphium/main.go` 添加环境变量：

```go
// 工具输出压缩
SILPHIUM_COMPRESS_TOOLS=true     # 是否启用压缩（默认 true）
SILPHIUM_COMPRESS_MIN_RUNES=1500 # 最小阈值
SILPHIUM_COMPRESS_MAX_RUNES=5000 # 最大阈值
SILPHIUM_COMPRESS_KEEP_RECENT=4  # 保护最近 N 个工具结果
```

### 数据库 Schema（可选）

如果需要跟踪压缩统计，添加表：

```sql
-- schema/0012_tool_compression.surql
CREATE TABLE IF NOT EXISTS tool_compression (
    id UUID DEFAULT gen::uuid() PRIMARY KEY,
    session record<session>,
    turn record<turn>,
    tool string,
    kind string,           -- lines/json/code/prose
    original_size int,
    compressed_size int,
    saved int,
    ref string,            -- SHA256 前 16 位
    created_at datetime DEFAULT time::now()
);

CREATE INDEX IF NOT EXISTS tool_compression_session_idx ON tool_compression(session);
CREATE INDEX IF NOT EXISTS tool_compression_ref_idx ON tool_compression(ref);
```

### 与现有功能的关系

1. **与 `trimTools()` 的关系**：
   - `compress` 在工具输出进入消息时压缩（实时）
   - `trimTools` 在上下文超限时裁剪旧输出（事后）
   - 两者互补：先压缩，后裁剪
   - `trimTools` 的阈值可以降低（因为输出已经被压缩过）

2. **与 `search_turns` 的关系**：
   - 压缩后的输出仍然保存在 `run_event` 表
   - `search_turns` 可以检索原始内容
   - 压缩结果中添加提示：`[压缩，原始内容可用 search_turns 检索]`

3. **与 `compact` 的关系**：
   - 压缩减少单个工具输出的大小
   - 摘要压缩整个对话历史
   - 压缩后的输出更容易被摘要（因为更短）

## 实现步骤

### Phase 1: 核心压缩（1-2 周）

1. 创建 `internal/compress/` 包
2. 实现内容检测（`detect.go`）
3. 实现日志压缩（`lines.go`）- 最常用
4. 实现重要信息识别（`important.go`）
5. 编写单元测试

### Phase 2: 集成（1 周）

1. 在 `chat.go:execute()` 中调用压缩
2. 添加配置选项
3. 集成测试

### Phase 3: 其他压缩器（1-2 周）

1. JSON 压缩（`json.go`）
2. 代码压缩（`code.go`）
3. 散文压缩（`prose.go`）

### Phase 4: 优化（可选）

1. 添加压缩统计到 dashboard
2. 存储压缩元数据到数据库
3. 添加 `EventToolCompressed` 事件
4. 性能优化（缓存、并行）

## 预期效果

基于 siftctx 的数据：
- 日志输出：减少 90-99%
- JSON 输出：减少 95-99%
- 代码输出：减少 70-80%
- 散文输出：减少 60-90%
- 总体 token 消耗：减少 30-50%（取决于工具使用频率）

## 风险与缓解

1. **风险**：压缩丢失重要信息
   - **缓解**：保守策略，保留错误/警告/查询匹配；可配置阈值

2. **风险**：压缩破坏工具调用/结果配对
   - **缓解**：只压缩内容，不改变结构；保留 tool_call_id

3. **风险**：压缩增加延迟
   - **缓解**：压缩是纯 CPU 操作，通常 < 10ms；可缓存结果

4. **风险**：用户不信任压缩
   - **缓解**：默认开启但可关闭；提供统计信息；保留原始内容

## 参考

- Siftctx 源码：https://github.com/niranravindran/siftctx
- Siftctx 文档：README.md, CLAUDE.md
- Silphium 架构：internal/core/chat.go, internal/compact/compact.go
