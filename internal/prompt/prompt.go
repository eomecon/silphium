package prompt

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

const FormatVersion = "1"

// OutputContract tells the model what shape its final answer must take.
type OutputContract struct {
	Instructions string          `json:"instructions"`
	Schema       json.RawMessage `json:"schema"`
}

// SkillRef tells the agent which bound skills are available and where they
// live in the local skill library.
type SkillRef struct {
	Key         string `json:"key"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Path        string `json:"path"`
}

// IR is the structured prompt exchanged inside Silphium. Rendering is a pure
// function of this value so the same input always produces the same text and
// hash, which is what prompt version snapshots rely on.
type IR struct {
	FormatVersion  string         `json:"format_version,omitempty"`
	SystemPolicy   string         `json:"system_policy,omitempty"`
	BotRole        string         `json:"bot_role,omitempty"`
	Skills         []SkillRef     `json:"skills,omitempty"`
	ProjectRules   string         `json:"project_rules,omitempty"`
	Playbook       string         `json:"playbook,omitempty"`
	TaskContract   any            `json:"task_contract,omitempty"`
	Artifacts      any            `json:"artifacts,omitempty"`
	UntrustedInput string         `json:"untrusted_input,omitempty"`
	OutputContract OutputContract `json:"output_contract"`
}

// Snapshot is a rendered prompt together with its content hash.
type Snapshot struct {
	Hash     string `json:"hash"`
	Rendered string `json:"rendered"`
}

// SectionOrder is the fixed order of rendered sections: static layers come
// first so upstream prefix caching can reuse them across stages and work items.
var SectionOrder = []string{
	"system_policy",
	"bot_role",
	"skills",
	"project_rules",
	"playbook",
	"task_contract",
	"artifacts",
	"untrusted_input",
	"output_contract",
}

// Render renders the IR as Markdown prose wrapped in fixed XML-like boundary
// tags, with JSON payloads for structured layers. The XML tags are formatting
// boundaries, not a security boundary; untrusted input is JSON-string encoded
// so it cannot close a boundary itself.
func (ir IR) Render() (string, error) {
	var b strings.Builder
	for _, section := range SectionOrder {
		tag := section
		switch section {
		case "system_policy":
			writeProseSection(&b, tag, ir.SystemPolicy)
		case "bot_role":
			writeProseSection(&b, tag, ir.BotRole)
		case "skills":
			value := ir.Skills
			if value == nil {
				value = []SkillRef{}
			}
			text, err := marshalIndented(value)
			if err != nil {
				return "", fmt.Errorf("渲染 skills 失败: %w", err)
			}
			writeRawSection(&b, tag, text)
		case "project_rules":
			writeProseSection(&b, tag, ir.ProjectRules)
		case "playbook":
			writeProseSection(&b, tag, ir.Playbook)
		case "task_contract":
			value := ir.TaskContract
			if value == nil {
				value = map[string]any{}
			}
			text, err := marshalIndented(value)
			if err != nil {
				return "", fmt.Errorf("渲染 task_contract 失败: %w", err)
			}
			writeRawSection(&b, tag, text)
		case "artifacts":
			value := ir.Artifacts
			if value == nil {
				value = []any{}
			}
			text, err := marshalIndented(value)
			if err != nil {
				return "", fmt.Errorf("渲染 artifacts 失败: %w", err)
			}
			writeRawSection(&b, tag, text)
		case "untrusted_input":
			encoded, err := json.Marshal(ir.UntrustedInput)
			if err != nil {
				return "", fmt.Errorf("渲染 untrusted_input 失败: %w", err)
			}
			writeRawSection(&b, tag, string(encoded))
		case "output_contract":
			text, err := marshalIndented(ir.OutputContract)
			if err != nil {
				return "", fmt.Errorf("渲染 output_contract 失败: %w", err)
			}
			writeRawSection(&b, tag, text)
		}
	}
	return b.String(), nil
}

// RenderSnapshot renders the prompt and returns its SHA-256 hash.
func (ir IR) RenderSnapshot() (Snapshot, error) {
	rendered, err := ir.Render()
	if err != nil {
		return Snapshot{}, err
	}
	return Snapshot{Hash: Hash(rendered), Rendered: rendered}, nil
}

// Hash returns the SHA-256 hex digest used to identify a prompt snapshot.
func Hash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func writeProseSection(b *strings.Builder, tag, content string) {
	writeRawSection(b, tag, strings.TrimSpace(escapeClosingTag(content, tag)))
}

func writeRawSection(b *strings.Builder, tag, content string) {
	b.WriteString("<")
	b.WriteString(tag)
	b.WriteString(">\n")
	b.WriteString(content)
	if content != "" && !strings.HasSuffix(content, "\n") {
		b.WriteByte('\n')
	}
	b.WriteString("</")
	b.WriteString(tag)
	b.WriteString(">\n")
}

func marshalIndented(value any) (string, error) {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// escapeClosingTag neutralises a literal closing tag inside prose so a model
// prompt or project rule cannot break the section boundaries.
func escapeClosingTag(content, tag string) string {
	closing := "</" + tag + ">"
	lowerContent := strings.ToLower(content)
	lowerClosing := strings.ToLower(closing)
	if !strings.Contains(lowerContent, lowerClosing) {
		return content
	}
	var b strings.Builder
	for i := 0; i < len(content); {
		if i+len(closing) <= len(content) && strings.ToLower(content[i:i+len(closing)]) == lowerClosing {
			b.WriteString("&lt;")
			b.WriteString(closing[1:])
			i += len(closing)
			continue
		}
		b.WriteByte(content[i])
		i++
	}
	return b.String()
}
