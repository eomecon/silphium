package access

import (
	"errors"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/sqlpolicy"
)

func TestAnalyzeSQLClassification(t *testing.T) {
	cases := []struct {
		name    string
		engine  string
		query   string
		effect  string
		norm    string
		wantErr bool
	}{
		{
			name: "select literal keyword", engine: EnginePostgres,
			query:  "SELECT id FROM users WHERE name = 'drop'",
			effect: EffectRead, norm: "select id from users where name = ?",
		},
		{
			name: "cte read", engine: EnginePostgres,
			query:  "WITH x AS (SELECT 1) SELECT * FROM x",
			effect: EffectRead, norm: "with x as ( select ? ) select * from x",
		},
		{
			name: "cte delete", engine: EnginePostgres,
			query:  "WITH x AS (DELETE FROM users RETURNING *) SELECT * FROM x",
			effect: EffectDestructive,
		},
		{
			name: "for update is write", engine: EnginePostgres,
			query:  "SELECT * FROM users FOR UPDATE",
			effect: EffectWrite,
		},
		{
			name: "select into is write", engine: EnginePostgres,
			query:  "SELECT * INTO backup FROM users",
			effect: EffectWrite,
		},
		{
			name: "select into outfile destructive", engine: EngineMySQL,
			query:  "SELECT * INTO OUTFILE '/tmp/x' FROM users",
			effect: EffectDestructive,
		},
		{
			name: "insert write", engine: EngineMySQL,
			query:  "INSERT INTO users (id) VALUES (1)",
			effect: EffectWrite, norm: "insert into users ( id ) values ( ? )",
		},
		{
			name: "update write", engine: EngineMySQL,
			query:  "UPDATE users SET name = 'x' WHERE id = 1",
			effect: EffectWrite,
		},
		{
			name: "drop destructive", engine: EnginePostgres,
			query:  "DROP TABLE users",
			effect: EffectDestructive,
		},
		{
			name: "delete destructive", engine: EnginePostgres,
			query:  "DELETE FROM users",
			effect: EffectDestructive,
		},
		{
			name: "quoted identifier not keyword", engine: EnginePostgres,
			query:  `SELECT "delete" FROM users`,
			effect: EffectRead, norm: `select "delete" from users`,
		},
		{
			name: "mysql backtick identifier not keyword", engine: EngineMySQL,
			query:  "SELECT `update` FROM users",
			effect: EffectRead, norm: "select `update` from users",
		},
		{
			name: "dollar quoted literal", engine: EnginePostgres,
			query:  "SELECT $$drop table x$$",
			effect: EffectRead, norm: "select ?",
		},
		{
			name: "line comment stripped", engine: EnginePostgres,
			query:  "SELECT 1 -- drop\nFROM users",
			effect: EffectRead, norm: "select ? from users",
		},
		{
			name: "trailing semicolon allowed", engine: EnginePostgres,
			query:  "SELECT 1;",
			effect: EffectRead, norm: "select ?",
		},
		{
			name: "multi statement rejected", engine: EnginePostgres,
			query: "SELECT 1; DROP TABLE users", wantErr: true,
		},
		{
			name: "mysql dash comment bypass attempt rejected", engine: EngineMySQL,
			query: "SELECT 1--1; UPDATE users SET a = 1", wantErr: true,
		},
		{
			name: "executable comment rejected", engine: EngineMySQL,
			query: "SELECT 1 /*!50000 ; DROP TABLE users */", wantErr: true,
		},
		{
			name: "backslash escape rejected", engine: EngineMySQL,
			query: "SELECT 'a\\' ; DROP TABLE users; --'", wantErr: true,
		},
		{
			name: "unterminated literal rejected", engine: EnginePostgres,
			query: "SELECT 'abc", wantErr: true,
		},
		{
			name: "unknown statement is destructive (fail-closed)", engine: EnginePostgres,
			query: "FOO BAR", effect: EffectDestructive,
		},
		{
			name: "empty query rejected", engine: EnginePostgres,
			query: "   -- only comment\n", wantErr: true,
		},
		{
			name: "explain analyze delete is destructive", engine: EnginePostgres,
			query: "EXPLAIN ANALYZE DELETE FROM users", effect: EffectDestructive,
		},
		{
			name: "mysql show read", engine: EngineMySQL,
			query: "SHOW TABLES", effect: EffectRead, norm: "show tables",
		},
		{
			name: "postgres sleep destructive", engine: EnginePostgres,
			query: "SELECT pg_sleep(5) FROM users", effect: EffectDestructive,
		},
		{
			name: "postgres qualified read file destructive", engine: EnginePostgres,
			query: "SELECT pg_catalog.pg_read_file('/etc/passwd')", effect: EffectDestructive,
		},
		{
			name: "postgres quoted dangerous function destructive", engine: EnginePostgres,
			query: `SELECT "pg_sleep"(5)`, effect: EffectDestructive,
		},
		{
			name: "postgres set config write", engine: EnginePostgres,
			query: "SELECT set_config('work_mem', '1MB', false)", effect: EffectWrite,
		},
		{
			name: "mysql load file destructive", engine: EngineMySQL,
			query: "SELECT LOAD_FILE('/etc/passwd')", effect: EffectDestructive,
		},
		{
			name: "benign function stays read", engine: EnginePostgres,
			query: "SELECT lower(name) FROM users", effect: EffectRead,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := analyzeSQL(tc.engine, tc.query)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("analyzeSQL(%q) succeeded with %+v, want error", tc.query, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("analyzeSQL(%q): %v", tc.query, err)
			}
			if got.Effect != tc.effect {
				t.Fatalf("effect = %q, want %q (normalized=%q)", got.Effect, tc.effect, got.Normalized)
			}
			if tc.norm != "" && got.Normalized != tc.norm {
				t.Fatalf("normalized = %q, want %q", got.Normalized, tc.norm)
			}
		})
	}
}

func TestSQLPolicyPatterns(t *testing.T) {
	re, err := compileSQLPolicyPattern(`^select .* from users`)
	if err != nil {
		t.Fatal(err)
	}
	if !re.MatchString("SELECT * FROM users WHERE id = ?") {
		t.Fatal("case-insensitive pattern should match")
	}
	if _, err := compileSQLPolicyPattern(`(`); err == nil {
		t.Fatal("invalid regex should fail")
	}
	if !sqlpolicy.MatchPatterns([]string{`^select`, `^show`}, "show tables") {
		t.Fatal("MatchPatterns should match second pattern")
	}
}

func TestGrantValidationDB(t *testing.T) {
	base := Grant{Key: "g", TargetKey: "pg", Effect: EffectRead, QueryAllow: []string{`^select `}}
	if err := validateGrant(base, TargetKindDB); err != nil {
		t.Fatalf("valid DB grant rejected: %v", err)
	}
	if err := validateGrant(Grant{Key: "g", TargetKey: "pg", Effect: EffectRead}, TargetKindDB); err == nil {
		t.Fatal("DB grant without query_allow should be rejected")
	}
	if err := validateGrant(Grant{
		Key: "g", TargetKey: "pg", Effect: EffectRead,
		QueryAllow: []string{`^select`}, ArgvAllow: [][]string{{"ls"}},
	}, TargetKindDB); err == nil {
		t.Fatal("DB grant with SSH fields should be rejected")
	}
	if err := validateGrant(Grant{
		Key: "g", TargetKey: "pg", Effect: EffectRead,
		QueryAllow: []string{`(`},
	}, TargetKindDB); !errors.Is(err, ErrValidation) {
		t.Fatalf("invalid query_allow err = %v, want ErrValidation", err)
	}
	if err := validateGrant(Grant{
		Key: "g", TargetKey: "web", Effect: EffectRead,
		ArgvAllow: [][]string{{"ls"}}, QueryAllow: []string{`^select`},
	}, TargetKindSSH); !errors.Is(err, ErrValidation) {
		t.Fatalf("SSH grant with query_allow err = %v, want ErrValidation", err)
	}
}

func TestTargetAndAccountValidationDB(t *testing.T) {
	valid := Target{
		Key: "pg", Kind: TargetKindDB, Engine: EnginePostgres,
		Address: "127.0.0.1", Port: 5432, Database: "app",
	}
	if err := validateTarget(valid); err != nil {
		t.Fatalf("valid DB target rejected: %v", err)
	}
	// Non-sqlite engines may omit database (the driver picks its default).
	missingDB := valid
	missingDB.Database = ""
	if err := validateTarget(missingDB); err != nil {
		t.Fatalf("non-sqlite target without database rejected: %v", err)
	}
	// sqlite needs a database file path and no address/port.
	sqlite := Target{Key: "lite", Kind: TargetKindDB, Engine: EngineSQLite, Database: "/tmp/app.db"}
	if err := validateTarget(sqlite); err != nil {
		t.Fatalf("valid sqlite target rejected: %v", err)
	}
	sqliteNoDB := sqlite
	sqliteNoDB.Database = ""
	if err := validateTarget(sqliteNoDB); !errors.Is(err, ErrValidation) {
		t.Fatalf("sqlite without database err = %v, want ErrValidation", err)
	}
	badTLS := valid
	badTLS.TLSMode = "bogus"
	if err := validateTarget(badTLS); !errors.Is(err, ErrValidation) {
		t.Fatalf("bad tls_mode err = %v, want ErrValidation", err)
	}
	allEngines := []string{EngineMySQL, EnginePostgres, EngineClickHouse, EngineMSSQL, EngineSQLite, EngineSurrealDB, EngineTrino, EngineRedis}
	for _, engine := range allEngines {
		tgt := Target{Key: "db:" + engine, Kind: TargetKindDB, Engine: engine, Address: "10.0.0.1", Port: 5432, Database: "app"}
		if engine == EngineSQLite {
			tgt = Target{Key: "db:sqlite", Kind: TargetKindDB, Engine: engine, Database: "/tmp/app.db"}
		}
		if err := validateTarget(tgt); err != nil {
			t.Fatalf("engine %s target rejected: %v", engine, err)
		}
	}
	for _, alias := range []string{"pg", "postgresql", "mariadb", "sqlserver", "sqlite3"} {
		if normalizeDBEngine(alias) == "" {
			t.Fatalf("alias %q not normalized", alias)
		}
	}
	badEngine := valid
	badEngine.Engine = "oracle"
	if err := validateTarget(badEngine); !errors.Is(err, ErrValidation) {
		t.Fatalf("unsupported engine err = %v, want ErrValidation", err)
	}
	if err := validateAccountForTarget(Account{AuthType: AuthDBPassword}, TargetKindDB); err != nil {
		t.Fatalf("db_password account rejected for DB: %v", err)
	}
	if err := validateAccountForTarget(Account{AuthType: AuthPassword}, TargetKindDB); !errors.Is(err, ErrValidation) {
		t.Fatalf("ssh password account for DB err = %v, want ErrValidation", err)
	}
	if err := validateAccountForTarget(Account{AuthType: AuthDBToken}, TargetKindSSH); !errors.Is(err, ErrValidation) {
		t.Fatalf("db_token account for SSH err = %v, want ErrValidation", err)
	}
}

func baseDBPolicyInput() PolicyInput {
	return PolicyInput{
		Target: Target{
			Key: "pg", Kind: TargetKindDB, Engine: EnginePostgres,
			Address: "127.0.0.1", Port: 5432, Database: "app", Enabled: true,
		},
		Account: Account{
			Key: "reader", TargetKey: "pg", AuthType: AuthDBPassword,
			Username: "reader", SecretRef: "env://TEST_DB_PASSWORD", Enabled: true,
		},
		Grants: []Grant{{
			Key: "g-db-read", TargetKey: "pg", Effect: EffectRead,
			QueryAllow: []string{`^select .* from users`}, QueryDeny: []string{`pg_sleep|pg_terminate`},
			Enabled: true,
		}},
		Trace: TraceContext{Actor: "test", ProfileKey: "prod"},
		Request: ExecRequest{
			TargetKey: "pg", Query: "SELECT id FROM users WHERE id = 1", Effect: EffectRead,
		},
	}
}

func TestPolicyDBAllowsReadQuery(t *testing.T) {
	decision := Check(baseDBPolicyInput())
	if !decision.Allow || decision.RequiresApproval {
		t.Fatalf("decision = %+v, want allow", decision)
	}
	if decision.GrantKey != "g-db-read" {
		t.Fatalf("grant = %q", decision.GrantKey)
	}
	if !strings.Contains(decision.MatchedRule, "allow[0]") {
		t.Fatalf("matched rule = %q", decision.MatchedRule)
	}
}

func TestPolicyDBDeniesSQLNotAllowed(t *testing.T) {
	in := baseDBPolicyInput()
	in.Request.Query = "SHOW TABLES"
	in.Request.Effect = ""
	decision := Check(in)
	if decision.Allow {
		t.Fatal("query outside query_allow should be denied")
	}
}

func TestPolicyDBDeniesQueryDenyPattern(t *testing.T) {
	in := baseDBPolicyInput()
	in.Grants[0].QueryDeny = []string{`from users`}
	in.Request.Query = "SELECT id FROM users WHERE id = 1"
	decision := Check(in)
	if decision.Allow || !strings.Contains(decision.Reason, "query_deny") {
		t.Fatalf("decision = %+v, want query_deny", decision)
	}
}

func TestPolicyDBDeniesLowerGrantEffect(t *testing.T) {
	in := baseDBPolicyInput()
	in.Grants[0].QueryAllow = []string{`^update users`}
	in.Request.Query = "UPDATE users SET name = 'x' WHERE id = 1"
	in.Request.Effect = ""
	decision := Check(in)
	if decision.Allow {
		t.Fatal("write query with only read grant should be denied")
	}
	if !strings.Contains(decision.Reason, "effect") {
		t.Fatalf("reason = %q, want effect denial", decision.Reason)
	}
}

func TestPolicyDBDestructiveRequiresApproval(t *testing.T) {
	in := baseDBPolicyInput()
	in.Grants = append(in.Grants, Grant{
		Key: "g-db-drop", TargetKey: "pg", Effect: EffectDestructive,
		QueryAllow: []string{`^drop table `}, Enabled: true,
	})
	in.Request.Query = "DROP TABLE old_logs"
	in.Request.Effect = ""
	decision := Check(in)
	if !decision.Allow || !decision.RequiresApproval {
		t.Fatalf("decision = %+v, want allow with approval", decision)
	}
}

func TestPolicyDBDeniesMultiStatementEvenIfAllowAll(t *testing.T) {
	in := baseDBPolicyInput()
	in.Grants[0].QueryAllow = []string{`.*`}
	in.Request.Query = "SELECT 1; DROP TABLE users"
	in.Request.Effect = ""
	decision := Check(in)
	if decision.Allow {
		t.Fatal("multi-statement query should be denied")
	}
}

func TestPolicyDBRejectsSQLLikeRequestOnSSH(t *testing.T) {
	in := basePolicyInput()
	in.Request.Query = "SELECT 1"
	decision := Check(in)
	if decision.Allow {
		t.Fatal("SSH target should not accept query mode")
	}
}

func TestPolicyDBRejectsWrongAccountType(t *testing.T) {
	in := baseDBPolicyInput()
	in.Account.AuthType = AuthPassword
	decision := Check(in)
	if decision.Allow {
		t.Fatalf("decision = %+v, want deny for SSH auth on DB target", decision)
	}
}
