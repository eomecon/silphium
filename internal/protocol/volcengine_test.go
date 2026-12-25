package protocol

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEncryptedReasoningRoundTripsOpenAIToResponses(t *testing.T) {
	body := []byte(`{"id":"chatcmpl-1","model":"doubao-seed-2-1-pro","choices":[{"index":0,"message":{"role":"assistant","content":"hi","reasoning_content":"plan","encrypted_content":"enc-abc"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15,"prompt_tokens_details":{"cached_tokens":4},"completion_tokens_details":{"reasoning_tokens":3}}}`)
	out, err := ConvertResponse(Responses, OpenAI, body)
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	resp := decodeBody(t, out)
	usage := resp["usage"].(map[string]any)
	outDetails, _ := usage["output_tokens_details"].(map[string]any)
	if outDetails == nil || outDetails["reasoning_tokens"] != float64(3) {
		t.Fatalf("usage = %+v", usage)
	}
	output := resp["output"].([]any)
	item, ok := output[0].(map[string]any)
	if !ok || item["type"] != "reasoning" || item["encrypted_content"] != "enc-abc" {
		t.Fatalf("reasoning item = %+v", output)
	}
	summary, _ := item["summary"].([]any)
	if len(summary) != 1 || summary[0].(map[string]any)["text"] != "plan" {
		t.Fatalf("summary = %+v", item["summary"])
	}

	reqRaw := decodeBody(t, []byte(`{"model":"doubao-seed-2-1-pro","input":[{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"plan"}],"encrypted_content":"enc-abc"},{"type":"message","role":"assistant","content":[{"type":"output_text","text":"hi"}]},{"type":"message","role":"user","content":[{"type":"input_text","text":"next"}]}]}`))
	next, err := ConvertRequest(Responses, OpenAI, reqRaw)
	if err != nil {
		t.Fatalf("convert request: %v", err)
	}
	msgs := next["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("messages = %+v", msgs)
	}
	assistant := msgs[0].(map[string]any)
	if assistant["reasoning_content"] != "plan" || assistant["encrypted_content"] != "enc-abc" {
		t.Fatalf("assistant = %+v", assistant)
	}
}

func TestEncryptedReasoningStreamSignatureBridge(t *testing.T) {
	t.Run("openai encrypted delta to anthropic signature", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writer, err := NewStreamWriter(Anthropic, rec, "doubao-seed-2-1-pro")
		if err != nil {
			t.Fatalf("writer: %v", err)
		}
		if err := writer.Write(Chunk{ID: "chatcmpl-1", Model: "doubao-seed-2-1-pro", Reasoning: "plan"}); err != nil {
			t.Fatalf("write reasoning: %v", err)
		}
		if err := writer.Write(Chunk{ReasoningSignature: "enc-abc"}); err != nil {
			t.Fatalf("write signature: %v", err)
		}
		if err := writer.Write(Chunk{Content: "hi"}); err != nil {
			t.Fatalf("write content: %v", err)
		}
		if err := writer.Finish("stop", nil); err != nil {
			t.Fatalf("finish: %v", err)
		}
		body := rec.Body.String()
		if !strings.Contains(body, `"type":"signature_delta"`) || !strings.Contains(body, `"signature":"enc-abc"`) {
			t.Fatalf("missing signature delta: %s", body)
		}
	})

	t.Run("anthropic signature delta to openai encrypted_content", func(t *testing.T) {
		stream := "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"thinking\",\"thinking\":\"\"}}\n\n" +
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"thinking_delta\",\"thinking\":\"plan\"}}\n\n" +
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"signature_delta\",\"signature\":\"sig-xyz\"}}\n\n" +
			"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":2}}\n\n" +
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
		rec := httptest.NewRecorder()
		writer, err := NewStreamWriter(OpenAI, rec, "doubao-seed-2-1-pro")
		if err != nil {
			t.Fatalf("writer: %v", err)
		}
		if _, err := ParseStream(Anthropic, strings.NewReader(stream), func(c Chunk) error {
			return writer.Write(c)
		}); err != nil {
			t.Fatalf("parse: %v", err)
		}
		if err := writer.Finish("stop", nil); err != nil {
			t.Fatalf("finish: %v", err)
		}
		body := rec.Body.String()
		if !strings.Contains(body, `"encrypted_content":"sig-xyz"`) {
			t.Fatalf("missing encrypted_content: %s", body)
		}
	})
}

func TestResponsesStreamCarriesEncryptedReasoning(t *testing.T) {
	rec := httptest.NewRecorder()
	writer, err := NewStreamWriter(Responses, rec, "doubao-seed-2-1-pro")
	if err != nil {
		t.Fatalf("writer: %v", err)
	}
	if err := writer.Write(Chunk{ID: "chatcmpl-1", Model: "doubao-seed-2-1-pro", Reasoning: "plan"}); err != nil {
		t.Fatalf("write reasoning: %v", err)
	}
	if err := writer.Write(Chunk{ReasoningSignature: "enc-abc"}); err != nil {
		t.Fatalf("write signature: %v", err)
	}
	if err := writer.Write(Chunk{Content: "hi"}); err != nil {
		t.Fatalf("write content: %v", err)
	}
	if err := writer.Finish("stop", nil); err != nil {
		t.Fatalf("finish: %v", err)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"encrypted_content":"enc-abc"`) {
		t.Fatalf("missing encrypted_content: %s", body)
	}
}
