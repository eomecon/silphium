package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/compact"
	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/llm"
)

// TestReplayCompact is the compaction baseline replay (design doc 7.5).
//
// It is skipped unless SILPHIUM_REPLAY_OUT names an output directory. With the
// variable set it drives the real App.turn → App.context → Compactor.Prepare →
// core.wireMessages path on scripted conversations and writes one JSONL file
// per scenario plus a metrics JSON summary.
//
// Neither model is called over the network: the summarizer is deterministic
// (keeps transcript lines that mention "约定" and carries the previous summary
// forward) and the chat client records the exact wire messages then answers
// "收到。". Numbers computed from it are an offline estimate (未接真实模型，
// 估算口径), not provider billing.
func TestReplayCompact(t *testing.T) {
	outDir := os.Getenv("SILPHIUM_REPLAY_OUT")
	if outDir == "" {
		t.Skip("SILPHIUM_REPLAY_OUT 未设置，跳过回放基准")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatalf("create output dir: %v", err)
	}

	scenarios := []replayScenario{
		{Name: "40-b800", Turns: 40, Runes: 240, Budget: 800},
		{Name: "40-b2000", Turns: 40, Runes: 240, Budget: 2000},
		{Name: "40-tools-b3000", Turns: 40, Runes: 240, Budget: 3000, ToolRunes: 1600},
		{Name: "32k", Turns: 400, Runes: 300, Budget: 32000},
		{Name: "400-b8000", Turns: 400, Runes: 300, Budget: 8000},
	}
	for _, sc := range scenarios {
		metrics, err := runReplay(sc, outDir)
		if err != nil {
			t.Fatalf("scenario %s: %v", sc.Name, err)
		}
		t.Logf("scenario %s: %s", sc.Name, metrics)
	}
}

type replayScenario struct {
	Name   string
	Turns  int
	Runes  int
	Budget int
	// ToolRunes > 0 appends an assistant call row and a tool result row after
	// each turn, so the legacy trim window has old tool output to slide over.
	ToolRunes int
}

// replayRecord is one line of the per-turn JSONL (design 7.5 / PRD 7).
type replayRecord struct {
	TurnSeq               int    `json:"turn_seq"`
	CompactVersion        int    `json:"compact_version"`
	Event                 string `json:"event"`
	CompressedHistoryHash string `json:"compressed_history_hash"`
	CompressedHistoryToks int    `json:"compressed_history_tokens"`
	EstimateTokens        int    `json:"estimate_tokens"`
	SummaryModelCalls     int    `json:"summary_model_calls"`
	EventVersion          int    `json:"event_version"`
}

type replayMetrics struct {
	Scenario          string `json:"scenario"`
	Budget            int    `json:"budget"`
	Model             string `json:"model"`
	Summarizer        string `json:"summarizer"`
	Turns             int    `json:"turns"`
	Events            int    `json:"events"`
	SummaryModelCalls int    `json:"summary_model_calls"`
	// StabilityEqualHash applies the PRD section 7 formula literally: adjacent
	// non-event requests in one compact_version group with equal
	// compressed_history_hash. It is 0% for any mode that appends new turns,
	// because the whole-segment hash changes even when the earlier bytes did
	// not.
	StabilityPairs     int     `json:"stability_pairs"`
	StabilityEqualHash int     `json:"stability_equal_hash"`
	StabilityRate      float64 `json:"stability_rate"`
	// StabilityPrefix follows US1's wording ("与前一个请求对应段字节完全
	// 相同"): the previous request's serialized segment is a byte prefix of
	// the current one, i.e. nothing already sent changed, new turns appended.
	StabilityPrefixPairs int     `json:"stability_prefix_pairs"`
	StabilityPrefixOK    int     `json:"stability_prefix_ok"`
	StabilityPrefixRate  float64 `json:"stability_prefix_rate"`
	HistoryChanges       int     `json:"history_changes"`
	PrefixChanges        int     `json:"prefix_changes"`
	EstimateTokensTotal  int     `json:"estimate_tokens_total"`
	FullHistoryTokensTot int     `json:"full_history_tokens_total"`
	BillingRatio         float64 `json:"billing_ratio"`
}

func (m replayMetrics) String() string {
	return fmt.Sprintf("budget=%d turns=%d events=%d calls=%d hash-equal=%.1f%% (%d/%d) prefix-stable=%.1f%% (%d/%d) changes=%d prefix-changes=%d billing=%.3fx",
		m.Budget, m.Turns, m.Events, m.SummaryModelCalls,
		100*m.StabilityRate, m.StabilityEqualHash, m.StabilityPairs,
		100*m.StabilityPrefixRate, m.StabilityPrefixOK, m.StabilityPrefixPairs,
		m.HistoryChanges, m.PrefixChanges, m.BillingRatio)
}

// recordingClient is an llm.Client that records the wire messages of the last
// request and answers with a fixed line. It never reaches a provider.
type recordingClient struct {
	last []llm.Message
}

func (c *recordingClient) Stream(_ context.Context, req llm.Request) (<-chan llm.Chunk, error) {
	c.last = append([]llm.Message(nil), req.Messages...)
	out := make(chan llm.Chunk, 2)
	out <- llm.Chunk{Text: "收到。"}
	out <- llm.Chunk{Done: true}
	close(out)
	return out, nil
}

func runReplay(sc replayScenario, outDir string) (replayMetrics, error) {
	ctx := context.Background()
	st := newFakeStore()
	session, err := st.CreateSession(ctx, "回放 "+sc.Name, "")
	if err != nil {
		return replayMetrics{}, err
	}
	sum := &replaySummarizer{}
	client := &recordingClient{}
	app := &App{Store: st, Core: core.NewChat(client), Out: io.Discard, MaxTurns: 4}
	app.sessionID = session.ID
	app.Compactor = &compact.Compactor{
		Store:         st,
		Summarizer:    sum,
		Model:         "replay-deterministic",
		MainModel:     "replay-deterministic",
		Budget:        sc.Budget,
		FallbackTurns: 4,
		Mode:          replayMode(),
	}

	var records []replayRecord
	var segments []string
	var fullHistoryTotal int
	var fullHistoryTexts []string
	prevSummaryRows := 0

	for i := 0; i < sc.Turns; i++ {
		seq := i + 1
		userText := fmt.Sprintf("第 %d 轮：%s", seq, strings.Repeat("内容", sc.Runes/2))
		if seq == 3 {
			userText = "约定：所有中文文档用全角标点，commit 用中文，不主动 push。"
		}
		if sc.ToolRunes > 0 && seq > 1 {
			if _, err := st.AppendTurn(ctx, session.ID, "assistant", fmt.Sprintf("调用工具 %d", seq), false); err != nil {
				return replayMetrics{}, err
			}
			if _, err := st.AppendTurn(ctx, session.ID, "tool", fmt.Sprintf("工具输出 %d：%s", seq, strings.Repeat("数据", sc.ToolRunes/2)), false); err != nil {
				return replayMetrics{}, err
			}
		}
		callsBefore := len(sum.calls)
		if err := app.turn(ctx, session.ID, userText); err != nil {
			return replayMetrics{}, fmt.Errorf("turn %d: %w", seq, err)
		}
		if sc.ToolRunes > 0 {
			if _, err := st.AppendTurn(ctx, session.ID, "assistant", "收到。", false); err != nil {
				return replayMetrics{}, err
			}
		}

		// The full-resend baseline: every turn so far, verbatim, with no
		// compaction at all.
		fullHistoryTexts = append(fullHistoryTexts, userText)
		for _, text := range fullHistoryTexts {
			fullHistoryTotal += compact.Estimate(text)
		}
		fullHistoryTexts = append(fullHistoryTexts, "收到。")

		calls := len(sum.calls) - callsBefore
		event := "none"
		eventVersion := 0
		if len(st.summaries) > prevSummaryRows {
			row := st.summaries[len(st.summaries)-1]
			if row.Kind == "stub" {
				event = "stub"
			} else {
				event = "summary"
			}
			eventVersion = row.Version
		}
		prevSummaryRows = len(st.summaries)
		compactVersion := st.summaryVersion
		if replayMode() == compact.ModeLegacy {
			compactVersion = 0 // legacy path: no session.compact_version yet
		}

		segment := compressedHistorySegment(client.last)
		wireTokens := 0
		for _, msg := range client.last {
			wireTokens += compact.Estimate(msg.Content)
		}
		segments = append(segments, segment.text)
		records = append(records, replayRecord{
			TurnSeq:               seq,
			CompactVersion:        compactVersion,
			Event:                 event,
			CompressedHistoryHash: sha256Hex(segment.text),
			CompressedHistoryToks: segment.tokens,
			EstimateTokens:        wireTokens,
			SummaryModelCalls:     calls,
			EventVersion:          eventVersion,
		})
	}

	metrics := computeReplayMetrics(sc, records, segments, fullHistoryTotal, len(sum.calls))
	metrics.Summarizer = "deterministic-fake (未接真实模型，估算口径)"
	if err := writeReplayOutputs(outDir, sc.Name, records, metrics); err != nil {
		return replayMetrics{}, err
	}
	return metrics, nil
}

func sha256Hex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

type segmentImage struct {
	text   string
	tokens int
}

// compressedHistorySegment takes the compacted history segment from the real
// wireMessages output: the summary system message (when present) plus the
// history messages, stopping before the current user line. With no pinned or
// recall background the wire is [summary?] + history + current user, so the
// segment is every message before the last one.
func compressedHistorySegment(msgs []llm.Message) segmentImage {
	if len(msgs) == 0 {
		return segmentImage{}
	}
	body := msgs
	if body[len(body)-1].Role == "user" {
		body = body[:len(body)-1]
	}
	var b strings.Builder
	tokens := 0
	for _, msg := range body {
		b.WriteString(`{"role":`)
		b.WriteString(jsonString(msg.Role))
		b.WriteString(`,"content":`)
		b.WriteString(jsonString(msg.Content))
		b.WriteString("}\n")
		tokens += compact.Estimate(msg.Content)
	}
	return segmentImage{text: b.String(), tokens: tokens}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// computeReplayMetrics applies the PRD section 7 formulas to one scenario.
func computeReplayMetrics(sc replayScenario, records []replayRecord, segments []string, fullHistoryTotal, calls int) replayMetrics {
	m := replayMetrics{
		Scenario:             sc.Name,
		Budget:               sc.Budget,
		Model:                "none (deterministic fake summarizer)",
		Turns:                len(records),
		SummaryModelCalls:    calls,
		FullHistoryTokensTot: fullHistoryTotal,
	}
	prevHash := ""
	for i, rec := range records {
		m.EstimateTokensTotal += rec.EstimateTokens
		if rec.Event != "none" {
			m.Events++
		}
		if i > 0 && rec.CompressedHistoryHash != prevHash {
			m.HistoryChanges++
		}
		if i > 0 && !strings.HasPrefix(segments[i], segments[i-1]) {
			m.PrefixChanges++
		}
		prevHash = rec.CompressedHistoryHash

		// Stability: adjacent non-event requests in the same compact_version
		// run. An event turn breaks the run and is never paired across.
		if i == 0 || rec.Event != "none" {
			continue
		}
		prev := records[i-1]
		if prev.Event != "none" || prev.CompactVersion != rec.CompactVersion {
			continue
		}
		m.StabilityPairs++
		if prev.CompressedHistoryHash == rec.CompressedHistoryHash {
			m.StabilityEqualHash++
		}
		m.StabilityPrefixPairs++
		if strings.HasPrefix(segments[i], segments[i-1]) {
			m.StabilityPrefixOK++
		}
	}
	if m.StabilityPairs > 0 {
		m.StabilityRate = float64(m.StabilityEqualHash) / float64(m.StabilityPairs)
	}
	if m.StabilityPrefixPairs > 0 {
		m.StabilityPrefixRate = float64(m.StabilityPrefixOK) / float64(m.StabilityPrefixPairs)
	}
	if fullHistoryTotal > 0 {
		m.BillingRatio = float64(m.EstimateTokensTotal) / float64(fullHistoryTotal)
	}
	return m
}

func writeReplayOutputs(outDir, name string, records []replayRecord, metrics replayMetrics) error {
	var b strings.Builder
	for _, rec := range records {
		line, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(outDir, name+".jsonl"), []byte(b.String()), 0o644); err != nil {
		return err
	}
	mb, err := json.MarshalIndent(metrics, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(outDir, name+".metrics.json"), mb, 0o644)
}

// replaySummarizer is the deterministic stand-in for the summary model: it
// keeps the lines that state a convention and carries the previous summary
// forward. No network call is made.
type replaySummarizer struct {
	calls []compact.Request
}

func (s *replaySummarizer) Summarize(_ context.Context, req compact.Request) (string, error) {
	s.calls = append(s.calls, req)
	if req.Shrink > 0 {
		return truncateRunes(req.Previous, req.Shrink), nil
	}
	var lines []string
	for _, line := range strings.Split(req.Transcript, "\n") {
		if strings.Contains(line, "约定") {
			lines = append(lines, line)
		}
	}
	kept := ""
	if strings.Contains(req.Previous, "约定") {
		kept = req.Previous
	}
	return "## 当前任务\n继续\n## 用户纠正\n" + kept + "\n" + strings.Join(lines, "\n"), nil
}

// truncateRunes keeps the first n runes of s.
func truncateRunes(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n])
}

// replayMode reads SILPHIUM_COMPACT_MODE for the harness, matching what
// compactModeFromEnv does in main: event by default, legacy as the switch.
func replayMode() string {
	if m := os.Getenv("SILPHIUM_COMPACT_MODE"); m == compact.ModeEvent || m == compact.ModeLegacy {
		return m
	}
	return compact.ModeEvent
}
