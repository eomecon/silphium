package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func dshExpectedPatch(model string) string {
	return fmt.Sprintf(`- insert:
    - id: 'llm-pi-ai-silphium'
      name: '@deepseek-ai/dsh-llm-pi-ai/provider'
      config:
        provider: 'silphium'
        displayName: 'Silphium Gateway'
        apiKeyEnv: 'SILPHIUM_GATEWAY_KEY'
        api: 'openai-completions'
        baseURL: 'http://127.0.0.1:20188/v1'
        models:
          - id: '%s'

- id: 'agent-default-model'
  name: '@deepseek-ai/dsh-agent-default-model'
  config:
    provider: 'silphium'
    model: '%s'
`, model, model)
}

func dshExpectedCreds(value string) string {
	return "version: 1\n\nrefs:\n  " + dshTokenEnv + ": '" + strings.ReplaceAll(value, "'", "''") + "'\n"
}

func setupDshProfiles(t *testing.T, model string) (home, dshHome string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("DSH_HOME", "")
	t.Setenv("SILPHIUM_MODEL", model)
	dshHome = filepath.Join(home, ".dsh")
	if err := os.MkdirAll(filepath.Join(dshHome, "profiles"), 0755); err != nil {
		t.Fatal(err)
	}
	return home, dshHome
}

func writeDshTestFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func readDshTestFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func assertDshFileAbsent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("%s exists (err=%v), want absent", path, err)
	}
}

func TestConfigureDshSkips(t *testing.T) {
	t.Run("profiles absent", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("DSH_HOME", "")
		t.Setenv("SILPHIUM_MODEL", "deepseek-chat")

		updated, skipped, err := configureAgents("http://127.0.0.1:20188", "", []string{"dsh"})
		if err != nil {
			t.Fatalf("configureAgents: %v", err)
		}
		wantSkip := "dsh: no " + filepath.Join(home, ".dsh", "profiles")
		if len(updated) != 0 || len(skipped) != 1 || skipped[0] != wantSkip {
			t.Fatalf("updated=%v skipped=%v, want skipped %q", updated, skipped, wantSkip)
		}
		assertDshFileAbsent(t, filepath.Join(home, ".dsh"))
	})

	t.Run("profiles is a file", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("DSH_HOME", "")
		t.Setenv("SILPHIUM_MODEL", "deepseek-chat")
		dshHome := filepath.Join(home, ".dsh")
		writeDshTestFile(t, filepath.Join(dshHome, "profiles"), "not a directory\n", 0644)

		updated, skipped, err := configureAgents("http://127.0.0.1:20188", "", []string{"dsh"})
		if err != nil {
			t.Fatalf("configureAgents: %v", err)
		}
		wantSkip := "dsh: no " + filepath.Join(dshHome, "profiles")
		if len(updated) != 0 || len(skipped) != 1 || skipped[0] != wantSkip {
			t.Fatalf("updated=%v skipped=%v, want skipped %q", updated, skipped, wantSkip)
		}
		assertDshFileAbsent(t, filepath.Join(dshHome, "cordis.patch.yml"))
		assertDshFileAbsent(t, filepath.Join(dshHome, ".credentials.yaml"))
	})

	t.Run("default virtual model", func(t *testing.T) {
		_, dshHome := setupDshProfiles(t, "")

		updated, skipped, err := configureAgents("http://127.0.0.1:20188", "", []string{"dsh"})
		if err != nil {
			t.Fatalf("configureAgents: %v", err)
		}
		wantUpdated := "dsh: provider silphium -> http://127.0.0.1:20188/v1 (model silphium)"
		if len(updated) != 1 || updated[0] != wantUpdated || len(skipped) != 0 {
			t.Fatalf("updated=%v skipped=%v, want %q", updated, skipped, wantUpdated)
		}
		patchPath := filepath.Join(dshHome, "cordis.patch.yml")
		if got, want := readDshTestFile(t, patchPath), dshExpectedPatch("silphium"); got != want {
			t.Fatalf("patch:\n%s\nwant:\n%s", got, want)
		}
		credsPath := filepath.Join(dshHome, ".credentials.yaml")
		if got, want := readDshTestFile(t, credsPath), dshExpectedCreds("sk-silphium"); got != want {
			t.Fatalf("credentials:\n%s\nwant:\n%s", got, want)
		}
	})
}

func TestConfigureDshCreatesHomePatchAndCredentials(t *testing.T) {
	_, dshHome := setupDshProfiles(t, "  deepseek-chat  ")
	profilesDir := filepath.Join(dshHome, "profiles")
	profileDir := filepath.Join(profilesDir, "desktop")
	profilePatch := filepath.Join(profileDir, "cordis.patch.yml")
	profileCordis := filepath.Join(profileDir, "cordis.yml")
	homeCordis := filepath.Join(dshHome, "cordis.yml")

	origProfilePatch := "# profile patch\n- id: 'desktop-only'\n"
	origProfileCordis := "module:\n  name: 'desktop'\n"
	origHomeCordis := "module:\n  name: 'home'\n"
	writeDshTestFile(t, profilePatch, origProfilePatch, 0644)
	writeDshTestFile(t, profileCordis, origProfileCordis, 0644)
	writeDshTestFile(t, homeCordis, origHomeCordis, 0644)

	updated, skipped, err := configureAgents("http://127.0.0.1:20188///", "", []string{"dsh"})
	if err != nil {
		t.Fatalf("configureAgents: %v", err)
	}
	wantUpdated := "dsh: provider silphium -> http://127.0.0.1:20188/v1 (model deepseek-chat)"
	if len(updated) != 1 || updated[0] != wantUpdated || len(skipped) != 0 {
		t.Fatalf("updated=%v skipped=%v, want %q", updated, skipped, wantUpdated)
	}

	patchPath := filepath.Join(dshHome, "cordis.patch.yml")
	credsPath := filepath.Join(dshHome, ".credentials.yaml")
	if got, want := readDshTestFile(t, patchPath), dshExpectedPatch("deepseek-chat"); got != want {
		t.Fatalf("patch:\n%s\nwant:\n%s", got, want)
	}
	if got, want := readDshTestFile(t, credsPath), dshExpectedCreds("sk-silphium"); got != want {
		t.Fatalf("credentials:\n%s\nwant:\n%s", got, want)
	}
	info, err := os.Stat(credsPath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0600 {
		t.Fatalf("credentials mode = %o, want 600", perm)
	}
	if got := readDshTestFile(t, profilePatch); got != origProfilePatch {
		t.Fatalf("profile patch changed: %q", got)
	}
	if got := readDshTestFile(t, profileCordis); got != origProfileCordis {
		t.Fatalf("profile cordis changed: %q", got)
	}
	if got := readDshTestFile(t, homeCordis); got != origHomeCordis {
		t.Fatalf("home cordis changed: %q", got)
	}

	updated, skipped, err = configureAgents("http://127.0.0.1:20188", "", []string{"dsh"})
	if err != nil {
		t.Fatalf("configureAgents rerun: %v", err)
	}
	if len(updated) != 1 || updated[0] != wantUpdated || len(skipped) != 0 {
		t.Fatalf("rerun updated=%v skipped=%v, want %q", updated, skipped, wantUpdated)
	}
	patchAgain := readDshTestFile(t, patchPath)
	if patchAgain != dshExpectedPatch("deepseek-chat") {
		t.Fatalf("rerun patch not idempotent:\n%s", patchAgain)
	}
	if got := readDshTestFile(t, credsPath); got != dshExpectedCreds("sk-silphium") {
		t.Fatalf("rerun credentials changed:\n%s", got)
	}
	if count := strings.Count(patchAgain, "- id: 'llm-pi-ai-silphium'"); count != 1 {
		t.Fatalf("provider row count = %d, want 1", count)
	}
	if count := strings.Count(patchAgain, "- id: 'agent-default-model'"); count != 1 {
		t.Fatalf("default model row count = %d, want 1", count)
	}
}

func TestConfigureDshUpdatesExistingFiles(t *testing.T) {
	_, dshHome := setupDshProfiles(t, "deepseek-chat")
	patchPath := filepath.Join(dshHome, "cordis.patch.yml")
	credsPath := filepath.Join(dshHome, ".credentials.yaml")

	existingPatch := `# deployment patch
- insert:
    - id: 'other-provider'
      name: '@deepseek-ai/dsh-llm-pi-ai/provider'
      config:
        provider: 'other'
        displayName: 'Other'
        api: 'openai-completions'
        baseURL: 'https://other.example/v1'
        models:
          - id: 'other-model'
    - id: 'llm-pi-ai-silphium'
      name: '@deepseek-ai/dsh-llm-pi-ai/provider'
      config:
        provider: 'silphium'
        displayName: 'Old'
        apiKeyEnv: 'OLD_KEY'
        api: 'openai-completions'
        baseURL: 'http://127.0.0.1:9999/v1'
        models:
          - id: 'old-model'
          - id: 'second-old'
          # keep models comment
        reasoningEffort: 'high'
- id: 'other-setting'
  name: 'other'
  config:
    foo: 'bar'

# default model override
- id: 'agent-default-model'
  name: '@deepseek-ai/dsh-agent-default-model'
  extraField: 'keep-me'
  config:
    provider: 'deepseek-official'
    model: 'deepseek-flash'
    temperature: 0.2
`
	wantPatch := `# deployment patch
- insert:
    - id: 'other-provider'
      name: '@deepseek-ai/dsh-llm-pi-ai/provider'
      config:
        provider: 'other'
        displayName: 'Other'
        api: 'openai-completions'
        baseURL: 'https://other.example/v1'
        models:
          - id: 'other-model'
    - id: 'llm-pi-ai-silphium'
      name: '@deepseek-ai/dsh-llm-pi-ai/provider'
      config:
        provider: 'silphium'
        displayName: 'Silphium Gateway'
        apiKeyEnv: 'SILPHIUM_GATEWAY_KEY'
        api: 'openai-completions'
        baseURL: 'http://127.0.0.1:20188/v1'
        models:
          - id: 'deepseek-chat'
          # keep models comment
        reasoningEffort: 'high'
- id: 'other-setting'
  name: 'other'
  config:
    foo: 'bar'

# default model override
- id: 'agent-default-model'
  name: '@deepseek-ai/dsh-agent-default-model'
  extraField: 'keep-me'
  config:
    provider: 'silphium'
    model: 'deepseek-chat'
    temperature: 0.2
`
	existingCreds := `# credentials comment
version: 1

refs:
  OTHER_KEY: 'keep-me'
  SILPHIUM_GATEWAY_KEY: 'old-token'
  # keep-ref-comment
records:
  llm-pi-ai/openai-codex:
    kind: grant
    payload: abc
`
	wantCreds := `# credentials comment
version: 1

refs:
  OTHER_KEY: 'keep-me'
  SILPHIUM_GATEWAY_KEY: 'new-token'
  # keep-ref-comment
records:
  llm-pi-ai/openai-codex:
    kind: grant
    payload: abc
`
	writeDshTestFile(t, patchPath, existingPatch, 0644)
	writeDshTestFile(t, credsPath, existingCreds, 0644)

	updated, skipped, err := configureAgents("http://127.0.0.1:20188/", "new-token", []string{"dsh"})
	if err != nil {
		t.Fatalf("configureAgents: %v", err)
	}
	wantUpdated := "dsh: provider silphium -> http://127.0.0.1:20188/v1 (model deepseek-chat)"
	if len(updated) != 1 || updated[0] != wantUpdated || len(skipped) != 0 {
		t.Fatalf("updated=%v skipped=%v, want %q", updated, skipped, wantUpdated)
	}
	if got := readDshTestFile(t, patchPath); got != wantPatch {
		t.Fatalf("patch:\n%s\nwant:\n%s", got, wantPatch)
	}
	if got := readDshTestFile(t, credsPath); got != wantCreds {
		t.Fatalf("credentials:\n%s\nwant:\n%s", got, wantCreds)
	}
	info, err := os.Stat(credsPath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0600 {
		t.Fatalf("credentials mode = %o, want 600", perm)
	}

	updated, skipped, err = configureAgents("http://127.0.0.1:20188/", "", []string{"dsh"})
	if err != nil {
		t.Fatalf("configureAgents rerun: %v", err)
	}
	if len(updated) != 1 || updated[0] != wantUpdated || len(skipped) != 0 {
		t.Fatalf("rerun updated=%v skipped=%v, want %q", updated, skipped, wantUpdated)
	}
	if got := readDshTestFile(t, patchPath); got != wantPatch {
		t.Fatalf("rerun patch changed:\n%s", got)
	}
	if got := readDshTestFile(t, credsPath); got != wantCreds {
		t.Fatalf("rerun credentials changed:\n%s", got)
	}
}

func TestConfigureDshRespectsDshHomeOverride(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("DSH_HOME", "  ~/custom-dsh  ")
	t.Setenv("SILPHIUM_MODEL", "custom-model")

	defaultHome := filepath.Join(home, ".dsh")
	if err := os.MkdirAll(filepath.Join(defaultHome, "profiles"), 0755); err != nil {
		t.Fatal(err)
	}
	defaultPatch := "# default untouched\n"
	writeDshTestFile(t, filepath.Join(defaultHome, "cordis.patch.yml"), defaultPatch, 0644)

	customHome := filepath.Join(home, "custom-dsh")
	if err := os.MkdirAll(filepath.Join(customHome, "profiles"), 0755); err != nil {
		t.Fatal(err)
	}

	updated, skipped, err := configureAgents("http://127.0.0.1:20188", "", []string{"dsh"})
	if err != nil {
		t.Fatalf("configureAgents: %v", err)
	}
	wantUpdated := "dsh: provider silphium -> http://127.0.0.1:20188/v1 (model custom-model)"
	if len(updated) != 1 || updated[0] != wantUpdated || len(skipped) != 0 {
		t.Fatalf("updated=%v skipped=%v, want %q", updated, skipped, wantUpdated)
	}
	if got, want := readDshTestFile(t, filepath.Join(customHome, "cordis.patch.yml")), dshExpectedPatch("custom-model"); got != want {
		t.Fatalf("custom patch:\n%s\nwant:\n%s", got, want)
	}
	if got, want := readDshTestFile(t, filepath.Join(customHome, ".credentials.yaml")), dshExpectedCreds("sk-silphium"); got != want {
		t.Fatalf("custom credentials:\n%s\nwant:\n%s", got, want)
	}
	if got := readDshTestFile(t, filepath.Join(defaultHome, "cordis.patch.yml")); got != defaultPatch {
		t.Fatalf("default patch changed: %q", got)
	}
	assertDshFileAbsent(t, filepath.Join(defaultHome, ".credentials.yaml"))
}

func TestConfigureDshPatchFormats(t *testing.T) {
	t.Run("comment only", func(t *testing.T) {
		_, dshHome := setupDshProfiles(t, "deepseek-chat")
		patchPath := filepath.Join(dshHome, "cordis.patch.yml")
		writeDshTestFile(t, patchPath, "# only comment\n", 0644)

		updated, skipped, err := configureAgents("http://127.0.0.1:20188", "", []string{"dsh"})
		if err != nil {
			t.Fatalf("configureAgents: %v", err)
		}
		if len(updated) != 1 || len(skipped) != 0 {
			t.Fatalf("updated=%v skipped=%v, want updated", updated, skipped)
		}
		want := "# only comment\n\n" + dshExpectedPatch("deepseek-chat")
		if got := readDshTestFile(t, patchPath); got != want {
			t.Fatalf("patch:\n%s\nwant:\n%s", got, want)
		}
	})

	t.Run("empty array", func(t *testing.T) {
		_, dshHome := setupDshProfiles(t, "deepseek-chat")
		patchPath := filepath.Join(dshHome, "cordis.patch.yml")
		writeDshTestFile(t, patchPath, "[]\n", 0644)

		if _, _, err := configureAgents("http://127.0.0.1:20188", "", []string{"dsh"}); err != nil {
			t.Fatalf("configureAgents: %v", err)
		}
		got := readDshTestFile(t, patchPath)
		if got != dshExpectedPatch("deepseek-chat") {
			t.Fatalf("patch:\n%s\nwant:\n%s", got, dshExpectedPatch("deepseek-chat"))
		}
		if strings.Contains(got, "[]") {
			t.Fatalf("patch still contains []:\n%s", got)
		}
	})

	t.Run("malformed top level mapping", func(t *testing.T) {
		_, dshHome := setupDshProfiles(t, "deepseek-chat")
		patchPath := filepath.Join(dshHome, "cordis.patch.yml")
		original := "providers:\n  - id: 'x'\n"
		writeDshTestFile(t, patchPath, original, 0644)

		_, _, err := configureAgents("http://127.0.0.1:20188", "", []string{"dsh"})
		if err == nil || !strings.Contains(err.Error(), "expected top-level YAML array") {
			t.Fatalf("err = %v, want expected top-level YAML array", err)
		}
		if got := readDshTestFile(t, patchPath); got != original {
			t.Fatalf("patch overwritten:\n%s", got)
		}
		assertDshFileAbsent(t, filepath.Join(dshHome, ".credentials.yaml"))
	})

	t.Run("content after empty array", func(t *testing.T) {
		_, dshHome := setupDshProfiles(t, "deepseek-chat")
		patchPath := filepath.Join(dshHome, "cordis.patch.yml")
		original := "[]\n- id: 'x'\n"
		writeDshTestFile(t, patchPath, original, 0644)

		_, _, err := configureAgents("http://127.0.0.1:20188", "", []string{"dsh"})
		if err == nil || !strings.Contains(err.Error(), "expected top-level YAML array") {
			t.Fatalf("err = %v, want expected top-level YAML array", err)
		}
		if got := readDshTestFile(t, patchPath); got != original {
			t.Fatalf("patch overwritten:\n%s", got)
		}
		assertDshFileAbsent(t, filepath.Join(dshHome, ".credentials.yaml"))
	})

	t.Run("inline config rejected", func(t *testing.T) {
		_, dshHome := setupDshProfiles(t, "deepseek-chat")
		patchPath := filepath.Join(dshHome, "cordis.patch.yml")
		original := "- insert:\n    - id: 'llm-pi-ai-silphium'\n      name: '@deepseek-ai/dsh-llm-pi-ai/provider'\n      config: { provider: 'silphium' }\n"
		writeDshTestFile(t, patchPath, original, 0644)

		_, _, err := configureAgents("http://127.0.0.1:20188", "", []string{"dsh"})
		if err == nil || !strings.Contains(err.Error(), "inline config is not supported") {
			t.Fatalf("err = %v, want inline config is not supported", err)
		}
		if got := readDshTestFile(t, patchPath); got != original {
			t.Fatalf("patch overwritten:\n%s", got)
		}
		assertDshFileAbsent(t, filepath.Join(dshHome, ".credentials.yaml"))
	})
}

func TestConfigureDshRejectsInvalidModelAndToken(t *testing.T) {
	t.Run("model newline", func(t *testing.T) {
		_, dshHome := setupDshProfiles(t, "bad\nmodel")

		_, _, err := configureAgents("http://127.0.0.1:20188", "", []string{"dsh"})
		if err == nil || !strings.Contains(err.Error(), "invalid model name") {
			t.Fatalf("err = %v, want invalid model name", err)
		}
		assertDshFileAbsent(t, filepath.Join(dshHome, "cordis.patch.yml"))
		assertDshFileAbsent(t, filepath.Join(dshHome, ".credentials.yaml"))
	})

	t.Run("token newline", func(t *testing.T) {
		_, dshHome := setupDshProfiles(t, "deepseek-chat")

		_, _, err := configureAgents("http://127.0.0.1:20188", "bad\ntoken", []string{"dsh"})
		if err == nil || !strings.Contains(err.Error(), "invalid gateway token") {
			t.Fatalf("err = %v, want invalid gateway token", err)
		}
		assertDshFileAbsent(t, filepath.Join(dshHome, "cordis.patch.yml"))
		assertDshFileAbsent(t, filepath.Join(dshHome, ".credentials.yaml"))
	})
}

func TestConfigureDshInvalidCredentialsLeavePatchUntouched(t *testing.T) {
	_, dshHome := setupDshProfiles(t, "deepseek-chat")
	patchPath := filepath.Join(dshHome, "cordis.patch.yml")
	credsPath := filepath.Join(dshHome, ".credentials.yaml")
	writeDshTestFile(t, patchPath, "[]\n", 0644)
	writeDshTestFile(t, credsPath, "version: 2\n", 0600)

	updated, skipped, err := configureAgents("http://127.0.0.1:20188", "tok", []string{"dsh"})
	if err == nil || !strings.Contains(err.Error(), "unsupported credentials version") {
		t.Fatalf("err = %v, want unsupported credentials version", err)
	}
	if len(updated) != 0 || len(skipped) != 0 {
		t.Fatalf("updated=%v skipped=%v, want none", updated, skipped)
	}
	if got := readDshTestFile(t, patchPath); got != "[]\n" {
		t.Fatalf("patch overwritten:\n%s", got)
	}
	if got := readDshTestFile(t, credsPath); got != "version: 2\n" {
		t.Fatalf("credentials overwritten:\n%s", got)
	}
}

func TestBuildDshCredentialsNewFile(t *testing.T) {
	cases := []struct {
		name  string
		token string
		want  string
	}{
		{"placeholder", "", dshExpectedCreds("sk-silphium")},
		{"token", "abc123", dshExpectedCreds("abc123")},
		{"quoted token", "sp'h", dshExpectedCreds("sp'h")},
	}
	dir := t.TempDir()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, tc.name, ".credentials.yaml")
			data, changed, err := buildDshCredentials(path, tc.token)
			if err != nil {
				t.Fatalf("buildDshCredentials: %v", err)
			}
			if !changed {
				t.Fatal("changed = false, want true")
			}
			if got := string(data); got != tc.want {
				t.Fatalf("credentials:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
}

func TestBuildDshCredentialsEditsExisting(t *testing.T) {
	cases := []struct {
		name        string
		content     string
		token       string
		wantChanged bool
		want        string
	}{
		{
			name:        "single quoted empty",
			content:     "version: 1\nrefs:\n  SILPHIUM_GATEWAY_KEY: ''\n",
			wantChanged: true,
			want:        "version: 1\nrefs:\n  SILPHIUM_GATEWAY_KEY: 'sk-silphium'\n",
		},
		{
			name:        "double quoted empty",
			content:     "version: 1\nrefs:\n  SILPHIUM_GATEWAY_KEY: \"\"\n",
			wantChanged: true,
			want:        "version: 1\nrefs:\n  SILPHIUM_GATEWAY_KEY: 'sk-silphium'\n",
		},
		{
			name:        "null value",
			content:     "version: 1\nrefs:\n  SILPHIUM_GATEWAY_KEY: null\n",
			wantChanged: true,
			want:        "version: 1\nrefs:\n  SILPHIUM_GATEWAY_KEY: 'sk-silphium'\n",
		},
		{
			name:        "tilde value",
			content:     "version: 1\nrefs:\n  SILPHIUM_GATEWAY_KEY: ~\n",
			wantChanged: true,
			want:        "version: 1\nrefs:\n  SILPHIUM_GATEWAY_KEY: 'sk-silphium'\n",
		},
		{
			name:        "blank value",
			content:     "version: 1\nrefs:\n  SILPHIUM_GATEWAY_KEY:\n",
			wantChanged: true,
			want:        "version: 1\nrefs:\n  SILPHIUM_GATEWAY_KEY: 'sk-silphium'\n",
		},
		{
			name:        "preserve existing token when empty",
			content:     "version: 1\nrefs:\n  OTHER: 'keep'\n  SILPHIUM_GATEWAY_KEY: 'existing'\n",
			wantChanged: false,
		},
		{
			name:        "override and quote token",
			content:     "version: 1\nrefs:\n  OTHER: 'keep'\n  SILPHIUM_GATEWAY_KEY: 'old'\n",
			token:       "sp'h",
			wantChanged: true,
			want:        "version: 1\nrefs:\n  OTHER: 'keep'\n  SILPHIUM_GATEWAY_KEY: 'sp''h'\n",
		},
		{
			name:        "insert missing key",
			content:     "version: 1\nrefs:\n  OTHER: 'keep'\nrecords:\n  a: b\n",
			token:       "tok",
			wantChanged: true,
			want:        "version: 1\nrefs:\n  OTHER: 'keep'\n  SILPHIUM_GATEWAY_KEY: 'tok'\nrecords:\n  a: b\n",
		},
		{
			name:        "insert missing key before trailing refs comment",
			content:     "version: 1\nrefs:\n  OTHER: 'keep'\n  # trailing refs comment\nrecords:\n  a: b\n",
			token:       "tok",
			wantChanged: true,
			want:        "version: 1\nrefs:\n  OTHER: 'keep'\n  SILPHIUM_GATEWAY_KEY: 'tok'\n  # trailing refs comment\nrecords:\n  a: b\n",
		},
		{
			name:        "append refs section",
			content:     "version: 1\nrecords:\n  a: b\n",
			wantChanged: true,
			want:        "version: 1\nrecords:\n  a: b\n\nrefs:\n  SILPHIUM_GATEWAY_KEY: 'sk-silphium'\n",
		},
		{
			name:        "convert inline empty refs",
			content:     "version: 1\nrefs: {}\nrecords:\n  a: b\n",
			wantChanged: true,
			want:        "version: 1\nrefs:\n  SILPHIUM_GATEWAY_KEY: 'sk-silphium'\nrecords:\n  a: b\n",
		},
		{
			name:        "convert inline empty refs with comment",
			content:     "version: 1\nrefs: {} # keep\nrecords:\n  a: b\n",
			token:       "tok",
			wantChanged: true,
			want:        "version: 1\nrefs: # keep\n  SILPHIUM_GATEWAY_KEY: 'tok'\nrecords:\n  a: b\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), ".credentials.yaml")
			writeDshTestFile(t, path, tc.content, 0600)
			data, changed, err := buildDshCredentials(path, tc.token)
			if err != nil {
				t.Fatalf("buildDshCredentials: %v", err)
			}
			if changed != tc.wantChanged {
				t.Fatalf("changed = %v, want %v", changed, tc.wantChanged)
			}
			if !tc.wantChanged {
				if data != nil {
					t.Fatalf("data = %q, want nil", data)
				}
				if got := readDshTestFile(t, path); got != tc.content {
					t.Fatalf("file changed:\n%s", got)
				}
				return
			}
			if got := string(data); got != tc.want {
				t.Fatalf("credentials:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
}

func TestBuildDshCredentialsValidationErrors(t *testing.T) {
	cases := []struct {
		name    string
		content string
		wantErr string
	}{
		{"empty file", "", "missing version: 1"},
		{"missing version", "refs:\n  A: b\n", "missing version: 1"},
		{"bad version", "version: 2\n", "unsupported credentials version"},
		{"non mapping", "- version: 1\n", "expected a YAML mapping"},
		{"duplicate top level key", "version: 1\nrefs:\n  A: b\nrefs:\n  C: d\n", "duplicate key"},
		{"inline refs", "version: 1\nrefs: {A: b}\n", "inline refs is not supported"},
		{"leading indented", "  version: 1\n", "expected a YAML mapping"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), ".credentials.yaml")
			writeDshTestFile(t, path, tc.content, 0600)
			data, changed, err := buildDshCredentials(path, "tok")
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want containing %q", err, tc.wantErr)
			}
			if changed || data != nil {
				t.Fatalf("changed=%v data=%q, want no update", changed, data)
			}
			if got := readDshTestFile(t, path); got != tc.content {
				t.Fatalf("file changed:\n%s", got)
			}
		})
	}
}

func TestResolveDshHome(t *testing.T) {
	home := t.TempDir()
	cases := []struct {
		name string
		env  string
		want string
	}{
		{"default", "", filepath.Join(home, ".dsh")},
		{"tilde", "~", home},
		{"tilde slash", "  ~/custom-dsh  ", filepath.Join(home, "custom-dsh")},
		{"tilde backslash", `~\custom-dsh`, filepath.Join(home, "custom-dsh")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DSH_HOME", tc.env)
			if got := resolveDshHome(home); got != tc.want {
				t.Fatalf("resolveDshHome(%q) = %q, want %q", tc.env, got, tc.want)
			}
		})
	}

	t.Run("absolute cleaned", func(t *testing.T) {
		raw := filepath.Join(home, "custom", "..", "dsh")
		t.Setenv("DSH_HOME", raw)
		if got, want := resolveDshHome(home), filepath.Join(home, "dsh"); got != want {
			t.Fatalf("resolveDshHome(%q) = %q, want %q", raw, got, want)
		}
	})

	t.Run("other user tilde untouched", func(t *testing.T) {
		raw := `~alice/custom`
		t.Setenv("DSH_HOME", raw)
		want, err := filepath.Abs(raw)
		if err != nil {
			t.Fatal(err)
		}
		if got := resolveDshHome(home); got != want {
			t.Fatalf("resolveDshHome(%q) = %q, want %q", raw, got, want)
		}
	})
}
