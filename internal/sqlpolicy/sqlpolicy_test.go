package sqlpolicy

import (
	"errors"
	"testing"
)

func TestAnalyzeDialectClassification(t *testing.T) {
	cases := []struct {
		name    string
		engine  string
		query   string
		effect  string
		norm    string
		wantErr error
	}{
		// mysql
		{name: "mysql select", engine: "mysql", query: "SELECT id FROM users", effect: EffectRead, norm: "select id from users"},
		{name: "mysql insert", engine: "mysql", query: "INSERT INTO users (id) VALUES (1)", effect: EffectWrite},
		{name: "mysql delete", engine: "mysql", query: "DELETE FROM users WHERE id = 1", effect: EffectDestructive},
		{name: "mysql backtick identifier", engine: "mysql", query: "SELECT `update` FROM t", effect: EffectRead, norm: "select `update` from t"},
		{name: "mysql into outfile", engine: "mysql", query: "SELECT * FROM t INTO OUTFILE '/tmp/x'", effect: EffectDestructive},
		{name: "mysql exec comment", engine: "mysql", query: "SELECT 1 /*!50000 ; DROP TABLE t */", wantErr: ErrInvalid},
		{name: "mysql multi", engine: "mysql", query: "SELECT 1; SELECT 2", wantErr: ErrMultiStatement},
		// postgres
		{name: "pg select", engine: "postgres", query: "SELECT 1", effect: EffectRead},
		{name: "pg cte delete", engine: "postgres", query: "WITH d AS (DELETE FROM t RETURNING *) SELECT * FROM d", effect: EffectDestructive},
		{name: "pg for update", engine: "postgres", query: "SELECT * FROM t FOR UPDATE", effect: EffectWrite},
		{name: "pg alter is write", engine: "postgres", query: "ALTER TABLE t ADD COLUMN c int", effect: EffectWrite},
		{name: "pg rename is write", engine: "postgres", query: "ALTER TABLE t RENAME TO t2", effect: EffectWrite},
		{name: "pg grant destructive", engine: "postgres", query: "GRANT ALL ON t TO u", effect: EffectDestructive},
		{name: "pg dollar quote", engine: "postgres", query: "SELECT $$delete from t$$", effect: EffectRead},
		{name: "pg select into backup is write", engine: "postgres", query: "SELECT * INTO backup FROM users", effect: EffectWrite},
		{name: "pg unknown is destructive", engine: "postgres", query: "FOO BAR", effect: EffectDestructive},
		{name: "pg unterminated literal", engine: "postgres", query: "SELECT 'abc", wantErr: ErrInvalid},
		{name: "pg empty", engine: "postgres", query: "  -- only a comment\n", wantErr: ErrEmpty},
		{name: "pg trailing semicolon ok", engine: "postgres", query: "SELECT 1;", effect: EffectRead, norm: "select ?"},
		// clickhouse
		{name: "ch select", engine: "clickhouse", query: "SELECT count() FROM events", effect: EffectRead},
		{name: "ch insert", engine: "clickhouse", query: "INSERT INTO events VALUES (1)", effect: EffectWrite},
		{name: "ch drop", engine: "clickhouse", query: "DROP TABLE events", effect: EffectDestructive},
		{name: "ch truncate", engine: "clickhouse", query: "TRUNCATE TABLE events", effect: EffectDestructive},
		{name: "ch backtick", engine: "clickhouse", query: "SELECT `delete` FROM events", effect: EffectRead},
		{name: "ch table function file", engine: "clickhouse", query: "SELECT * FROM file('/etc/passwd')", effect: EffectDestructive},
		{name: "ch optimize write", engine: "clickhouse", query: "OPTIMIZE TABLE events FINAL", effect: EffectWrite},
		{name: "ch system destructive", engine: "clickhouse", query: "SYSTEM FLUSH LOGS", effect: EffectDestructive},
		// mssql
		{name: "mssql select", engine: "mssql", query: "SELECT TOP 10 * FROM [users]", effect: EffectRead},
		{name: "mssql bracket identifier not keyword", engine: "mssql", query: "SELECT [delete] FROM [users]", effect: EffectRead},
		{name: "mssql update", engine: "mssql", query: "UPDATE users SET a = 1 WHERE id = 2", effect: EffectWrite},
		{name: "mssql exec write", engine: "mssql", query: "EXEC usp_refresh", effect: EffectWrite},
		{name: "mssql delete", engine: "mssql", query: "DELETE FROM users", effect: EffectDestructive},
		{name: "mssql truncate", engine: "mssql", query: "TRUNCATE TABLE users", effect: EffectDestructive},
		{name: "mssql backup destructive", engine: "mssql", query: "BACKUP DATABASE app TO DISK = 'x'", effect: EffectDestructive},
		{name: "mssql xp_cmdshell", engine: "mssql", query: "SELECT xp_cmdshell('dir')", effect: EffectDestructive},
		{name: "mssql hash is temp table", engine: "mssql", query: "SELECT * FROM #tmp", effect: EffectRead},
		// sqlite
		{name: "sqlite select", engine: "sqlite", query: "SELECT * FROM sqlite_master", effect: EffectRead},
		{name: "sqlite insert", engine: "sqlite", query: "INSERT INTO t VALUES (1)", effect: EffectWrite},
		{name: "sqlite delete", engine: "sqlite", query: "DELETE FROM t", effect: EffectDestructive},
		{name: "sqlite backtick", engine: "sqlite", query: "SELECT `select` FROM t", effect: EffectRead},
		{name: "sqlite pragma destructive", engine: "sqlite", query: "PRAGMA writable_schema = ON", effect: EffectDestructive},
		{name: "sqlite attach destructive", engine: "sqlite", query: "ATTACH DATABASE '/tmp/x.db' AS x", effect: EffectDestructive},
		{name: "sqlite load_extension", engine: "sqlite", query: "SELECT load_extension('x')", effect: EffectDestructive},
		// trino
		{name: "trino select", engine: "trino", query: "SELECT * FROM hive.default.orders LIMIT 5", effect: EffectRead},
		{name: "trino show", engine: "trino", query: "SHOW TABLES", effect: EffectRead},
		{name: "trino insert", engine: "trino", query: "INSERT INTO t VALUES (1)", effect: EffectWrite},
		{name: "trino drop", engine: "trino", query: "DROP TABLE t", effect: EffectDestructive},
		{name: "trino unknown destructive", engine: "trino", query: "CALL system.sync()", effect: EffectDestructive},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Analyze(tc.engine, tc.query)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("Analyze(%q) err = %v, want %v", tc.query, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Analyze(%q): %v", tc.query, err)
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

func TestAnalyzeSurreal(t *testing.T) {
	cases := []struct {
		name    string
		query   string
		effect  string
		wantErr error
	}{
		{name: "select read", query: "SELECT * FROM person WHERE age > 18", effect: EffectRead},
		{name: "info read", query: "INFO FOR DB", effect: EffectRead},
		{name: "return read", query: "RETURN 1", effect: EffectRead},
		{name: "insert write", query: "INSERT INTO person { name: 'a' }", effect: EffectWrite},
		{name: "create write", query: "CREATE person:1 SET name = 'a'", effect: EffectWrite},
		{name: "update write", query: "UPDATE person:1 SET name = 'b'", effect: EffectWrite},
		{name: "upsert write", query: "UPSERT person:1 SET name = 'b'", effect: EffectWrite},
		{name: "relate write", query: "RELATE person:1->knows->person:2", effect: EffectWrite},
		{name: "let write", query: "LET $x = 1", effect: EffectWrite},
		{name: "define write", query: "DEFINE TABLE person SCHEMAFULL", effect: EffectWrite},
		{name: "delete destructive", query: "DELETE person:1", effect: EffectDestructive},
		{name: "remove destructive", query: "REMOVE TABLE person", effect: EffectDestructive},
		{name: "kill destructive", query: "KILL 'u1'", effect: EffectDestructive},
		{name: "rebuild destructive", query: "REBUILD INDEX idx ON person", effect: EffectDestructive},
		{name: "unknown destructive", query: "FOO BAR", effect: EffectDestructive},
		{name: "keyword in string ignored", query: "SELECT * FROM person WHERE name = 'delete'", effect: EffectRead},
		{name: "comment ignored", query: "-- delete everything\nSELECT * FROM person", effect: EffectRead},
		{name: "multi statement", query: "SELECT 1; DELETE person", wantErr: ErrMultiStatement},
		{name: "empty", query: "  -- nothing\n", wantErr: ErrEmpty},
		{name: "unterminated string", query: "SELECT 'abc", wantErr: ErrInvalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Analyze("surrealdb", tc.query)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("Analyze(%q) err = %v, want %v", tc.query, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Analyze(%q): %v", tc.query, err)
			}
			if got.Effect != tc.effect {
				t.Fatalf("effect = %q, want %q (normalized=%q)", got.Effect, tc.effect, got.Normalized)
			}
		})
	}
}

func TestAnalyzeRedis(t *testing.T) {
	cases := []struct {
		name    string
		query   string
		effect  string
		norm    string
		wantErr error
	}{
		{name: "get read", query: "GET user:1", effect: EffectRead, norm: "get user:1"},
		{name: "hgetall read", query: "HGETALL user:1", effect: EffectRead},
		{name: "scan read", query: "SCAN 0 MATCH user:* COUNT 10", effect: EffectRead},
		{name: "info read", query: "INFO", effect: EffectRead},
		{name: "config get read", query: "CONFIG GET maxmemory", effect: EffectRead},
		{name: "set write", query: "SET k v", effect: EffectWrite},
		{name: "expire write", query: "EXPIRE k 60", effect: EffectWrite},
		{name: "hset write", query: "HSET h f v", effect: EffectWrite},
		{name: "del destructive", query: "DEL k", effect: EffectDestructive},
		{name: "flushall destructive", query: "FLUSHALL", effect: EffectDestructive},
		{name: "config set destructive", query: "CONFIG SET dir /tmp", effect: EffectDestructive},
		{name: "eval destructive", query: "EVAL 'return 1' 0", effect: EffectDestructive},
		{name: "shutdown destructive", query: "SHUTDOWN", effect: EffectDestructive},
		{name: "unknown destructive", query: "FROBNICATE k", effect: EffectDestructive},
		{name: "quoted arg", query: `SET k "a b"`, effect: EffectWrite, norm: "set k a b"},
		{name: "multi via newline", query: "GET a\nDEL b", wantErr: ErrMultiStatement},
		{name: "multi via semicolon", query: "GET a; DEL b", wantErr: ErrMultiStatement},
		{name: "empty", query: "   ", wantErr: ErrEmpty},
		{name: "unterminated quote", query: `GET "abc`, wantErr: ErrInvalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Analyze("redis", tc.query)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("Analyze(%q) err = %v, want %v", tc.query, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Analyze(%q): %v", tc.query, err)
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

func TestAnalyzeUnsupportedEngine(t *testing.T) {
	if _, err := Analyze("oracle", "SELECT 1"); !errors.Is(err, ErrUnsupportedEngine) {
		t.Fatalf("err = %v, want ErrUnsupportedEngine", err)
	}
	if _, err := Analyze("", "SELECT 1"); !errors.Is(err, ErrUnsupportedEngine) {
		t.Fatalf("err = %v, want ErrUnsupportedEngine", err)
	}
}

func TestPatterns(t *testing.T) {
	re, err := CompilePattern(`^select .* from users`)
	if err != nil {
		t.Fatal(err)
	}
	if !re.MatchString("SELECT * FROM users WHERE id = ?") {
		t.Fatal("pattern should match case-insensitively")
	}
	if _, err := CompilePattern(`(`); err == nil {
		t.Fatal("invalid regex should fail")
	}
	if _, err := CompilePattern("  "); err == nil {
		t.Fatal("blank pattern should fail")
	}
	if !MatchPatterns([]string{`^update`, `^select`}, "select 1") {
		t.Fatal("MatchPatterns should match second pattern")
	}
	if MatchPatterns([]string{`^delete`}, "select 1") {
		t.Fatal("MatchPatterns should not match")
	}
}
