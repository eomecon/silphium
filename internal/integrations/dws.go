package integrations

import (
	"encoding/json"
	"regexp"
	"strings"
)

var (
	versionRe   = regexp.MustCompile(`v\d+\.\d+\.\d+`)
	loginURLRe  = regexp.MustCompile(`https://login\.dingtalk\.com/\S+`)
	loginCodeRe = regexp.MustCompile(`授权码[:：]\s*([A-Za-z0-9-]+)`)
)

// parseVersion extracts the first vX.Y.Z from `dws --version` output.
func parseVersion(out string) string {
	return versionRe.FindString(out)
}

// parseLoginURL extracts the DingTalk authorization link from one output line.
func parseLoginURL(line string) string {
	u := loginURLRe.FindString(line)
	return strings.TrimRight(u, ".,;)]}，。；）")
}

// parseLoginCode extracts the device-flow authorization code when dws prints one.
func parseLoginCode(line string) string {
	m := loginCodeRe.FindStringSubmatch(line)
	if len(m) < 2 {
		return ""
	}
	return m[1]
}

// authStatus is the parsed result of `dws auth status --readonly --format json`.
type authStatus struct {
	LoggedIn bool
	Message  string
	Account  Account
}

// parseAuthStatus parses `dws auth status` JSON. The exact shape for a logged-in
// account was not verified with a real login when this was written (2027-01-01),
// so account fields are looked up by candidate keys across the whole document.
func parseAuthStatus(out string) authStatus {
	var st authStatus
	var root any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &root); err != nil {
		return st
	}
	m, ok := root.(map[string]any)
	if !ok {
		return st
	}
	if b, ok := m["authenticated"].(bool); ok {
		st.LoggedIn = b
	} else if b, ok := m["token_valid"].(bool); ok {
		st.LoggedIn = b
	}
	if msg, ok := m["message"].(string); ok {
		st.Message = strings.TrimSpace(msg)
	}
	if !st.LoggedIn {
		return st
	}
	st.Message = ""
	st.Account = Account{
		Name:           lookupString(root, "nick", "nickName", "nickname", "displayName", "name", "userName"),
		Corp:           lookupString(root, "corpName", "corp_name", "corp", "orgName", "companyName"),
		OpenDingTalkID: lookupString(root, "openDingTalkId", "open_dingtalk_id", "openDingTalkID", "openId"),
		UserID:         lookupString(root, "userId", "user_id", "staffId"),
	}
	return st
}

// lookupString walks decoded JSON breadth-first and returns the first non-empty
// string stored under one of keys (tried in order at each map).
func lookupString(v any, keys ...string) string {
	queue := []any{v}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		switch t := cur.(type) {
		case map[string]any:
			for _, k := range keys {
				if s, ok := t[k].(string); ok && strings.TrimSpace(s) != "" {
					return strings.TrimSpace(s)
				}
			}
			for _, child := range t {
				queue = append(queue, child)
			}
		case []any:
			queue = append(queue, t...)
		}
	}
	return ""
}

// lastNonEmptyLine returns the last trimmed non-empty line of s.
func lastNonEmptyLine(s string) string {
	lines := strings.Split(s, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if line := strings.TrimSpace(lines[i]); line != "" {
			return line
		}
	}
	return ""
}
