package integrations

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeScript(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func noLookPath(string) (string, error) { return "", exec.ErrNotFound }

func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("超时未满足：%s", what)
}

// fakeDWSBody returns a fake dws script body. loginBody is the part that runs
// for `dws auth login` after the authorization link has been printed.
func fakeDWSBody(stateFile, loginBody string) string {
	return `
if [ "$1" = "--version" ]; then
  echo "dws version v9.9.9 (fake, 2027-01-01T00:00:00Z)"
  exit 0
fi
if [ "$1" = "auth" ] && [ "$2" = "status" ]; then
  if [ -f "` + stateFile + `" ]; then
    echo '{"success":true,"authenticated":true,"nick":"张小明","corpName":"某某科技","openDingTalkId":"open-1","userId":"u-1"}'
  else
    echo '{"success":true,"authenticated":false,"message":"未登录"}'
  fi
  exit 0
fi
if [ "$1" = "auth" ] && [ "$2" = "login" ]; then
  echo x >> "` + stateFile + `.login_count"
  echo "" >&2
  echo "请在浏览器中完成扫码授权。" >&2
  echo "  https://login.dingtalk.com/oauth2/auth?caller=dws&redirect_uri=http%3A%2F%2F127.0.0.1%3A53451%2Fcallback&response_type=code" >&2
  echo "⏳ 等待授权中..." >&2
  ` + loginBody + `
fi
exit 1
`
}

func writeFakeDWS(t *testing.T, stateFile, loginBody string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "dws")
	writeScript(t, p, fakeDWSBody(stateFile, loginBody))
	return p
}

func countLines(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	n := 0
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if strings.TrimSpace(line) != "" {
			n++
		}
	}
	return n
}

func TestGetNotInstalledAndErrors(t *testing.T) {
	dir := t.TempDir()
	s := NewService(Options{
		DWSBin:     filepath.Join(dir, "missing-dws"),
		NpmBin:     filepath.Join(dir, "missing-npm"),
		LookPath:   noLookPath,
		SearchDirs: []string{},
	})
	defer s.Stop()
	ctx := context.Background()

	item, err := s.Get(ctx, DingTalkID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if item.Installed || item.LoggedIn {
		t.Fatalf("expected not installed / not logged in, got %+v", item)
	}
	if item.DWSPath != "" || item.Version != "" || item.NpmPath != "" || item.AuthMessage != "" {
		t.Errorf("unexpected probe fields: %+v", item)
	}
	if item.Install.State != JobIdle || item.Login.State != LoginIdle {
		t.Errorf("expected idle jobs, got install=%q login=%q", item.Install.State, item.Login.State)
	}
	if item.Name != "钉钉" || item.ID != DingTalkID {
		t.Errorf("unexpected identity: %+v", item)
	}
	if items := s.List(ctx); len(items) != 1 || items[0].ID != DingTalkID {
		t.Errorf("List = %+v", items)
	}

	for _, fn := range []func() error{
		func() error { _, err := s.Get(ctx, "unknown"); return err },
		func() error { _, err := s.StartInstall(ctx, "unknown"); return err },
		func() error { _, err := s.StartLogin(ctx, "unknown"); return err },
		func() error { _, err := s.CancelLogin(ctx, "unknown"); return err },
	} {
		if err := fn(); !errors.Is(err, ErrNotFound) {
			t.Errorf("unknown id: err = %v, want ErrNotFound", err)
		}
	}
	if _, err := s.StartLogin(ctx, DingTalkID); !errors.Is(err, ErrDWSMissing) {
		t.Errorf("StartLogin without dws: err = %v, want ErrDWSMissing", err)
	}
	if _, err := s.CancelLogin(ctx, DingTalkID); !errors.Is(err, ErrNoPendingLogin) {
		t.Errorf("CancelLogin without job: err = %v, want ErrNoPendingLogin", err)
	}
}

func TestInstallSuccessAndAlreadyInstalled(t *testing.T) {
	dir := t.TempDir()
	prefix := filepath.Join(dir, "global")
	binDir := filepath.Join(prefix, "bin")
	stateFile := filepath.Join(dir, "logged-in")
	srcDWS := writeFakeDWS(t, stateFile, "sleep 30; exit 1")
	npmCalls := filepath.Join(dir, "npm_calls.log")
	npm := filepath.Join(dir, "npm")
	writeScript(t, npm, `
if [ "$1" = "prefix" ]; then
  echo "`+prefix+`"
  exit 0
fi
echo x >> "`+npmCalls+`"
echo "added 9 packages in 1s"
mkdir -p "`+binDir+`"
cp "`+srcDWS+`" "`+binDir+`/dws"
chmod +x "`+binDir+`/dws"
exit 0
`)
	var readyPath string
	s := NewService(Options{
		DWSBin:     filepath.Join(dir, "dws"),
		NpmBin:     npm,
		LookPath:   noLookPath,
		SearchDirs: []string{},
		OnDWSReady: func(path string) { readyPath = path },
	})
	defer s.Stop()
	ctx := context.Background()

	item, err := s.StartInstall(ctx, DingTalkID)
	if err != nil {
		t.Fatalf("StartInstall: %v", err)
	}
	waitFor(t, 10*time.Second, "install finished", func() bool {
		it, err := s.Get(ctx, DingTalkID)
		return err == nil && it.Install.State != JobRunning
	})
	item, _ = s.Get(ctx, DingTalkID)
	if item.Install.State != JobSucceeded {
		t.Fatalf("install state = %q (%s), want succeeded", item.Install.State, item.Install.Message)
	}
	if !strings.Contains(item.Install.Output, "added 9 packages in 1s") {
		t.Errorf("install output = %q", item.Install.Output)
	}
	if !item.Installed || item.Version != "v9.9.9" || item.DWSPath != filepath.Join(binDir, "dws") {
		t.Errorf("probe after install: %+v", item)
	}
	if item.LoggedIn || item.AuthMessage != "未登录" {
		t.Errorf("auth after install: logged_in=%v message=%q", item.LoggedIn, item.AuthMessage)
	}
	if item.NpmPath != npm {
		t.Errorf("npm_path = %q, want %q", item.NpmPath, npm)
	}
	if readyPath != filepath.Join(binDir, "dws") {
		t.Errorf("OnDWSReady path = %q", readyPath)
	}

	// Already installed: StartInstall must not run npm again.
	if _, err := s.StartInstall(ctx, DingTalkID); err != nil {
		t.Fatalf("second StartInstall: %v", err)
	}
	if n := countLines(npmCalls); n != 1 {
		t.Errorf("npm install ran %d times, want 1", n)
	}
}

func TestInstallNpmFailure(t *testing.T) {
	dir := t.TempDir()
	npm := filepath.Join(dir, "npm")
	writeScript(t, npm, `echo "npm ERR! code EACCES" >&2
echo "npm ERR! errno -13" >&2
exit 1
`)
	s := NewService(Options{
		DWSBin:     filepath.Join(dir, "dws"),
		NpmBin:     npm,
		LookPath:   noLookPath,
		SearchDirs: []string{},
	})
	defer s.Stop()
	ctx := context.Background()

	if _, err := s.StartInstall(ctx, DingTalkID); err != nil {
		t.Fatalf("StartInstall: %v", err)
	}
	waitFor(t, 10*time.Second, "install failed", func() bool {
		it, err := s.Get(ctx, DingTalkID)
		return err == nil && it.Install.State != JobRunning
	})
	item, _ := s.Get(ctx, DingTalkID)
	if item.Install.State != JobFailed {
		t.Fatalf("state = %q, want failed", item.Install.State)
	}
	if !strings.Contains(item.Install.Message, "npm ERR!") {
		t.Errorf("message = %q, want npm last output line", item.Install.Message)
	}
	if !strings.Contains(item.Install.Output, "npm ERR! code EACCES") {
		t.Errorf("output = %q", item.Install.Output)
	}
	if item.Installed {
		t.Errorf("installed must stay false")
	}
}

func TestInstallWithoutNpm(t *testing.T) {
	dir := t.TempDir()
	s := NewService(Options{
		DWSBin:     filepath.Join(dir, "dws"),
		NpmBin:     filepath.Join(dir, "missing-npm"),
		LookPath:   noLookPath,
		SearchDirs: []string{},
	})
	defer s.Stop()
	item, err := s.StartInstall(context.Background(), DingTalkID)
	if err != nil {
		t.Fatalf("StartInstall: %v", err)
	}
	if item.Install.State != JobFailed || item.Install.Message != msgNoNpm {
		t.Errorf("install = %+v, want failed with %q", item.Install, msgNoNpm)
	}
}

func TestLoginAuthorized(t *testing.T) {
	dir := t.TempDir()
	stateFile := filepath.Join(dir, "logged-in")
	dws := writeFakeDWS(t, stateFile, `sleep 0.2
echo ok > "`+stateFile+`"
echo "登录成功"
exit 0
`)
	var authorized int
	s := NewService(Options{
		DWSBin:       dws,
		NpmBin:       filepath.Join(dir, "missing-npm"),
		LookPath:     noLookPath,
		SearchDirs:   []string{},
		OnAuthorized: func() { authorized++ },
	})
	defer s.Stop()
	ctx := context.Background()

	item, err := s.Get(ctx, DingTalkID)
	if err != nil || !item.Installed || item.LoggedIn {
		t.Fatalf("initial: %+v err=%v", item, err)
	}
	if _, err := s.StartLogin(ctx, DingTalkID); err != nil {
		t.Fatalf("StartLogin: %v", err)
	}
	sawURL := false
	waitFor(t, 10*time.Second, "login authorized", func() bool {
		it, err := s.Get(ctx, DingTalkID)
		if err != nil {
			return false
		}
		if it.Login.URL != "" {
			sawURL = true
		}
		return it.Login.State != LoginStarting && it.Login.State != LoginWaiting
	})
	item, _ = s.Get(ctx, DingTalkID)
	if !sawURL {
		t.Errorf("login link was never reported")
	}
	if item.Login.State != LoginAuthorized {
		t.Fatalf("login state = %q (%s), want authorized", item.Login.State, item.Login.Message)
	}
	if !strings.Contains(item.Login.URL, "login.dingtalk.com/oauth2/auth") {
		t.Errorf("login url = %q", item.Login.URL)
	}
	if !item.LoggedIn || item.Account.Name != "张小明" || item.Account.Corp != "某某科技" || item.Account.OpenDingTalkID != "open-1" || item.Account.UserID != "u-1" {
		t.Errorf("account after login: %+v", item.Account)
	}
	if authorized != 1 {
		t.Errorf("OnAuthorized called %d times, want 1", authorized)
	}
	countFile := stateFile + ".login_count"
	if n := countLines(countFile); n != 1 {
		t.Errorf("dws auth login ran %d times, want 1", n)
	}
	// Already logged in: StartLogin is a no-op.
	if _, err := s.StartLogin(ctx, DingTalkID); err != nil {
		t.Fatalf("StartLogin while logged in: %v", err)
	}
	if n := countLines(countFile); n != 1 {
		t.Errorf("StartLogin while logged in spawned dws (%d runs)", n)
	}
}

func TestLoginWaitingThenCancel(t *testing.T) {
	dir := t.TempDir()
	stateFile := filepath.Join(dir, "logged-in")
	dws := writeFakeDWS(t, stateFile, "sleep 30\nexit 1")
	s := NewService(Options{
		DWSBin:     dws,
		NpmBin:     filepath.Join(dir, "missing-npm"),
		LookPath:   noLookPath,
		SearchDirs: []string{},
	})
	ctx := context.Background()
	defer func() {
		start := time.Now()
		s.Stop()
		if time.Since(start) > 2*time.Second {
			t.Errorf("Stop took %v after cancel", time.Since(start))
		}
	}()

	if _, err := s.StartLogin(ctx, DingTalkID); err != nil {
		t.Fatalf("StartLogin: %v", err)
	}
	waitFor(t, 5*time.Second, "login waiting with url", func() bool {
		it, err := s.Get(ctx, DingTalkID)
		return err == nil && it.Login.State == LoginWaiting && it.Login.URL != ""
	})
	// A second StartLogin while waiting returns the same job without spawning.
	if _, err := s.StartLogin(ctx, DingTalkID); err != nil {
		t.Fatalf("second StartLogin: %v", err)
	}
	if n := countLines(stateFile + ".login_count"); n != 1 {
		t.Errorf("dws auth login ran %d times while waiting, want 1", n)
	}

	item, err := s.CancelLogin(ctx, DingTalkID)
	if err != nil {
		t.Fatalf("CancelLogin: %v", err)
	}
	if item.Login.State != LoginCancelled || item.Login.Message != "已取消登录" {
		t.Errorf("after cancel: %+v", item.Login)
	}
	time.Sleep(200 * time.Millisecond)
	final, _ := s.Get(ctx, DingTalkID)
	if final.Login.State != LoginCancelled {
		t.Errorf("cancelled state overwritten: %q", final.Login.State)
	}
	if final.LoggedIn {
		t.Errorf("cancel must not log in")
	}
	if _, err := s.CancelLogin(ctx, DingTalkID); !errors.Is(err, ErrNoPendingLogin) {
		t.Errorf("second cancel err = %v, want ErrNoPendingLogin", err)
	}
}

func TestLoginTimeout(t *testing.T) {
	dir := t.TempDir()
	stateFile := filepath.Join(dir, "logged-in")
	dws := writeFakeDWS(t, stateFile, "sleep 30\nexit 1")
	s := NewService(Options{
		DWSBin:       dws,
		NpmBin:       filepath.Join(dir, "missing-npm"),
		LookPath:     noLookPath,
		SearchDirs:   []string{},
		LoginTimeout: 300 * time.Millisecond,
	})
	defer s.Stop()
	ctx := context.Background()
	if _, err := s.StartLogin(ctx, DingTalkID); err != nil {
		t.Fatalf("StartLogin: %v", err)
	}
	waitFor(t, 5*time.Second, "login timed out", func() bool {
		it, err := s.Get(ctx, DingTalkID)
		return err == nil && it.Login.State == LoginTimeout
	})
	item, _ := s.Get(ctx, DingTalkID)
	if item.Login.Message != "授权链接已过期，请重新发起登录" {
		t.Errorf("timeout message = %q", item.Login.Message)
	}
}

func TestLoginFailureAndNoAuthExit(t *testing.T) {
	dir := t.TempDir()
	stateFile := filepath.Join(dir, "logged-in")
	cases := []struct {
		name    string
		body    string
		wantMsg string
	}{
		{"nonzero exit", `echo "错误: 授权被拒绝" >&2; exit 1`, "授权被拒绝"},
		{"exit 0 without login", `echo "done"; exit 0`, "登录未完成"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dws := writeFakeDWS(t, stateFile, tc.body)
			s := NewService(Options{
				DWSBin:     dws,
				NpmBin:     filepath.Join(dir, "missing-npm"),
				LookPath:   noLookPath,
				SearchDirs: []string{},
			})
			defer s.Stop()
			ctx := context.Background()
			if _, err := s.StartLogin(ctx, DingTalkID); err != nil {
				t.Fatalf("StartLogin: %v", err)
			}
			waitFor(t, 5*time.Second, "login failed", func() bool {
				it, err := s.Get(ctx, DingTalkID)
				return err == nil && it.Login.State != LoginStarting && it.Login.State != LoginWaiting
			})
			item, _ := s.Get(ctx, DingTalkID)
			if item.Login.State != LoginFailed {
				t.Fatalf("state = %q, want failed", item.Login.State)
			}
			if !strings.Contains(item.Login.Message, tc.wantMsg) {
				t.Errorf("message = %q, want contains %q", item.Login.Message, tc.wantMsg)
			}
			if item.LoggedIn {
				t.Errorf("logged_in must stay false")
			}
		})
	}
}

func TestProbeEnrichesAccountFromGetSelf(t *testing.T) {
	dir := t.TempDir()
	dws := filepath.Join(dir, "dws")
	writeScript(t, dws, `
if [ "$1" = "--version" ]; then
  echo "dws version v1.0.74 (fake)"
  exit 0
fi
if [ "$1" = "auth" ] && [ "$2" = "status" ]; then
  echo '{"success":true,"authenticated":true,"token_valid":true,"corp_id":"ding-corp","corp_name":"重庆悦派对信息科技有限公司","user_id":"21453708251050372","user_name":"胡毅"}'
  exit 0
fi
if [ "$1" = "contact" ] && [ "$2" = "user" ] && [ "$3" = "get-self" ]; then
  echo '{"result":[{"orgEmployeeModel":{"openDingTalkId":"DzOgVAtFso3Qh7o7k8rzS5aVEiPAMqWpvX","orgName":"重庆悦派对信息科技有限公司","orgUserName":"胡毅","userId":"21453708251050372"}}],"success":true}'
  exit 0
fi
exit 1
`)
	s := NewService(Options{
		DWSBin:     dws,
		NpmBin:     filepath.Join(dir, "missing-npm"),
		LookPath:   noLookPath,
		SearchDirs: []string{},
	})
	defer s.Stop()
	item, err := s.Get(context.Background(), DingTalkID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !item.LoggedIn || item.Account.Name != "胡毅" || item.Account.Corp != "重庆悦派对信息科技有限公司" ||
		item.Account.UserID != "21453708251050372" || item.Account.OpenDingTalkID != "DzOgVAtFso3Qh7o7k8rzS5aVEiPAMqWpvX" {
		t.Errorf("account = %+v, logged_in=%v", item.Account, item.LoggedIn)
	}
	if item.AuthMessage != "" {
		t.Errorf("auth_message = %q, want empty when logged in", item.AuthMessage)
	}
}
