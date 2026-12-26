package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	root "github.com/eomecon/silphium"
	"github.com/eomecon/silphium/internal/store"
	"github.com/eomecon/silphium/internal/update"
)

// binaryReportEnv carries the binary half of the report across the exec that
// finishes an update. `silphium update` replaces the binary, then hands the
// process over to it; the new process is the one that prints the final JSON, so
// without this it would not know what the parent installed. The value is the
// parent's update.Result as JSON.
const binaryReportEnv = "SILPHIUM_UPDATE_BINARY_REPORT"

// updateOptions is one `silphium update` invocation after flag parsing.
type updateOptions struct {
	Check          bool
	Binary         bool
	Schema         bool
	AllowDowngrade bool
	JSON           bool
	Repo           string
	BaseURL        string
	Version        string
	DB             store.Config
}

// updateRunner is the command's view of the world. Every side effect a test
// cannot have (the release network, the running process, the environment) is a
// field, so the whole command runs against a fake release server and a stub exec
// without a database or a self-replacement.
type updateRunner struct {
	Out        io.Writer
	Err        io.Writer
	Client     *http.Client
	Executable func() (string, error)
	Environ    func() []string
	LookupEnv  func(string) (string, bool)
	Exec       func(path string, argv, env []string) error
	// Open is how the schema half reaches a database; nil means store.Open. A
	// test substitutes a fake here to exercise the migration report without a
	// server.
	Open func(ctx context.Context, cfg store.Config) (schemaStore, error)
	// JSON keeps stdout for the single result object: progress lines go to
	// stderr instead.
	JSON bool
}

// schemaStore is the slice of store.Store the schema half uses. ApplySchema and
// SchemaStatus are called, never reimplemented.
type schemaStore interface {
	ApplySchema(ctx context.Context) (int, error)
	SchemaStatus(ctx context.Context) (store.SchemaStatus, error)
	// Health and Version feed the doctor snapshot printed when a migration
	// fails: the same three lines `silphium doctor` opens with.
	Health(ctx context.Context) error
	Version(ctx context.Context) (string, error)
	Close(ctx context.Context) error
}

// schemaReport is the schema half of the JSON output.
type schemaReport struct {
	Endpoint          string   `json:"endpoint"`
	Namespace         string   `json:"namespace"`
	Database          string   `json:"database"`
	Ready             bool     `json:"ready"`
	Migrations        int      `json:"migrations"`
	MissingTables     []string `json:"missing_tables,omitempty"`
	MissingAnalyzers  []string `json:"missing_analyzers,omitempty"`
	MissingIndexes    []string `json:"missing_indexes,omitempty"`
	MissingFields     []string `json:"missing_fields,omitempty"`
	GapMigrations     []string `json:"gap_migrations,omitempty"`
	AppliedStatements int      `json:"applied_statements,omitempty"`
}

// updateReport is the JSON shape: update.Result's fields flattened, plus the
// schema half and the failure when there is one.
type updateReport struct {
	update.Result
	Schema   *schemaReport `json:"schema,omitempty"`
	Warnings []string      `json:"warnings,omitempty"`
	Error    string        `json:"error,omitempty"`
}

// runUpdate is the `silphium update` entry point.
func runUpdate(args []string) error {
	fs := newFlagSet("update")
	db := registerDBFlags(fs)
	check := fs.Bool("check", false, "只报告当前/最新版本、schema 状态和将要做的事，不写任何东西")
	onlyBinary := fs.Bool("binary", false, "只替换二进制，不迁移 schema")
	onlySchema := fs.Bool("schema", false, "只迁移 schema，不替换二进制")
	repo := fs.String("repo", "", "发布源: github, gitee 或 gitcode（默认按出口地区探测）")
	baseURL := fs.String("base-url", "", "发布根地址，优先级高于 --repo（默认按出口地区探测）")
	version := fs.String("version", "", "要安装的版本，如 0.3.0（默认最新发布）")
	allowDowngrade := fs.Bool("allow-downgrade", false, "允许安装比当前旧的版本")
	asJSON := fs.Bool("json", false, "输出结构化 JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}

	// --binary alone and --schema alone each narrow the run; naming both (or
	// neither) is the documented default: replace the binary, then migrate.
	binary, schema := true, true
	if *onlyBinary || *onlySchema {
		binary, schema = *onlyBinary, *onlySchema
	}

	r := updateRunner{
		Out:        os.Stdout,
		Err:        os.Stderr,
		Client:     http.DefaultClient,
		Executable: os.Executable,
		Environ:    os.Environ,
		LookupEnv:  os.LookupEnv,
		Exec:       replaceProcess,
		JSON:       *asJSON,
	}
	return r.run(context.Background(), updateOptions{
		Check:          *check,
		Binary:         binary,
		Schema:         schema,
		AllowDowngrade: *allowDowngrade,
		JSON:           *asJSON,
		Repo:           *repo,
		BaseURL:        *baseURL,
		Version:        *version,
		DB:             db.config(),
	})
}

// run performs the requested halves in the one safe order: binary first, then
// schema. The schema half always runs on the binary that is on disk, so a new
// migration is applied by the code that carries it — the running process is the
// old code and cannot apply migrations it does not embed.
func (r updateRunner) run(ctx context.Context, o updateOptions) error {
	report := updateReport{}
	var warnings []string

	if o.Binary {
		base, err := r.releaseBase(ctx, o.Repo, o.BaseURL)
		if err != nil {
			return r.fail(report, o, warnings, err)
		}
		warnInsecureBaseURL(r.Err, base)

		executable, err := r.Executable()
		if err != nil {
			return r.fail(report, o, warnings, fmt.Errorf("定位当前二进制失败: %w", err))
		}
		res, err := update.Run(ctx, update.Options{
			Client:         r.Client,
			BaseURL:        base,
			Version:        o.Version,
			Check:          o.Check,
			AllowDowngrade: o.AllowDowngrade,
		}, version, executable)
		if err != nil {
			return r.fail(report, o, warnings, err)
		}
		report.Result = res
		r.printBinary(res, o)
	} else if o.Schema {
		// The schema-only run is also how the exec'd child of a full update
		// starts. It had no binary half of its own, but the parent's report
		// travels in the environment so one JSON object describes the whole
		// thing.
		report.Result = r.inheritedResult()
	}

	if o.Check {
		if o.Schema {
			status, err := r.inspectSchema(ctx, o.DB)
			if err != nil {
				// --check must still answer the binary question: an unreachable
				// database is a warning, not a failed update.
				warnings = append(warnings, fmt.Sprintf("schema: 无法检查（%v）", err))
			} else {
				report.Schema = schemaSnapshot(o.DB, status)
				r.printSchemaCheck(o.DB, status)
			}
		}
		return r.finish(report, o, warnings)
	}

	// A replaced binary means this process still runs the old code: hand over
	// to the new executable and let it apply the migrations it carries. An
	// up-to-date binary falls through instead, because the running code is then
	// the released code and the migration is the same work without an exec.
	if o.Binary && report.Installed != "" {
		if !o.Schema {
			return r.finish(report, o, warnings)
		}
		return r.handOver(report, o)
	}

	if o.Schema {
		rep, err := r.applySchema(ctx, o)
		report.Schema = &rep
		if err != nil {
			return r.fail(report, o, warnings, err)
		}
	}
	return r.finish(report, o, warnings)
}

// inheritedResult reads what the parent process installed, so the exec'd child's
// report describes the whole update rather than only its schema half.
func (r updateRunner) inheritedResult() update.Result {
	if r.LookupEnv == nil {
		return update.Result{}
	}
	raw, ok := r.LookupEnv(binaryReportEnv)
	if !ok {
		return update.Result{}
	}
	var res update.Result
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		return update.Result{}
	}
	return res
}

// handOver replaces this process with the freshly installed binary, asking it to
// migrate the schema. It returns only when the new process could not start, in
// which case the binary has already moved but the schema has not.
//
// The new process is aimed at the same real file that was replaced and given
// this command's resolved connection settings, so the schema step writes to the
// database the user pointed at rather than the defaults. The version it names is
// the one just installed: the child finds its own version current, downloads
// nothing, and goes straight to ApplySchema.
func (r updateRunner) handOver(report updateReport, o updateOptions) error {
	release := report.Target
	r.line("用新二进制迁移 schema…")

	argv := []string{report.Installed, "update", "--schema", "--version", release}
	if o.JSON {
		argv = append(argv, "--json")
	}
	env := mergeEnv(r.Environ(), dbEnv(o.DB))
	if o.JSON {
		if raw, err := json.Marshal(report.Result); err == nil {
			env = mergeEnv(env, []string{binaryReportEnv + "=" + string(raw)})
		}
	}
	if err := r.Exec(report.Installed, argv, env); err != nil {
		r.line("二进制已更新到 %s，但 schema 未迁移；请手动运行: silphium update --schema", release)
		return r.fail(report, o, nil, fmt.Errorf("启动新二进制迁移 schema 失败: %w", err))
	}
	return nil
}

// releaseBase decides which release root this run reads from. An explicit root
// wins over --repo, which wins over the region probe; naming a root and a repo
// together is refused, because they spell different hosts and either pick would
// silently ignore what the caller wrote.
//
// The probe is best effort. A machine whose egress cannot reach ipinfo.io — a
// blocked host, a proxy, a slow network — is ordinary, and failing an upgrade
// over it would be worse than downloading from GitHub, which is where this
// command points by default.
func (r updateRunner) releaseBase(ctx context.Context, repo, flagBase string) (string, error) {
	base := strings.TrimSpace(flagBase)
	fromEnv := false
	if base == "" && r.LookupEnv != nil {
		if v, ok := r.LookupEnv("SILPHIUM_BASE_URL"); ok && strings.TrimSpace(v) != "" {
			base, fromEnv = strings.TrimSpace(v), true
		}
	}
	if base != "" && repo != "" {
		name := "--base-url"
		if fromEnv {
			name = "SILPHIUM_BASE_URL"
		}
		return "", fmt.Errorf("%s 和 --repo 都指定了发布源；只保留一个", name)
	}
	if repo != "" {
		resolved, ok := update.BaseURLForRepo(repo)
		if !ok {
			return "", fmt.Errorf("--repo 只能是: %s", strings.Join(update.Repos(), ", "))
		}
		return resolved, nil
	}
	if base != "" {
		return base, nil
	}
	if region, err := update.DetectRegion(ctx, r.client()); err == nil && region == update.RegionChina {
		gitee, _ := update.BaseURLForRepo(update.RepoGitee)
		return gitee, nil
	}
	return update.DefaultBaseURL, nil
}

func (r updateRunner) client() *http.Client {
	if r.Client != nil {
		return r.Client
	}
	return http.DefaultClient
}

// open is how the schema half reaches a database.
func (r updateRunner) open(ctx context.Context, cfg store.Config) (schemaStore, error) {
	if r.Open != nil {
		return r.Open(ctx, cfg)
	}
	return store.Open(ctx, cfg)
}

// inspectSchema reads the live schema without writing.
func (r updateRunner) inspectSchema(ctx context.Context, cfg store.Config) (store.SchemaStatus, error) {
	s, err := r.open(ctx, cfg)
	if err != nil {
		return store.SchemaStatus{}, err
	}
	defer func() { _ = s.Close(ctx) }()
	return s.SchemaStatus(ctx)
}

// applySchema runs the embedded migrations through the binary now on disk and
// re-reads the status for the final verdict.
func (r updateRunner) applySchema(ctx context.Context, o updateOptions) (schemaReport, error) {
	rep := schemaReport{
		Endpoint:   o.DB.Endpoint,
		Namespace:  o.DB.Namespace,
		Database:   o.DB.Database,
		Migrations: embeddedMigrationCount(),
	}

	s, err := r.open(ctx, o.DB)
	if err != nil {
		return rep, err
	}
	defer func() { _ = s.Close(ctx) }()

	applied, applyErr := s.ApplySchema(ctx)
	rep.AppliedStatements = applied
	status, statusErr := s.SchemaStatus(ctx)
	if statusErr == nil {
		fillSchema(&rep, status)
	}

	if applyErr != nil {
		// Say where the migration stopped and what the database still lacks.
		// The binary stays at the new version: rolling it back would put an old
		// binary in front of a half-migrated schema and make the next diagnosis
		// harder, not easier.
		// The failing file and statement go first; main prints the full
		// ApplySchema error (file, statement text and database message) to
		// stderr right after, so it is not repeated here.
		r.line("schema: 迁移失败（%s）", firstLine(applyErr.Error()))
		r.printDoctor(ctx, s, o.DB, status, statusErr)
		r.line("二进制保持在新版本；修好上面的问题后重跑: silphium update --schema")
		return rep, applyErr
	}

	r.line("schema: 应用 %d 个迁移文件，共 %d 条语句", rep.Migrations, applied)
	if statusErr != nil {
		// Applying succeeded but the verdict could not be read: report the read
		// failure, because "unknown" is not the same as "ready".
		return rep, fmt.Errorf("迁移已执行，但读取 schema 状态失败: %w", statusErr)
	}
	r.line("%s", status.Describe(o.DB.Endpoint, o.DB.Namespace, o.DB.Database))
	if !status.Ready() {
		r.printDoctor(ctx, s, o.DB, status, nil)
		return rep, errors.New("迁移已执行，但 schema 仍不完整")
	}
	return rep, nil
}

// firstLine is an error's opening line: ApplySchema's message puts the file
// and statement on line one and the offending SQL on line two.
func firstLine(text string) string {
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		return text[:i]
	}
	return text
}

// printDoctor renders what `silphium doctor` would say about this database,
// after a failed migration: connectivity, server version and the schema verdict.
// It is the same information the user would collect by hand before reporting the
// failure, printed where the failure is.
func (r updateRunner) printDoctor(ctx context.Context, s schemaStore, cfg store.Config, status store.SchemaStatus, statusErr error) {
	r.line("doctor: 地址 %s（ns=%s db=%s）", cfg.Endpoint, cfg.Namespace, cfg.Database)
	if err := s.Health(ctx); err != nil {
		r.line("doctor: 连通性 失败（%v）", err)
	} else {
		r.line("doctor: 连通性 OK")
		if version, err := s.Version(ctx); err == nil {
			r.line("doctor: 服务端版本 %s", version)
		}
	}
	if statusErr != nil {
		r.line("doctor: schema 状态读取失败（%v）", statusErr)
		return
	}
	r.line("doctor: %s", strings.TrimSpace(status.Describe(cfg.Endpoint, cfg.Namespace, cfg.Database)))
}

// printBinary reports one replacement (or its absence) in human terms.
func (r updateRunner) printBinary(res update.Result, o updateOptions) {
	switch {
	case res.UpToDate:
		r.line("二进制: 已是最新（%s），无需替换", res.Current)
		if o.Check {
			r.line("计划: 不替换二进制")
		}
	case o.Check:
		if res.VersionSkipped != "" {
			r.line("当前版本: %s，%s", res.Current, res.VersionSkipped)
		} else {
			r.line("当前版本: %s", res.Current)
		}
		r.line("最新版本: %s", res.Latest)
		r.line("发布源: %s", res.Source)
		if res.Downgrade {
			r.line("计划: 降级安装 %s → %s（已允许）", res.Current, res.Target)
		} else {
			r.line("计划: 替换二进制 %s → %s（%s）", res.Current, res.Target, res.Asset)
		}
		if o.Schema {
			r.line("计划: 用新二进制迁移 schema")
		}
	default:
		r.line("二进制: 已更新 %s → %s", res.Current, res.Target)
		if res.Backup != "" {
			r.line("备份: %s", res.Backup)
		}
		if res.Path != "" {
			r.line("符号链接保持不变: %s", res.Path)
		}
	}
}

// printSchemaCheck reports the schema gap without writing.
func (r updateRunner) printSchemaCheck(cfg store.Config, status store.SchemaStatus) {
	where := fmt.Sprintf("%s ns=%s db=%s", cfg.Endpoint, cfg.Namespace, cfg.Database)
	if status.Ready() {
		r.line("schema: 已应用（%s），无需迁移", where)
		return
	}
	gap := gapMigrations(status)
	if len(gap) > 0 {
		r.line("schema: 未应用（%s），按状态看缺 %s 引入的定义", where, strings.Join(gap, ", "))
	} else {
		r.line("schema: 未应用（%s）", where)
	}
	if line := missingLine(status); line != "" {
		r.line("  缺少: %s", line)
	}
	r.line("本二进制共 %d 个迁移文件；运行 silphium update --schema 补齐", embeddedMigrationCount())
}

// missingLine flattens a status into one comma-separated list, empty when
// nothing is missing.
func missingLine(status store.SchemaStatus) string {
	var parts []string
	appendAll := func(label string, items []string) {
		for _, item := range items {
			parts = append(parts, label+item)
		}
	}
	appendAll("表 ", status.MissingTables)
	appendAll("analyzer ", status.MissingAnalyzers)
	appendAll("索引 ", status.MissingIndexes)
	appendAll("字段 ", status.MissingFields)
	return strings.Join(parts, ", ")
}

// schemaSnapshot turns a live status into the JSON half.
func schemaSnapshot(cfg store.Config, status store.SchemaStatus) *schemaReport {
	rep := &schemaReport{
		Endpoint:   cfg.Endpoint,
		Namespace:  cfg.Namespace,
		Database:   cfg.Database,
		Migrations: embeddedMigrationCount(),
	}
	fillSchema(rep, status)
	return rep
}

func fillSchema(rep *schemaReport, status store.SchemaStatus) {
	rep.Ready = status.Ready()
	rep.MissingTables = status.MissingTables
	rep.MissingAnalyzers = status.MissingAnalyzers
	rep.MissingIndexes = status.MissingIndexes
	rep.MissingFields = status.MissingFields
	rep.GapMigrations = gapMigrations(status)
}

// finish emits the JSON result and returns nil: the run itself succeeded.
func (r updateRunner) finish(report updateReport, o updateOptions, warnings []string) error {
	report.Warnings = append(report.Warnings, warnings...)
	for _, w := range warnings {
		r.line("%s", w)
	}
	if o.JSON {
		return r.emit(report)
	}
	if o.Check {
		r.line("（--check 不写任何东西）")
	}
	return nil
}

// fail reports a failure in the requested format and returns err, so the caller
// exits non-zero and main prints the message to stderr.
func (r updateRunner) fail(report updateReport, o updateOptions, warnings []string, err error) error {
	report.Error = err.Error()
	report.Warnings = append(report.Warnings, warnings...)
	for _, w := range warnings {
		r.line("%s", w)
	}
	if o.JSON {
		if emitErr := r.emit(report); emitErr != nil {
			return emitErr
		}
	}
	return err
}

func (r updateRunner) emit(report updateReport) error {
	enc := json.NewEncoder(r.Out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(report); err != nil {
		return fmt.Errorf("输出 JSON 失败: %w", err)
	}
	return nil
}

// line writes one progress line. In JSON mode it goes to stderr, so stdout stays
// exactly one JSON object.
func (r updateRunner) line(format string, args ...any) {
	w := r.Out
	if r.JSON && r.Err != nil {
		w = r.Err
	}
	_, _ = fmt.Fprintf(w, format+"\n", args...)
}

// dbEnv spells the resolved connection settings as the environment variables the
// child process reads, so the schema step talks to the database this command was
// pointed at rather than the defaults.
func dbEnv(cfg store.Config) []string {
	return []string{
		"SILPHIUM_ENDPOINT=" + cfg.Endpoint,
		"SILPHIUM_USER=" + cfg.Username,
		"SILPHIUM_PASS=" + cfg.Password,
		"SILPHIUM_NAMESPACE=" + cfg.Namespace,
		"SILPHIUM_DATABASE=" + cfg.Database,
	}
}

// mergeEnv replaces the keys override names, keeping everything else (notably a
// SILPHIUM_BASE_URL the schema step does not need but must not lose).
func mergeEnv(env, override []string) []string {
	keys := make(map[string]bool, len(override))
	for _, entry := range override {
		key, _, _ := strings.Cut(entry, "=")
		keys[key] = true
	}
	merged := make([]string, 0, len(env)+len(override))
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		if keys[key] {
			continue
		}
		merged = append(merged, entry)
	}
	return append(merged, override...)
}

// embeddedMigrationCount is how many numbered schema files this binary carries.
// It is the ceiling of what one `--schema` run can apply.
func embeddedMigrationCount() int {
	migrations, err := root.Migrations()
	if err != nil {
		return 0
	}
	return len(migrations)
}

// gapMigrations names the schema files that define what the database is
// missing, in file order: "0002, 0011" rather than a bare item count. The
// mapping is a text search over the embedded migrations — the only ledger that
// exists, since ApplySchema records nothing per file — and an object defined by
// two files lists both, which is honest about the uncertainty.
func gapMigrations(status store.SchemaStatus) []string {
	migrations, err := root.Migrations()
	if err != nil {
		return nil
	}
	// needles hold the definition fragments a missing object leaves behind.
	var needles []string
	for _, table := range status.MissingTables {
		needles = append(needles, "TABLE IF NOT EXISTS "+table+" ", "TABLE IF NOT EXISTS "+table+";")
	}
	for _, analyzer := range status.MissingAnalyzers {
		needles = append(needles, "ANALYZER IF NOT EXISTS "+analyzer+" ")
	}
	for _, index := range status.MissingIndexes {
		table, name, ok := strings.Cut(index, ".")
		if !ok {
			continue
		}
		needles = append(needles, "INDEX IF NOT EXISTS "+name+" ON "+table+" ")
	}
	for _, field := range status.MissingFields {
		table, name, ok := strings.Cut(field, ".")
		if !ok {
			continue
		}
		needles = append(needles, "FIELD IF NOT EXISTS "+name+" ON "+table+" ",
			"FIELD OVERWRITE "+name+" ON "+table+" ")
	}
	if len(needles) == 0 {
		return nil
	}

	var gap []string
	for _, migration := range migrations {
		for _, needle := range needles {
			if strings.Contains(migration.SQL, needle) {
				gap = append(gap, migrationVersion(migration.Name))
				break
			}
		}
	}
	return gap
}

// migrationVersion is the numeric prefix of an embedded file name, e.g. "0011"
// for "schema/0011_turn_context.surql".
func migrationVersion(name string) string {
	base := name[strings.LastIndex(name, "/")+1:]
	if i := strings.IndexByte(base, '_'); i >= 0 {
		return base[:i]
	}
	return base
}

// warnInsecureBaseURL writes one line to stderr when the release root is plain
// http outside the loopback interface. checksums.txt and the asset come from that
// same origin, so anyone on the path can replace both consistently; saying so is
// the only defence the client has.
func warnInsecureBaseURL(w io.Writer, base string) {
	if w == nil {
		return
	}
	u, err := url.Parse(base)
	if err != nil || !strings.EqualFold(u.Scheme, "http") {
		return
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || host == "127.0.0.1" || host == "::1" || strings.HasSuffix(host, ".localhost") {
		return
	}
	_, _ = fmt.Fprintf(w, "silphium update: warning: 发布源 %s 使用明文 http；checksums.txt 与安装包同源，可被一起替换\n", base)
}
