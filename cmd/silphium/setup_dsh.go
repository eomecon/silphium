package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	dshProviderRowID       = "llm-pi-ai-silphium"
	dshProviderID          = "silphium"
	dshProviderName        = "@deepseek-ai/dsh-llm-pi-ai/provider"
	dshProviderDisplayName = "Silphium Gateway"
	dshDefaultModelRowID   = "agent-default-model"
	dshDefaultModelName    = "@deepseek-ai/dsh-agent-default-model"
	dshTokenEnv            = "SILPHIUM_GATEWAY_KEY"
	dshAPIKeyPlaceholder   = "sk-silphium"
	dshAPI                 = "openai-completions"
)

type dshYAMLField struct {
	key   string
	value string
}

// configureDsh points the deployment-level dsh home patch at the gateway and
// makes sure the credential ref it uses has a non-empty value. Profile patches
// are intentionally left untouched.
func configureDsh(home, gwURL, token string) (updated, skipped string, err error) {
	dshHome := resolveDshHome(home)
	profilesDir := filepath.Join(dshHome, "profiles")
	if info, statErr := os.Stat(profilesDir); statErr != nil || !info.IsDir() {
		return "", "dsh: no " + profilesDir, nil
	}

	model := setupModelName()
	if strings.ContainsAny(model, "\r\n") {
		return "", "", fmt.Errorf("dsh: invalid model name")
	}
	if strings.ContainsAny(token, "\r\n") {
		return "", "", fmt.Errorf("dsh: invalid gateway token")
	}

	baseURL := strings.TrimRight(gwURL, "/") + "/v1"
	patchPath := filepath.Join(dshHome, "cordis.patch.yml")
	patchLines, err := readDshPatch(patchPath)
	if err != nil {
		return "", "", err
	}
	patchLines, err = editDshPatch(patchLines, baseURL, model)
	if err != nil {
		return "", "", fmt.Errorf("%s: %w", patchPath, err)
	}

	credsPath := filepath.Join(dshHome, ".credentials.yaml")
	credsData, writeCreds, err := buildDshCredentials(credsPath, token)
	if err != nil {
		return "", "", err
	}
	if writeCreds {
		if err := os.WriteFile(credsPath, credsData, 0600); err != nil {
			return "", "", err
		}
	}
	if err := os.Chmod(credsPath, 0600); err != nil {
		return "", "", err
	}

	patchData := []byte(strings.Join(patchLines, "\n") + "\n")
	if err := os.WriteFile(patchPath, patchData, 0644); err != nil {
		return "", "", err
	}
	return fmt.Sprintf("dsh: provider %s -> %s (model %s)", dshProviderID, baseURL, model), "", nil
}

func resolveDshHome(home string) string {
	p := strings.TrimSpace(os.Getenv("DSH_HOME"))
	if p == "" {
		p = filepath.Join(home, ".dsh")
	} else if p == "~" {
		p = home
	} else if strings.HasPrefix(p, "~/") {
		p = filepath.Join(home, p[2:])
	} else if strings.HasPrefix(p, `~\`) {
		p = filepath.Join(home, p[2:])
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return filepath.Clean(p)
}

func dshYAMLQuote(v string) string {
	return hermesYAMLQuote(v)
}

func dshCredentialValue(raw string) string {
	v := strings.TrimSpace(raw)
	switch v {
	case "", "~", "null", "Null", "NULL":
		return ""
	}
	return strings.TrimSpace(yamlUnquote(v))
}

func dshSpaces(n int) string {
	return strings.Repeat(" ", n)
}

func dshIsIgnorable(line string) bool {
	t := strings.TrimSpace(line)
	return t == "" || strings.HasPrefix(t, "#")
}

func dshLineIndent(line string) int {
	return len(line) - len(strings.TrimLeft(line, " "))
}

func dshSeqStart(line string) (indent int, content string, ok bool) {
	trimmed := strings.TrimLeft(line, " ")
	if !strings.HasPrefix(trimmed, "-") {
		return 0, "", false
	}
	rest := trimmed[1:]
	if rest != "" && rest[0] != ' ' && rest[0] != '\t' {
		return 0, "", false
	}
	return len(line) - len(trimmed), strings.TrimSpace(rest), true
}

func dshBlockEnd(lines []string, start, indent, limit int) int {
	if limit > len(lines) {
		limit = len(lines)
	}
	for j := start + 1; j < limit; j++ {
		if dshIsIgnorable(lines[j]) {
			continue
		}
		if dshLineIndent(lines[j]) <= indent {
			return j
		}
	}
	return limit
}

func dshTrimBlockEnd(lines []string, start, end int) int {
	for end > start+1 && dshIsIgnorable(lines[end-1]) {
		end--
	}
	return end
}

func dshItemFieldIndent(lines []string, start, end int, line, content string, itemIndent int) int {
	if content != "" {
		dash := strings.IndexByte(line, '-')
		rest := line[dash+1:]
		trimmed := strings.TrimLeft(rest, " \t")
		return dash + 1 + len(rest) - len(trimmed)
	}
	for j := start + 1; j < end && j < len(lines); j++ {
		if dshIsIgnorable(lines[j]) {
			continue
		}
		return dshLineIndent(lines[j])
	}
	return itemIndent + 2
}

func dshItemField(lines []string, start, end, fieldIndent int, name string) (int, string, bool) {
	if start >= len(lines) {
		return 0, "", false
	}
	_, first, ok := dshSeqStart(lines[start])
	if !ok {
		return 0, "", false
	}
	if first != "" {
		if _, key, value, parsed := yamlParseLine(first); parsed && key == name {
			return start, value, true
		}
	}
	for j := start + 1; j < end && j < len(lines); j++ {
		if dshIsIgnorable(lines[j]) {
			continue
		}
		indent, key, value, parsed := yamlParseLine(lines[j])
		if !parsed || indent != fieldIndent || key != name {
			continue
		}
		return j, value, true
	}
	return 0, "", false
}

func findDshPatchRow(lines []string, id string, topLevel bool) (start, end, fieldIndent int, ok bool) {
	for i := 0; i < len(lines); i++ {
		indent, content, isItem := dshSeqStart(lines[i])
		if !isItem {
			continue
		}
		if topLevel {
			if indent != 0 {
				continue
			}
		} else if indent == 0 {
			continue
		}
		blockEnd := dshBlockEnd(lines, i, indent, len(lines))
		contentEnd := dshTrimBlockEnd(lines, i, blockEnd)
		fieldIndent := dshItemFieldIndent(lines, i, contentEnd, lines[i], content, indent)
		if _, value, found := dshItemField(lines, i, contentEnd, fieldIndent, "id"); found && value == id {
			return i, contentEnd, fieldIndent, true
		}
	}
	return 0, 0, 0, false
}

func dshIsEmptyArrayLine(trimmed string) bool {
	code := strings.TrimSpace(yamlStripComment(trimmed))
	return strings.Join(strings.Fields(code), "") == "[]"
}

func dshEmptyArrayIndex(lines []string) int {
	for i, line := range lines {
		if dshIsIgnorable(line) {
			continue
		}
		if dshIsEmptyArrayLine(strings.TrimSpace(line)) {
			return i
		}
		return -1
	}
	return -1
}

func validateDshPatch(lines []string, path string) error {
	seenContent := false
	seenEmptyArray := false
	for i, line := range lines {
		if dshIsIgnorable(line) {
			continue
		}
		trimmed := strings.TrimSpace(line)
		if dshLineIndent(line) == 0 && dshIsEmptyArrayLine(trimmed) {
			if seenContent {
				return fmt.Errorf("parse %s: line %d: expected top-level YAML array", path, i+1)
			}
			seenContent = true
			seenEmptyArray = true
			continue
		}
		if seenEmptyArray {
			return fmt.Errorf("parse %s: line %d: expected top-level YAML array", path, i+1)
		}
		if dshLineIndent(line) != 0 {
			if !seenContent {
				return fmt.Errorf("parse %s: line %d: expected top-level YAML array", path, i+1)
			}
			continue
		}
		if indent, _, ok := dshSeqStart(line); !ok || indent != 0 {
			return fmt.Errorf("parse %s: line %d: expected top-level YAML array", path, i+1)
		}
		seenContent = true
	}
	return nil
}

func dshSplitLines(data []byte) []string {
	if len(data) == 0 {
		return nil
	}
	s := strings.TrimSuffix(string(data), "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

func readDshPatch(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	lines := dshSplitLines(data)
	if err := validateDshPatch(lines, path); err != nil {
		return nil, err
	}
	return lines, nil
}

func dshInsertLines(lines []string, at int, add ...string) []string {
	if at < 0 {
		at = 0
	}
	if at > len(lines) {
		at = len(lines)
	}
	out := make([]string, 0, len(lines)+len(add))
	out = append(out, lines[:at]...)
	out = append(out, add...)
	out = append(out, lines[at:]...)
	return out
}

func appendDshPatchItem(lines []string, item []string) []string {
	if idx := dshEmptyArrayIndex(lines); idx >= 0 {
		out := make([]string, 0, len(lines)+len(item)-1)
		out = append(out, lines[:idx]...)
		out = append(out, item...)
		out = append(out, lines[idx+1:]...)
		return out
	}
	out := append([]string(nil), lines...)
	if len(out) > 0 && strings.TrimSpace(out[len(out)-1]) != "" {
		out = append(out, "")
	}
	return append(out, item...)
}

func dshBlockChildIndent(lines []string, start, end, fallback int) int {
	for j := start; j < end && j < len(lines); j++ {
		if dshIsIgnorable(lines[j]) {
			continue
		}
		return dshLineIndent(lines[j])
	}
	return fallback
}

func dshSetItemConfigFields(lines []string, start, end, fieldIndent int, fields []dshYAMLField) ([]string, error) {
	contentEnd := dshTrimBlockEnd(lines, start, end)
	cfgIdx, cfgValue, found := dshItemField(lines, start, contentEnd, fieldIndent, "config")
	if !found {
		add := []string{dshSpaces(fieldIndent) + "config:"}
		for _, f := range fields {
			add = append(add, dshSpaces(fieldIndent+2)+f.key+": "+f.value)
		}
		return dshInsertLines(lines, contentEnd, add...), nil
	}
	if cfgValue != "" {
		return nil, fmt.Errorf("inline config is not supported")
	}

	cfgEnd := dshBlockEnd(lines, cfgIdx, fieldIndent, contentEnd)
	cfgIndent := dshBlockChildIndent(lines, cfgIdx+1, cfgEnd, fieldIndent+2)
	replacements := map[int]string{}
	var appended []string
	for _, f := range fields {
		matched := false
		for j := cfgIdx + 1; j < cfgEnd; j++ {
			if dshIsIgnorable(lines[j]) {
				continue
			}
			indent, key, _, ok := yamlParseLine(lines[j])
			if !ok || indent != cfgIndent || key != f.key {
				continue
			}
			replacements[j] = dshSpaces(cfgIndent) + f.key + ": " + f.value
			matched = true
			break
		}
		if !matched {
			appended = append(appended, dshSpaces(cfgIndent)+f.key+": "+f.value)
		}
	}
	for j, line := range replacements {
		lines[j] = line
	}
	if len(appended) > 0 {
		insertAt := cfgIdx + 1
		for j := cfgIdx + 1; j < cfgEnd; j++ {
			if !dshIsIgnorable(lines[j]) {
				insertAt = j + 1
			}
		}
		lines = dshInsertLines(lines, insertAt, appended...)
	}
	return lines, nil
}

func dshSetItemConfigModels(lines []string, start, end, fieldIndent int, model string) ([]string, error) {
	contentEnd := dshTrimBlockEnd(lines, start, end)
	cfgIdx, cfgValue, found := dshItemField(lines, start, contentEnd, fieldIndent, "config")
	if !found {
		return nil, fmt.Errorf("config block not found")
	}
	if cfgValue != "" {
		return nil, fmt.Errorf("inline config is not supported")
	}

	cfgEnd := dshBlockEnd(lines, cfgIdx, fieldIndent, contentEnd)
	cfgIndent := dshBlockChildIndent(lines, cfgIdx+1, cfgEnd, fieldIndent+2)
	modelsIdx := -1
	for j := cfgIdx + 1; j < cfgEnd; j++ {
		if dshIsIgnorable(lines[j]) {
			continue
		}
		indent, key, _, ok := yamlParseLine(lines[j])
		if ok && indent == cfgIndent && key == "models" {
			modelsIdx = j
			break
		}
	}

	modelLines := []string{
		dshSpaces(cfgIndent) + "models:",
		dshSpaces(cfgIndent+2) + "- id: " + dshYAMLQuote(model),
	}
	if modelsIdx >= 0 {
		modelsEnd := dshBlockEnd(lines, modelsIdx, cfgIndent, cfgEnd)
		replaceEnd := modelsIdx + 1
		for j := modelsIdx + 1; j < modelsEnd; j++ {
			if !dshIsIgnorable(lines[j]) {
				replaceEnd = j + 1
			}
		}
		out := make([]string, 0, len(lines)-(replaceEnd-modelsIdx)+len(modelLines))
		out = append(out, lines[:modelsIdx]...)
		out = append(out, modelLines...)
		out = append(out, lines[replaceEnd:]...)
		return out, nil
	}

	insertAt := cfgIdx + 1
	for j := cfgIdx + 1; j < cfgEnd; j++ {
		if !dshIsIgnorable(lines[j]) {
			insertAt = j + 1
		}
	}
	return dshInsertLines(lines, insertAt, modelLines...), nil
}

func dshProviderInsertLines(baseURL, model string) []string {
	return []string{
		"- insert:",
		"    - id: " + dshYAMLQuote(dshProviderRowID),
		"      name: " + dshYAMLQuote(dshProviderName),
		"      config:",
		"        provider: " + dshYAMLQuote(dshProviderID),
		"        displayName: " + dshYAMLQuote(dshProviderDisplayName),
		"        apiKeyEnv: " + dshYAMLQuote(dshTokenEnv),
		"        api: " + dshYAMLQuote(dshAPI),
		"        baseURL: " + dshYAMLQuote(baseURL),
		"        models:",
		"          - id: " + dshYAMLQuote(model),
	}
}

func dshDefaultModelOverrideLines(model string) []string {
	return []string{
		"- id: " + dshYAMLQuote(dshDefaultModelRowID),
		"  name: " + dshYAMLQuote(dshDefaultModelName),
		"  config:",
		"    provider: " + dshYAMLQuote(dshProviderID),
		"    model: " + dshYAMLQuote(model),
	}
}

func editDshPatch(lines []string, baseURL, model string) ([]string, error) {
	providerFields := []dshYAMLField{
		{"provider", dshYAMLQuote(dshProviderID)},
		{"displayName", dshYAMLQuote(dshProviderDisplayName)},
		{"apiKeyEnv", dshYAMLQuote(dshTokenEnv)},
		{"api", dshYAMLQuote(dshAPI)},
		{"baseURL", dshYAMLQuote(baseURL)},
	}
	if start, end, fieldIndent, ok := findDshPatchRow(lines, dshProviderRowID, false); ok {
		var err error
		lines, err = dshSetItemConfigFields(lines, start, end, fieldIndent, providerFields)
		if err != nil {
			return nil, err
		}
		start, end, fieldIndent, ok = findDshPatchRow(lines, dshProviderRowID, false)
		if !ok {
			return nil, fmt.Errorf("provider row %s disappeared", dshProviderRowID)
		}
		lines, err = dshSetItemConfigModels(lines, start, end, fieldIndent, model)
		if err != nil {
			return nil, err
		}
	} else {
		lines = appendDshPatchItem(lines, dshProviderInsertLines(baseURL, model))
	}

	defaultFields := []dshYAMLField{
		{"provider", dshYAMLQuote(dshProviderID)},
		{"model", dshYAMLQuote(model)},
	}
	if start, end, fieldIndent, ok := findDshPatchRow(lines, dshDefaultModelRowID, true); ok {
		var err error
		lines, err = dshSetItemConfigFields(lines, start, end, fieldIndent, defaultFields)
		if err != nil {
			return nil, err
		}
	} else {
		lines = appendDshPatchItem(lines, dshDefaultModelOverrideLines(model))
	}
	return lines, nil
}

func validateDshCredentials(lines []string, path string) error {
	anyTop := false
	hasVersion := false
	seenKeys := map[string]bool{}
	for i, line := range lines {
		if dshIsIgnorable(line) {
			continue
		}
		indent := dshLineIndent(line)
		if indent > 0 {
			if !anyTop {
				return fmt.Errorf("parse %s: line %d: expected a YAML mapping", path, i+1)
			}
			continue
		}
		_, key, value, ok := yamlParseLine(line)
		if !ok {
			return fmt.Errorf("parse %s: line %d: expected a YAML mapping", path, i+1)
		}
		anyTop = true
		if seenKeys[key] {
			return fmt.Errorf("parse %s: line %d: duplicate key %q", path, i+1, key)
		}
		seenKeys[key] = true
		switch key {
		case "version":
			if value != "1" {
				return fmt.Errorf("parse %s: line %d: unsupported credentials version %q", path, i+1, value)
			}
			hasVersion = true
		case "refs":
			if value != "" && value != "{}" {
				return fmt.Errorf("parse %s: line %d: inline refs is not supported", path, i+1)
			}
		}
	}
	if !anyTop || !hasVersion {
		return fmt.Errorf("parse %s: missing version: 1", path)
	}
	return nil
}

func dshFindTopLevelKey(lines []string, name string) (int, string, bool) {
	for i, line := range lines {
		if dshIsIgnorable(line) || dshLineIndent(line) != 0 {
			continue
		}
		indent, key, value, ok := yamlParseLine(line)
		if ok && indent == 0 && key == name {
			return i, value, true
		}
	}
	return 0, "", false
}

func dshTopLevelSectionEnd(lines []string, start int) int {
	for j := start + 1; j < len(lines); j++ {
		if dshIsIgnorable(lines[j]) {
			continue
		}
		if dshLineIndent(lines[j]) == 0 {
			return j
		}
	}
	return len(lines)
}

func buildDshCredentials(path, token string) ([]byte, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			return nil, false, err
		}
		desired := token
		if desired == "" {
			desired = dshAPIKeyPlaceholder
		}
		lines := []string{
			"version: 1",
			"",
			"refs:",
			"  " + dshTokenEnv + ": " + dshYAMLQuote(desired),
		}
		return []byte(strings.Join(lines, "\n") + "\n"), true, nil
	}

	lines := dshSplitLines(data)
	if err := validateDshCredentials(lines, path); err != nil {
		return nil, false, err
	}

	refsIdx, refsValue, refsOK := dshFindTopLevelKey(lines, "refs")
	existingValue := ""
	refLineIdx := -1
	refIndent := 2
	if refsOK {
		refsEnd := dshTopLevelSectionEnd(lines, refsIdx)
		refIndent = dshBlockChildIndent(lines, refsIdx+1, refsEnd, 2)
		for j := refsIdx + 1; j < refsEnd; j++ {
			if dshIsIgnorable(lines[j]) {
				continue
			}
			indent, key, value, ok := yamlParseLine(lines[j])
			if ok && indent == refIndent && key == dshTokenEnv {
				refLineIdx = j
				existingValue = value
				break
			}
		}
	}

	existing := dshCredentialValue(existingValue)
	desired := token
	if desired == "" {
		if existing != "" {
			desired = existing
		} else {
			desired = dshAPIKeyPlaceholder
		}
	}

	changed := false
	if refsOK && refsValue == "{}" {
		if pos := strings.Index(lines[refsIdx], "{}"); pos >= 0 {
			lines[refsIdx] = strings.TrimRight(lines[refsIdx][:pos], " ") + lines[refsIdx][pos+2:]
		}
		refLine := dshSpaces(refIndent) + dshTokenEnv + ": " + dshYAMLQuote(desired)
		lines = dshInsertLines(lines, refsIdx+1, refLine)
		changed = true
	} else if refLineIdx >= 0 {
		if existing != desired || existing == "" {
			indent := dshLineIndent(lines[refLineIdx])
			lines[refLineIdx] = dshSpaces(indent) + dshTokenEnv + ": " + dshYAMLQuote(desired)
			changed = true
		}
	} else if refsOK {
		refsEnd := dshTopLevelSectionEnd(lines, refsIdx)
		insertAt := refsIdx + 1
		for j := refsIdx + 1; j < refsEnd; j++ {
			if !dshIsIgnorable(lines[j]) {
				insertAt = j + 1
			}
		}
		refLine := dshSpaces(refIndent) + dshTokenEnv + ": " + dshYAMLQuote(desired)
		lines = dshInsertLines(lines, insertAt, refLine)
		changed = true
	} else {
		if len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) != "" {
			lines = append(lines, "")
		}
		lines = append(lines, "refs:", "  "+dshTokenEnv+": "+dshYAMLQuote(desired))
		changed = true
	}

	if !changed {
		return nil, false, nil
	}
	return []byte(strings.Join(lines, "\n") + "\n"), true, nil
}
