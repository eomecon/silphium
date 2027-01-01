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

// parseAuthStatus parses `dws auth status` JSON. A real logged-in response from
// dws v1.0.74 (2027-01-01) carries authenticated / token_valid / corp_id /
// corp_name / user_id / user_name; account fields are still looked up by
// candidate keys across the whole document for version tolerance.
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
	// Real dws v1.0.74 shape: corp_name, user_id, user_name (snake_case);
	// camelCase keys below cover other versions / the get-self document.
	st.Account = Account{
		Name:           lookupString(root, "user_name", "userName", "nick", "nickName", "nickname", "displayName", "name"),
		Corp:           lookupString(root, "corp_name", "corpName", "corp", "orgName", "companyName"),
		OpenDingTalkID: lookupString(root, "openDingTalkId", "open_dingtalk_id", "openDingTalkID", "openId"),
		UserID:         lookupString(root, "user_id", "userId", "staffId"),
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

// npmFailureLine picks the reason out of a failed npm output. npm's last line
// is usually just the path of its debug log ("npm ERR! /home/.../_logs/....log");
// the cause is on the "Error: ..." line, or failing that the "code ..." line.
// The leading "npm ERR! / npm error" marker is dropped for readability.
func npmFailureLine(out string) string {
	var codeMsg, errMsg, last string
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		last = line
		body := line
		for _, prefix := range []string{"npm ERR!", "npm error"} {
			if strings.HasPrefix(body, prefix) {
				body = strings.TrimSpace(strings.TrimPrefix(body, prefix))
				break
			}
		}
		if codeMsg == "" && strings.HasPrefix(body, "code ") {
			codeMsg = body
		}
		if errMsg == "" && strings.HasPrefix(body, "Error:") {
			errMsg = body
		}
	}
	if errMsg != "" {
		return errMsg
	}
	if codeMsg != "" {
		return codeMsg
	}
	return last
}
