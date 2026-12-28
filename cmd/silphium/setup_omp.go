package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// omp (oh-my-pi) keeps its configuration under $PI_CODING_AGENT_DIR (default
// ~/.omp/agent):
//
//	config.yml  modelRoles.default selects the active <provider>/<model>
//	models.yml  providers.<name> declares the OpenAI-compatible endpoint
//
// configureOmp registers a "silphium" provider pointing at the Gateway and
// makes it the default model role, leaving other providers and settings
// untouched.
const (
	ompProviderID        = "silphium"
	ompAPI               = "openai-completions"
	ompAPIKeyPlaceholder = "sk-silphium"
)

func resolveOmpAgentDir(home string) string {
	p := strings.TrimSpace(os.Getenv("PI_CODING_AGENT_DIR"))
	if p == "" {
		p = filepath.Join(home, ".omp", "agent")
	} else if p == "~" {
		p = home
	} else if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		p = filepath.Join(home, p[2:])
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return filepath.Clean(p)
}

func configureOmp(home, gwURL, token string) (updated, skipped string, err error) {
	agentDir := resolveOmpAgentDir(home)
	configPath := filepath.Join(agentDir, "config.yml")
	data, readErr := os.ReadFile(configPath)
	if readErr != nil {
		return "", "omp: no " + configPath, nil
	}

	model := setupModelName()
	if strings.ContainsAny(model, "\r\n") {
		return "", "", fmt.Errorf("omp: invalid model name")
	}
	if strings.ContainsAny(token, "\r\n") {
		return "", "", fmt.Errorf("omp: invalid gateway token")
	}

	baseURL := strings.TrimRight(gwURL, "/") + "/v1"
	configText, err := editOmpConfig(string(data), ompProviderID+"/"+model)
	if err != nil {
		return "", "", fmt.Errorf("%s: %w", configPath, err)
	}

	modelsPath := filepath.Join(agentDir, "models.yml")
	modelsData, readErr := os.ReadFile(modelsPath)
	if readErr != nil && !os.IsNotExist(readErr) {
		return "", "", readErr
	}
	apiKey := token
	if apiKey == "" {
		apiKey = ompAPIKeyPlaceholder
	}
	modelsText, err := editOmpModels(string(modelsData), baseURL, apiKey, model)
	if err != nil {
		return "", "", fmt.Errorf("%s: %w", modelsPath, err)
	}

	if err := os.WriteFile(configPath, []byte(configText), 0600); err != nil {
		return "", "", err
	}
	if err := os.WriteFile(modelsPath, []byte(modelsText), 0600); err != nil {
		return "", "", err
	}
	return fmt.Sprintf("omp: provider %s -> %s (model %s)", ompProviderID, baseURL, model), "", nil
}

// editOmpConfig sets modelRoles.default to selector, preserving other roles
// and top-level settings.
func editOmpConfig(text, selector string) (string, error) {
	lines := ompSplitLines(text)
	value := ompYAMLValue(selector)
	start, end, inline, ok := ompFindTopSection(lines, "modelRoles")
	if !ok {
		if len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) != "" {
			lines = append(lines, "")
		}
		lines = append(lines, "modelRoles:", "  default: "+value)
		return ompJoinLines(lines), nil
	}
	if inline != "" {
		if inline != "{}" {
			return "", fmt.Errorf("inline modelRoles is not supported")
		}
		lines[start] = "modelRoles:"
		lines = dshInsertLines(lines, start+1, "  default: "+value)
		return ompJoinLines(lines), nil
	}

	fieldIndent := 2
	hasField := false
	for j := start + 1; j < end; j++ {
		if dshIsIgnorable(lines[j]) {
			continue
		}
		ind := dshLineIndent(lines[j])
		if _, _, _, parsed := yamlParseLine(lines[j]); parsed && ind > 0 {
			fieldIndent = ind
			hasField = true
		}
		break
	}
	if hasField {
		for j := start + 1; j < end; j++ {
			if dshIsIgnorable(lines[j]) {
				continue
			}
			ind, key, _, parsed := yamlParseLine(lines[j])
			if parsed && ind == fieldIndent && key == "default" {
				lines[j] = dshSpaces(ind) + "default: " + value
				return ompJoinLines(lines), nil
			}
		}
	}
	insertAt := start + 1
	for j := start + 1; j < end; j++ {
		if !dshIsIgnorable(lines[j]) {
			insertAt = j + 1
		}
	}
	lines = dshInsertLines(lines, insertAt, dshSpaces(fieldIndent)+"default: "+value)
	return ompJoinLines(lines), nil
}

// ompProviderLayout describes the indentation of an existing provider entry
// so an added or updated block matches the file's own YAML style.
type ompProviderLayout struct {
	keyLine        int
	keyEnd         int
	providerIndent int
	fieldIndent    int
	step           int
}

// editOmpModels registers/updates providers.silphium in models.yml.
func editOmpModels(text, baseURL, apiKey, model string) (string, error) {
	lines := ompSplitLines(text)
	if err := validateOmpModelsYAML(lines, "models.yml"); err != nil {
		return "", err
	}
	start, end, inline, ok := ompFindTopSection(lines, "providers")
	if !ok {
		block := ompProviderBlock(2, 4, 2, baseURL, apiKey, model)
		if len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) != "" {
			lines = append(lines, "")
		}
		lines = append(lines, "providers:")
		lines = append(lines, block...)
		return ompJoinLines(lines), nil
	}
	if inline != "" {
		if inline != "{}" {
			return "", fmt.Errorf("inline providers is not supported")
		}
		lines[start] = "providers:"
		block := ompProviderBlock(2, 4, 2, baseURL, apiKey, model)
		lines = dshInsertLines(lines, start+1, block...)
		return ompJoinLines(lines), nil
	}

	layout, found, err := ompLocateProvider(lines, start, end)
	if err != nil {
		return "", err
	}
	block := ompProviderBlock(layout.providerIndent, layout.fieldIndent, layout.step, baseURL, apiKey, model)
	if found {
		out := make([]string, 0, len(lines)-(layout.keyEnd-layout.keyLine)+len(block))
		out = append(out, lines[:layout.keyLine]...)
		out = append(out, block...)
		out = append(out, lines[layout.keyEnd:]...)
		return ompJoinLines(out), nil
	}
	lines = dshInsertLines(lines, layout.keyEnd, block...)
	return ompJoinLines(lines), nil
}

// ompLocateProvider finds providers.silphium and the layout to use for it.
// When silphium is absent, keyEnd is where a new provider block is inserted
// (the end of the providers section content).
func ompLocateProvider(lines []string, start, end int) (ompProviderLayout, bool, error) {
	layout := ompProviderLayout{providerIndent: 2, fieldIndent: 4, step: 2}

	first := -1
	for j := start + 1; j < end; j++ {
		if dshIsIgnorable(lines[j]) {
			continue
		}
		first = j
		break
	}
	if first >= 0 {
		ind := dshLineIndent(lines[first])
		if ind == 0 {
			return layout, false, fmt.Errorf("expected mapping under providers")
		}
		layout.providerIndent = ind
		layout.fieldIndent = ind + 2
		layout.step = 2
		blockEnd := ompProviderBlockEnd(lines, first, end, ind)
		for j := first + 1; j < blockEnd; j++ {
			if dshIsIgnorable(lines[j]) {
				continue
			}
			fInd := dshLineIndent(lines[j])
			if fInd > ind {
				if fInd-ind > 0 && fInd-ind <= 8 {
					layout.step = fInd - ind
				}
				layout.fieldIndent = ind + layout.step
			}
			break
		}
	}

	for j := start + 1; j < end; j++ {
		if dshIsIgnorable(lines[j]) {
			continue
		}
		if dshLineIndent(lines[j]) != layout.providerIndent {
			continue
		}
		if _, _, ok := dshSeqStart(lines[j]); ok {
			continue
		}
		indent, key, _, parsed := yamlParseLine(lines[j])
		if !parsed || indent != layout.providerIndent || key != ompProviderID {
			continue
		}
		blockEnd := ompProviderBlockEnd(lines, j, end, layout.providerIndent)
		trimmed := ompTrimBlockEnd(lines, j+1, blockEnd)
		layout.keyLine = j
		layout.keyEnd = trimmed
		return layout, true, nil
	}
	contentEnd := ompTrimBlockEnd(lines, start+1, end)
	layout.keyEnd = contentEnd
	return layout, false, nil
}

func ompProviderBlockEnd(lines []string, start, limit, providerIndent int) int {
	for j := start + 1; j < limit; j++ {
		if dshIsIgnorable(lines[j]) {
			continue
		}
		if dshLineIndent(lines[j]) <= providerIndent {
			return j
		}
	}
	return limit
}

// ompTrimBlockEnd moves end back over trailing blank/comment lines so
// comments belonging to the next section are not swallowed.
func ompTrimBlockEnd(lines []string, start, end int) int {
	for end > start && dshIsIgnorable(lines[end-1]) {
		end--
	}
	return end
}

func ompProviderBlock(providerIndent, fieldIndent, step int, baseURL, apiKey, model string) []string {
	dashIndent := fieldIndent + step
	itemFieldIndent := dashIndent + 2
	return []string{
		dshSpaces(providerIndent) + ompProviderID + ":",
		dshSpaces(fieldIndent) + "api: " + ompYAMLValue(ompAPI),
		dshSpaces(fieldIndent) + "apiKey: " + ompYAMLValue(apiKey),
		dshSpaces(fieldIndent) + "baseUrl: " + ompYAMLValue(baseURL),
		dshSpaces(fieldIndent) + "models:",
		dshSpaces(dashIndent) + "- id: " + ompYAMLValue(model),
		dshSpaces(itemFieldIndent) + "name: " + ompYAMLValue(model),
		dshSpaces(itemFieldIndent) + "reasoning: false",
	}
}

func ompFindTopSection(lines []string, name string) (start, end int, inline string, ok bool) {
	for i, line := range lines {
		if dshIsIgnorable(line) || dshLineIndent(line) != 0 {
			continue
		}
		indent, key, value, parsed := yamlParseLine(line)
		if !parsed || indent != 0 || key != name {
			continue
		}
		end = len(lines)
		for j := i + 1; j < len(lines); j++ {
			if dshIsIgnorable(lines[j]) {
				continue
			}
			if dshLineIndent(lines[j]) == 0 {
				end = j
				break
			}
		}
		return i, end, value, true
	}
	return 0, 0, "", false
}

func validateOmpModelsYAML(lines []string, path string) error {
	anyTop := false
	for i, line := range lines {
		if dshIsIgnorable(line) {
			continue
		}
		if dshLineIndent(line) > 0 {
			if !anyTop {
				return fmt.Errorf("parse %s: line %d: expected a YAML mapping", path, i+1)
			}
			continue
		}
		if _, _, ok := dshSeqStart(line); ok {
			return fmt.Errorf("parse %s: line %d: expected a YAML mapping", path, i+1)
		}
		if _, _, _, ok := yamlParseLine(line); !ok {
			return fmt.Errorf("parse %s: line %d: expected a YAML mapping", path, i+1)
		}
		anyTop = true
	}
	return nil
}

func ompYAMLValue(v string) string {
	if v == "" {
		return "''"
	}
	if strings.ContainsAny(v, " \t\r\n'\"#{}[],&*!|>%@`") {
		return hermesYAMLQuote(v)
	}
	return v
}

func ompSplitLines(text string) []string {
	s := strings.TrimRight(text, "\r\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

func ompJoinLines(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}
