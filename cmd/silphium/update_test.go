package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/store"
	"github.com/eomecon/silphium/internal/update"
)

const (
	testVersion  = "9.9.9"
	testAssetFmt = "silphium_%s_%s.tar.gz"
)

// fakeRelease serves the layout scripts/install.sh and `silphium update` share:
// a latest redirect, checksums.txt, and the tarball for this host's platform.
type fakeRelease struct {
	server *httptest.Server
	asset  []byte
	checks string
	// served counts what was fetched, so a test can prove --check downloads
	// nothing.
	served map[string]int
}

// hostPlatform is the asset platform the command asks for, since it has no
// platform flag: the test server must serve what this host requests.
func hostPlatform() string {
	return runtime.GOOS + "_" + runtime.GOARCH
}

func releaseAsset() string {
	return fmt.Sprintf(testAssetFmt, testVersion, hostPlatform())
}

func newFakeRelease(t *testing.T, asset []byte, checks string) *fakeRelease {
	t.Helper()
	r := &fakeRelease{asset: asset, checks: checks, served: map[string]int{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/releases/latest", func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, "/releases/tag/v"+testVersion, http.StatusFound)
	})
	mux.HandleFunc("/releases/download/v"+testVersion+"/checksums.txt", func(w http.ResponseWriter, _ *http.Request) {
		r.served["checksums"]++
		_, _ = fmt.Fprint(w, r.checks)
	})
	mux.HandleFunc("/releases/download/v"+testVersion+"/"+releaseAsset(), func(w http.ResponseWriter, _ *http.Request) {
		r.served["asset"]++
		_, _ = w.Write(r.asset)
	})
	r.server = httptest.NewServer(mux)
	t.Cleanup(r.server.Close)
	return r
}

// releaseTarball is a release archive holding one binary script that answers the
// version probe the way silphium does.
func releaseTarball(t *testing.T, content string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	body := []byte(content)
	if err := tw.WriteHeader(&tar.Header{
		Name: "silphium_" + testVersion + "_" + hostPlatform() + "/silphium",
		Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg,
	}); err != nil {
		t.Fatalf("write tar header: %v", err)
	}
	_, _ = tw.Write(body)
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

func releaseChecksums(asset string, body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]) + "  " + asset + "\n"
}

func fakeBinary(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "silphium")
	if err := os.WriteFile(path, []byte("old"), 0o755); err != nil {
		t.Fatalf("write fake binary: %v", err)
	}
	return path
}

// fakeSchemaStore stands in for the database: it records ApplySchema, reports a
// scripted status, and nothing here talks to SurrealDB.
type fakeSchemaStore struct {
	status    store.SchemaStatus
	applied   int
	applyErr  error
	statusErr error

	applyCalls  int
	statusCalls int
	closed      bool
}

func (f *fakeSchemaStore) ApplySchema(context.Context) (int, error) {
	f.applyCalls++
	if f.applyErr == nil {
		f.status = store.SchemaStatus{} // a successful apply makes it ready
	}
	return f.applied, f.applyErr
}

func (f *fakeSchemaStore) SchemaStatus(context.Context) (store.SchemaStatus, error) {
	f.statusCalls++
	return f.status, f.statusErr
}

func (f *fakeSchemaStore) Health(context.Context) error { return nil }

func (f *fakeSchemaStore) Version(context.Context) (string, error) { return "4.0.2", nil }

func (f *fakeSchemaStore) Close(context.Context) error {
	f.closed = true
	return nil
}

// runner builds an updateRunner whose exec, environment and store are all
// local: the run never replaces this test binary and never opens a socket.
func runner(out *bytes.Buffer, bin string, exec *argvRecorder, db *fakeSchemaStore) updateRunner {
	return updateRunner{
		Out:        out,
		Err:        out,
		Client:     http.DefaultClient,
		Executable: func() (string, error) { return bin, nil },
		Environ:    func() []string { return []string{"HOME=/tmp", "SILPHIUM_ENDPOINT=ws://stale:20180"} },
		LookupEnv:  func(string) (string, bool) { return "", false },
		Exec:       exec.record,
		Open: func(context.Context, store.Config) (schemaStore, error) {
			if db == nil {
				return nil, fmt.Errorf("no store in this test")
			}
			return db, nil
		},
	}
}

// argvRecorder remembers the exec that ended a run.
type argvRecorder struct {
	called bool
	path   string
	argv   []string
	env    []string
	err    error
}

func (a *argvRecorder) record(path string, argv, env []string) error {
	a.called, a.path, a.argv, a.env = true, path, argv, env
	return a.err
}

func defaultDB() store.Config {
	return store.Config{
		Endpoint:  "ws://127.0.0.1:20180",
		Username:  "root",
		Password:  "root",
		Namespace: "silphium",
		Database:  "main",
	}
}

// TestUpdateCheckWritesNothingToTheBinary: --check reports current/latest and
// the schema gap, downloads no asset, replaces nothing, and execs nothing.
func TestUpdateCheckWritesNothingToTheBinary(t *testing.T) {
	asset := releaseTarball(t, "#!/bin/sh\necho 9.9.9\n")
	r := newFakeRelease(t, asset, releaseChecksums(releaseAsset(), asset))
	bin := fakeBinary(t)
	db := &fakeSchemaStore{status: store.SchemaStatus{MissingFields: []string{"turn.memories"}}}

	var out bytes.Buffer
	var exec argvRecorder
	updater := runner(&out, bin, &exec, db)
	updater.Client = r.server.Client()
	opts := updateOptions{Check: true, Binary: true, Schema: true, BaseURL: r.server.URL, DB: defaultDB()}
	if err := updater.run(context.Background(), opts); err != nil {
		t.Fatalf("run: %v\n%s", err, out.String())
	}
	t.Logf("update --check against httptest release root:\n%s", strings.TrimRight(out.String(), "\n"))

	if r.served["asset"] != 0 || r.served["checksums"] != 0 {
		t.Errorf("--check downloaded the release: %v", r.served)
	}
	if exec.called {
		t.Errorf("--check ran exec: %v", exec.argv)
	}
	if db.applyCalls != 0 {
		t.Errorf("--check applied the schema %d times", db.applyCalls)
	}
	if got, _ := os.ReadFile(bin); string(got) != "old" {
		t.Errorf("binary = %q, want it untouched", got)
	}
	for _, want := range []string{
		"当前版本: dev", "跳过版本比较", testVersion, "发布源: ", "计划: 替换二进制",
		"计划: 用新二进制迁移 schema", "turn.memories", "不写任何东西",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output missing %q in:\n%s", want, out.String())
		}
	}
}

// TestUpdateReplacesThenExecs: the binary is replaced, then the process is
// handed over to the new file with `update --schema` and the same database.
func TestUpdateReplacesThenExecs(t *testing.T) {
	body := "#!/bin/sh\necho 9.9.9\n"
	asset := releaseTarball(t, body)
	r := newFakeRelease(t, asset, releaseChecksums(releaseAsset(), asset))
	bin := fakeBinary(t)
	db := &fakeSchemaStore{}

	var out bytes.Buffer
	var exec argvRecorder
	updater := runner(&out, bin, &exec, db)
	updater.Client = r.server.Client()
	opts := updateOptions{Binary: true, Schema: true, BaseURL: r.server.URL, DB: defaultDB()}
	if err := updater.run(context.Background(), opts); err != nil {
		t.Fatalf("run: %v\n%s", err, out.String())
	}

	if got, _ := os.ReadFile(bin); string(got) != body {
		t.Errorf("binary = %q, want the release", got)
	}
	if !exec.called {
		t.Fatalf("exec was not called; output:\n%s", out.String())
	}
	wantArgv := []string{bin, "update", "--schema", "--version", testVersion}
	if strings.Join(exec.argv, " ") != strings.Join(wantArgv, " ") {
		t.Errorf("argv = %v, want %v", exec.argv, wantArgv)
	}
	if exec.path != bin {
		t.Errorf("exec path = %q, want %q", exec.path, bin)
	}
	// The child must talk to the database this command was pointed at, not the
	// stale endpoint already in the environment.
	env := strings.Join(exec.env, "\n")
	for _, want := range []string{
		"SILPHIUM_ENDPOINT=ws://127.0.0.1:20180",
		"SILPHIUM_NAMESPACE=silphium",
		"SILPHIUM_DATABASE=main",
		"HOME=/tmp",
	} {
		if !strings.Contains(env, want) {
			t.Errorf("child env missing %q in:\n%s", want, env)
		}
	}
	if strings.Contains(env, "ws://stale:20180") {
		t.Errorf("child env kept the stale endpoint:\n%s", env)
	}
	// The old process did not migrate: that is the point of the exec.
	if db.applyCalls != 0 {
		t.Errorf("the old process applied the schema %d times", db.applyCalls)
	}
}

// TestUpdateExecFailureSaysSchemaWasNotMigrated: when the new binary cannot
// start, the message names the installed version and the manual command, and
// the binary is NOT rolled back.
func TestUpdateExecFailureSaysSchemaWasNotMigrated(t *testing.T) {
	body := "#!/bin/sh\necho 9.9.9\n"
	asset := releaseTarball(t, body)
	r := newFakeRelease(t, asset, releaseChecksums(releaseAsset(), asset))
	bin := fakeBinary(t)

	var out bytes.Buffer
	var exec argvRecorder
	exec.err = fmt.Errorf("exec format error")
	updater := runner(&out, bin, &exec, &fakeSchemaStore{})
	updater.Client = r.server.Client()
	opts := updateOptions{Binary: true, Schema: true, BaseURL: r.server.URL, DB: defaultDB()}
	err := updater.run(context.Background(), opts)
	if err == nil {
		t.Fatal("err = nil, want the failed exec to surface")
	}
	for _, want := range []string{"二进制已更新到 " + testVersion, "schema 未迁移", "silphium update --schema"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output missing %q in:\n%s", want, out.String())
		}
	}
	if got, _ := os.ReadFile(bin); string(got) != body {
		t.Errorf("binary = %q, want it left at the new version", got)
	}
}

// TestUpdateBinaryOnlyDoesNotMigrate: --binary stops after the replacement.
func TestUpdateBinaryOnlyDoesNotMigrate(t *testing.T) {
	asset := releaseTarball(t, "#!/bin/sh\necho 9.9.9\n")
	r := newFakeRelease(t, asset, releaseChecksums(releaseAsset(), asset))
	bin := fakeBinary(t)
	db := &fakeSchemaStore{}

	var out bytes.Buffer
	var exec argvRecorder
	updater := runner(&out, bin, &exec, db)
	updater.Client = r.server.Client()
	opts := updateOptions{Binary: true, BaseURL: r.server.URL, DB: defaultDB()}
	if err := updater.run(context.Background(), opts); err != nil {
		t.Fatalf("run: %v\n%s", err, out.String())
	}
	if exec.called {
		t.Errorf("--binary ran exec: %v", exec.argv)
	}
	if db.applyCalls != 0 {
		t.Errorf("--binary applied the schema %d times", db.applyCalls)
	}
}

// TestUpdateSchemaOnlyAppliesInProcess: --schema with no binary work calls
// ApplySchema and reports the status, without touching the network or exec.
func TestUpdateSchemaOnlyAppliesInProcess(t *testing.T) {
	bin := fakeBinary(t)
	db := &fakeSchemaStore{applied: 42, status: store.SchemaStatus{MissingFields: []string{"turn.memories"}}}

	var out bytes.Buffer
	var exec argvRecorder
	updater := runner(&out, bin, &exec, db)
	opts := updateOptions{Schema: true, DB: defaultDB()}
	if err := updater.run(context.Background(), opts); err != nil {
		t.Fatalf("run: %v\n%s", err, out.String())
	}
	if exec.called {
		t.Errorf("--schema ran exec: %v", exec.argv)
	}
	if db.applyCalls != 1 || db.statusCalls == 0 {
		t.Errorf("applyCalls = %d statusCalls = %d, want one apply and a status read", db.applyCalls, db.statusCalls)
	}
	for _, want := range []string{"应用", "共 42 条语句", "schema: 已应用"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output missing %q in:\n%s", want, out.String())
		}
	}
}

// TestUpdateSchemaFailureKeepsBinaryAndReports: a failed ApplySchema is
// reported with the database's verdict, and the binary is not touched.
func TestUpdateSchemaFailureKeepsBinaryAndReports(t *testing.T) {
	bin := fakeBinary(t)
	db := &fakeSchemaStore{
		applied:  7,
		applyErr: fmt.Errorf("schema/0011_turn_context.surql 第 3 条语句失败: boom"),
		status:   store.SchemaStatus{MissingFields: []string{"turn.memories"}},
	}

	var out bytes.Buffer
	var exec argvRecorder
	updater := runner(&out, bin, &exec, db)
	opts := updateOptions{Schema: true, DB: defaultDB()}
	err := updater.run(context.Background(), opts)
	if err == nil {
		t.Fatal("err = nil, want the migration failure to surface")
	}
	for _, want := range []string{"迁移失败", "0011_turn_context.surql", "doctor: 连通性 OK", "4.0.2", "turn.memories", "重跑: silphium update --schema"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output missing %q in:\n%s", want, out.String())
		}
	}
	if got, _ := os.ReadFile(bin); string(got) != "old" {
		t.Errorf("binary = %q, want it untouched", got)
	}
}

// TestUpdateJSONKeepsStdoutClean: --json emits exactly one object on stdout and
// routes progress to stderr.
func TestUpdateJSONKeepsStdoutClean(t *testing.T) {
	asset := releaseTarball(t, "#!/bin/sh\necho 9.9.9\n")
	r := newFakeRelease(t, asset, releaseChecksums(releaseAsset(), asset))
	bin := fakeBinary(t)
	db := &fakeSchemaStore{}

	var stdout, stderr bytes.Buffer
	var exec argvRecorder
	updater := runner(&stdout, bin, &exec, db)
	updater.Client = r.server.Client()
	updater.Err = &stderr
	updater.JSON = true
	opts := updateOptions{Check: true, Binary: true, Schema: true, JSON: true, BaseURL: r.server.URL, DB: defaultDB()}
	if err := updater.run(context.Background(), opts); err != nil {
		t.Fatalf("run: %v", err)
	}

	var report updateReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("stdout is not one JSON object: %v\n%s", err, stdout.String())
	}
	if !report.Checked || report.UpToDate {
		t.Errorf("report = %+v, want a check report", report.Result)
	}
	if report.Schema == nil || report.Schema.Endpoint != defaultDB().Endpoint {
		t.Errorf("schema = %+v, want the checked database", report.Schema)
	}
	if !strings.Contains(stderr.String(), "计划:") {
		t.Errorf("stderr = %q, want the progress lines", stderr.String())
	}
}

// TestUpdateExecJSONCarriesTheBinaryReport: the child's JSON describes the whole
// update, so the installed version travels in the environment.
func TestUpdateExecJSONCarriesTheBinaryReport(t *testing.T) {
	asset := releaseTarball(t, "#!/bin/sh\necho 9.9.9\n")
	r := newFakeRelease(t, asset, releaseChecksums(releaseAsset(), asset))
	bin := fakeBinary(t)

	var out bytes.Buffer
	var exec argvRecorder
	updater := runner(&out, bin, &exec, &fakeSchemaStore{})
	updater.Client = r.server.Client()
	updater.JSON = true
	opts := updateOptions{Binary: true, Schema: true, JSON: true, BaseURL: r.server.URL, DB: defaultDB()}
	if err := updater.run(context.Background(), opts); err != nil {
		t.Fatalf("run: %v", err)
	}
	if !exec.called {
		t.Fatal("exec was not called")
	}
	joined := strings.Join(exec.argv, " ")
	if !strings.Contains(joined, "--json") {
		t.Errorf("argv = %v, want --json forwarded", exec.argv)
	}
	var carried string
	for _, entry := range exec.env {
		if strings.HasPrefix(entry, binaryReportEnv+"=") {
			carried = strings.TrimPrefix(entry, binaryReportEnv+"=")
		}
	}
	if carried == "" {
		t.Fatal("binary report was not passed to the child")
	}
	var res struct {
		Target    string `json:"target"`
		Installed string `json:"installed"`
	}
	if err := json.Unmarshal([]byte(carried), &res); err != nil {
		t.Fatalf("binary report is not JSON: %v", err)
	}
	if res.Target != testVersion || res.Installed != bin {
		t.Errorf("carried result = %+v, want target %s installed %s", res, testVersion, bin)
	}
}

// TestUpdateChildInheritsTheBinaryReport: the exec'd `update --schema --json`
// prints one object that still names the binary the parent installed.
func TestUpdateChildInheritsTheBinaryReport(t *testing.T) {
	bin := fakeBinary(t)
	parent := updateReport{Result: update.Result{
		Current: "1.0.0", Latest: testVersion, Target: testVersion,
		Asset: releaseAsset(), Installed: bin, Backup: bin + ".bak-1.0.0",
		Source: "https://example.invalid/silphium",
	}}
	raw, err := json.Marshal(parent.Result)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var out, stderr bytes.Buffer
	updater := runner(&out, bin, &argvRecorder{}, &fakeSchemaStore{applied: 3})
	updater.Err = &stderr
	updater.JSON = true
	updater.LookupEnv = func(key string) (string, bool) {
		if key == binaryReportEnv {
			return string(raw), true
		}
		return "", false
	}
	opts := updateOptions{Schema: true, JSON: true, DB: defaultDB()}
	if err := updater.run(context.Background(), opts); err != nil {
		t.Fatalf("run: %v", err)
	}
	var report updateReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("stdout is not one JSON object: %v\n%s", err, out.String())
	}
	if report.Installed != bin || report.Target != testVersion {
		t.Errorf("report = %+v, want the parent's installed binary", report.Result)
	}
	if report.Schema == nil || !report.Schema.Ready {
		t.Errorf("schema = %+v, want a ready verdict", report.Schema)
	}
}

// withVersion swaps the running version for the duration of a test and returns
// the restore function. The package-level `version` is main.version, stamped by
// -ldflags at release time.
func withVersion(v string) func() {
	previous := version
	version = v
	return func() { version = previous }
}

// TestUpdateCheckBinaryOnlySkipsTheDatabase: --binary narrows --check too, so a
// binary question is never failed by an unreachable database.
func TestUpdateCheckBinaryOnlySkipsTheDatabase(t *testing.T) {
	asset := releaseTarball(t, "#!/bin/sh\necho 9.9.9\n")
	r := newFakeRelease(t, asset, releaseChecksums(releaseAsset(), asset))
	bin := fakeBinary(t)

	var out bytes.Buffer
	var exec argvRecorder
	updater := runner(&out, bin, &exec, nil) // nil store: opening one would fail
	updater.Client = r.server.Client()
	opts := updateOptions{Check: true, Binary: true, BaseURL: r.server.URL, DB: defaultDB()}
	if err := updater.run(context.Background(), opts); err != nil {
		t.Fatalf("run: %v\n%s", err, out.String())
	}
	if strings.Contains(out.String(), "schema:") {
		t.Errorf("--binary --check consulted the schema:\n%s", out.String())
	}
	if strings.Contains(out.String(), "计划: 用新二进制迁移 schema") {
		t.Errorf("--binary --check promised a schema migration:\n%s", out.String())
	}
}

// TestUpdateUpToDateFallsThroughToSchema: when the binary is already current
// there is nothing to exec — the running code is the released code — so the
// schema is migrated in-process.
func TestUpdateUpToDateFallsThroughToSchema(t *testing.T) {
	asset := releaseTarball(t, "#!/bin/sh\necho 9.9.9\n")
	r := newFakeRelease(t, asset, releaseChecksums(releaseAsset(), asset))
	bin := fakeBinary(t)
	db := &fakeSchemaStore{applied: 5}

	var out bytes.Buffer
	var exec argvRecorder
	updater := runner(&out, bin, &exec, db)
	updater.Client = r.server.Client()
	// The running version is the release, so update.Run reports up to date and
	// nothing is downloaded or replaced.
	restoreVersion := withVersion(testVersion)
	defer restoreVersion()
	opts := updateOptions{Binary: true, Schema: true, Version: testVersion, BaseURL: r.server.URL, DB: defaultDB()}
	if err := updater.run(context.Background(), opts); err != nil {
		t.Fatalf("run: %v\n%s", err, out.String())
	}
	if exec.called {
		t.Errorf("an up-to-date binary ran exec: %v", exec.argv)
	}
	if db.applyCalls != 1 {
		t.Errorf("applyCalls = %d, want the schema applied in-process", db.applyCalls)
	}
	if got, _ := os.ReadFile(bin); string(got) != "old" {
		t.Errorf("binary = %q, want it untouched", got)
	}
}

// TestUpdateSchemaOnlyIgnoresVersion: --version belongs to the binary half; a
// schema run must not start resolving releases because a version was passed.
func TestUpdateSchemaOnlyIgnoresVersion(t *testing.T) {
	bin := fakeBinary(t)
	db := &fakeSchemaStore{applied: 2}

	var out bytes.Buffer
	var exec argvRecorder
	updater := runner(&out, bin, &exec, db)
	opts := updateOptions{Schema: true, Version: testVersion, DB: defaultDB()}
	if err := updater.run(context.Background(), opts); err != nil {
		t.Fatalf("run: %v\n%s", err, out.String())
	}
	if exec.called {
		t.Errorf("--schema ran exec: %v", exec.argv)
	}
	if db.applyCalls != 1 {
		t.Errorf("applyCalls = %d, want one apply", db.applyCalls)
	}
}
