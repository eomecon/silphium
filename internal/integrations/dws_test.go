package integrations

import "testing"

func TestParseVersion(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"dws version v1.0.74 (c1fff15d, 2026-12-23T11:02:11Z)\n版本检查: 当前 v1.0.74，无可用更新", "v1.0.74"},
		{"dws version dev", ""},
		{"", ""},
	}
	for _, tc := range cases {
		if got := parseVersion(tc.in); got != tc.want {
			t.Errorf("parseVersion(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestParseLoginURLAndCode(t *testing.T) {
	line := "  https://login.dingtalk.com/oauth2/auth?caller=dws&client_id=dingmbw5n9ktkkbbjv3g&redirect_uri=http%3A%2F%2F127.0.0.1%3A53451%2Fcallback&response_type=code&scope=openid+corpid"
	want := "https://login.dingtalk.com/oauth2/auth?caller=dws&client_id=dingmbw5n9ktkkbbjv3g&redirect_uri=http%3A%2F%2F127.0.0.1%3A53451%2Fcallback&response_type=code&scope=openid+corpid"
	if got := parseLoginURL(line); got != want {
		t.Errorf("parseLoginURL = %q, want %q", got, want)
	}
	if got := parseLoginURL("请在浏览器中完成扫码授权。"); got != "" {
		t.Errorf("parseLoginURL(non-url) = %q, want empty", got)
	}
	if got := parseLoginCode("  授权码: CTWD-CQJH"); got != "CTWD-CQJH" {
		t.Errorf("parseLoginCode = %q, want CTWD-CQJH", got)
	}
	if got := parseLoginCode("  授权码将在 900 秒后过期。"); got != "" {
		t.Errorf("parseLoginCode(expiry line) = %q, want empty", got)
	}
}

func TestParseAuthStatus(t *testing.T) {
	loggedOut := `{
  "version_check": {"current": "v1.0.74", "latest": "1.0.74", "status": "up_to_date"},
  "success": true,
  "authenticated": false,
  "message": "未登录"
}`
	st := parseAuthStatus(loggedOut)
	if st.LoggedIn || st.Message != "未登录" {
		t.Errorf("logged out: got %+v", st)
	}

	loggedIn := `{
  "success": true,
  "authenticated": true,
  "message": "已登录",
  "profile": {
    "nick": "张小明",
    "corpName": "某某科技",
    "openDingTalkId": "open-1",
    "userId": "u-1"
  }
}`
	st = parseAuthStatus(loggedIn)
	if !st.LoggedIn || st.Message != "" {
		t.Errorf("logged in: got %+v", st)
	}
	if st.Account.Name != "张小明" || st.Account.Corp != "某某科技" || st.Account.OpenDingTalkID != "open-1" || st.Account.UserID != "u-1" {
		t.Errorf("account: got %+v", st.Account)
	}

	realShape := `{
  "success": true,
  "authenticated": true,
  "token_valid": true,
  "corp_id": "dingc0e5911c3f6783b5ee0f45d8e4f7c288",
  "corp_name": "重庆悦派对信息科技有限公司",
  "user_id": "21453708251050372",
  "user_name": "胡毅"
}`
	st = parseAuthStatus(realShape)
	if !st.LoggedIn || st.Account.Name != "胡毅" || st.Account.Corp != "重庆悦派对信息科技有限公司" || st.Account.UserID != "21453708251050372" {
		t.Errorf("real v1.0.74 shape: got %+v", st.Account)
	}

	if st := parseAuthStatus("not json"); st.LoggedIn {
		t.Errorf("garbage input must parse as logged out")
	}
	if st := parseAuthStatus(`{"authenticated":"yes"}`); st.LoggedIn {
		t.Errorf("non-bool authenticated must parse as logged out")
	}
}

func TestLastNonEmptyLine(t *testing.T) {
	if got := lastNonEmptyLine("a\n\n  b  \n"); got != "b" {
		t.Errorf("got %q, want b", got)
	}
	if got := lastNonEmptyLine("  \n"); got != "" {
		t.Errorf("got %q, want empty", got)
	}
}

func TestNpmFailureLine(t *testing.T) {
	realOutput := `npm ERR! code EACCES
npm ERR! syscall mkdir
npm ERR! path /usr/local/lib/node_modules/dingtalk-workspace-cli
npm ERR! errno -13
npm ERR! Error: EACCES: permission denied, mkdir '/usr/local/lib/node_modules/dingtalk-workspace-cli'
npm ERR! A complete log of this run can be found in:
npm ERR!     /data/home/kube/.npm/_logs/2027-01-01T12_21_05_353Z-debug-0.log`
	if got := npmFailureLine(realOutput); got != "Error: EACCES: permission denied, mkdir '/usr/local/lib/node_modules/dingtalk-workspace-cli'" {
		t.Errorf("real npm output: got %q", got)
	}
	if got := npmFailureLine("npm error code ENOENT\nnpm error errno -2\n"); got != "code ENOENT" {
		t.Errorf("npm v10 code line: got %q", got)
	}
	if got := npmFailureLine("plain failure\n"); got != "plain failure" {
		t.Errorf("fallback: got %q", got)
	}
	if got := npmFailureLine("  \n"); got != "" {
		t.Errorf("empty: got %q", got)
	}
}
