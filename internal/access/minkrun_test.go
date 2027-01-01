package access

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eomecon/mink"
)

func TestMinkSpecAssembly(t *testing.T) {
	cases := []struct {
		name   string
		target Target
		check  func(t *testing.T, spec mink.Spec)
	}{
		{
			name:   "postgres default tls",
			target: Target{Key: "db:pg", Kind: TargetKindDB, Engine: EnginePostgres, Address: "10.0.0.5", Port: 5432, Database: "orders"},
			check: func(t *testing.T, spec mink.Spec) {
				if spec.Driver != "postgres" || spec.Host != "10.0.0.5" || spec.Port != 5432 ||
					spec.Database != "orders" || spec.TLS != "disable" || spec.TLSName != "" {
					t.Fatalf("spec = %+v", spec)
				}
			},
		},
		{
			name:   "legacy tls bool maps to verify-full",
			target: Target{Key: "db:pg", Kind: TargetKindDB, Engine: EnginePostgres, Address: "10.0.0.5", Port: 5432, Database: "orders", TLS: true},
			check: func(t *testing.T, spec mink.Spec) {
				if spec.TLS != "verify-full" {
					t.Fatalf("TLS = %q, want verify-full", spec.TLS)
				}
			},
		},
		{
			name:   "tls_mode and tls_name pass through",
			target: Target{Key: "db:ch", Kind: TargetKindDB, Engine: EngineClickHouse, Address: "ch.internal", Port: 9440, Database: "events", TLSMode: "skip-verify", TLSName: "ch.example.com"},
			check: func(t *testing.T, spec mink.Spec) {
				if spec.Driver != "clickhouse" || spec.TLS != "skip-verify" || spec.TLSName != "ch.example.com" {
					t.Fatalf("spec = %+v", spec)
				}
			},
		},
		{
			name:   "unknown tls_mode fails closed",
			target: Target{Key: "db:x", Kind: TargetKindDB, Engine: EngineMySQL, Address: "h", Port: 3306, Database: "d", TLSMode: "bogus"},
			check: func(t *testing.T, spec mink.Spec) {
				if spec.TLS != "verify-full" {
					t.Fatalf("TLS = %q, want verify-full", spec.TLS)
				}
			},
		},
		{
			name:   "redis database number",
			target: Target{Key: "db:r", Kind: TargetKindDB, Engine: EngineRedis, Address: "10.0.0.9", Port: 6379, Database: "3"},
			check: func(t *testing.T, spec mink.Spec) {
				if spec.Driver != "redis" || spec.Database != "3" || spec.Port != 6379 {
					t.Fatalf("spec = %+v", spec)
				}
			},
		},
		{
			name:   "surrealdb ns/db form",
			target: Target{Key: "db:s", Kind: TargetKindDB, Engine: EngineSurrealDB, Address: "10.0.0.10", Port: 8000, Database: "test/app"},
			check: func(t *testing.T, spec mink.Spec) {
				if spec.Driver != "surrealdb" || spec.Database != "test/app" {
					t.Fatalf("spec = %+v", spec)
				}
			},
		},
		{
			name:   "trino catalog/schema form",
			target: Target{Key: "db:t", Kind: TargetKindDB, Engine: EngineTrino, Address: "10.0.0.11", Port: 8080, Database: "hive/default", TLSMode: "verify-full"},
			check: func(t *testing.T, spec mink.Spec) {
				if spec.Driver != "trino" || spec.Database != "hive/default" || spec.TLS != "verify-full" {
					t.Fatalf("spec = %+v", spec)
				}
			},
		},
		{
			name:   "mssql",
			target: Target{Key: "db:m", Kind: TargetKindDB, Engine: EngineMSSQL, Address: "10.0.0.12", Port: 1433, Database: "app"},
			check: func(t *testing.T, spec mink.Spec) {
				if spec.Driver != "mssql" || spec.Port != 1433 {
					t.Fatalf("spec = %+v", spec)
				}
			},
		},
		{
			name:   "sqlite uses Path and clears network fields",
			target: Target{Key: "db:lite", Kind: TargetKindDB, Engine: EngineSQLite, Database: "/tmp/app.db", TLS: true, TLSName: "ignored", Address: "stale", Port: 1234},
			check: func(t *testing.T, spec mink.Spec) {
				if spec.Driver != "sqlite" || spec.Path != "/tmp/app.db" || spec.Host != "" || spec.Port != 0 ||
					spec.Database != "" || spec.TLS != "disable" || spec.TLSName != "" {
					t.Fatalf("spec = %+v", spec)
				}
			},
		},
		{
			name:   "dial addr for gateway relay",
			target: Target{Key: "db:gw", Kind: TargetKindDB, Engine: EnginePostgres, Address: "10.0.0.5", Port: 5432, Database: "orders"},
			check: func(t *testing.T, spec mink.Spec) {
				if spec.DialAddr != "127.0.0.1:40000" || spec.Host != "10.0.0.5" {
					t.Fatalf("spec = %+v", spec)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dial := ""
			if tc.target.Key == "db:gw" {
				dial = "127.0.0.1:40000"
			}
			spec := minkSpec(tc.target, "app", "pw", dial)
			tc.check(t, spec)
		})
	}
}

func TestMinkBatchToDBResult(t *testing.T) {
	limits := dbResultLimits{MaxRows: 1000, MaxBytes: 1 << 20, MaxCellBytes: 64}

	t.Run("rows truncated by preview", func(t *testing.T) {
		batch := mink.Batch{Success: true, Results: []mink.Result{{
			Outcome: mink.OutcomeRows, Count: 5,
			Cols: [][3]string{{"id", "int", ""}, {"name", "text", ""}},
			Rows: [][]any{{"1", "a"}, {"2", "b"}},
		}}}
		res, err := minkBatchToDBResult("postgres", batch, limits)
		if err != nil {
			t.Fatal(err)
		}
		if res.Engine != "postgres" || res.RowCount != 5 || !res.Truncated || len(res.Rows) != 2 ||
			len(res.Columns) != 2 || res.Columns[0] != "id" || res.Columns[1] != "name" || res.AffectedRows != 0 {
			t.Fatalf("result = %+v", res)
		}
	})

	t.Run("rows complete", func(t *testing.T) {
		batch := mink.Batch{Success: true, Results: []mink.Result{{
			Outcome: mink.OutcomeRows, Count: 1, Cols: [][3]string{{"x", "", ""}}, Rows: [][]any{{"1"}},
		}}}
		res, err := minkBatchToDBResult("sqlite", batch, limits)
		if err != nil {
			t.Fatal(err)
		}
		if res.RowCount != 1 || res.Truncated || len(res.Rows) != 1 {
			t.Fatalf("result = %+v", res)
		}
	})

	t.Run("affected", func(t *testing.T) {
		batch := mink.Batch{Success: true, Results: []mink.Result{{Outcome: mink.OutcomeAffected, Count: 3}}}
		res, err := minkBatchToDBResult("mysql", batch, limits)
		if err != nil {
			t.Fatal(err)
		}
		if res.AffectedRows != 3 || res.RowCount != 0 || res.CommandTag != "OK" {
			t.Fatalf("result = %+v", res)
		}
	})

	t.Run("failed outcome", func(t *testing.T) {
		batch := mink.Batch{Success: false, Results: []mink.Result{{
			Outcome: mink.OutcomeFailed, Error: &mink.StmtError{Code: "42P01", Message: "relation does not exist"},
		}}}
		_, err := minkBatchToDBResult("postgres", batch, limits)
		if !errors.Is(err, ErrExecFailed) || !strings.Contains(err.Error(), "relation does not exist") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("cell over limit rejected", func(t *testing.T) {
		batch := mink.Batch{Success: true, Results: []mink.Result{{
			Outcome: mink.OutcomeRows, Count: 1, Rows: [][]any{{strings.Repeat("x", 65)}},
		}}}
		_, err := minkBatchToDBResult("postgres", batch, limits)
		if !errors.Is(err, ErrExecFailed) || !strings.Contains(err.Error(), "单字段超过上限") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("byte budget truncates rows", func(t *testing.T) {
		batch := mink.Batch{Success: true, Results: []mink.Result{{
			Outcome: mink.OutcomeRows, Count: 3, Rows: [][]any{{"aaaa"}, {"bbbb"}, {"cccc"}},
		}}}
		res, err := minkBatchToDBResult("postgres", batch, dbResultLimits{MaxRows: 1000, MaxBytes: 6, MaxCellBytes: 64})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Rows) != 1 || !res.Truncated || res.RowCount != 3 {
			t.Fatalf("result = %+v", res)
		}
	})
}

func TestMinkRunSQLite(t *testing.T) {
	ctx := context.Background()
	target := Target{Key: "db:lite", Kind: TargetKindDB, Engine: EngineSQLite, Database: filepath.Join(t.TempDir(), "app.db")}
	run, err := openMinkRun(ctx, target, "", "", nil, 0)
	if err != nil {
		t.Fatalf("openMinkRun: %v", err)
	}
	defer run.Close()
	limits := dbResultLimits{MaxRows: 100, MaxCellBytes: dbMaxCellBytes}

	if _, err := run.query(ctx, "CREATE TABLE items (id INTEGER, name TEXT)", limits); err != nil {
		t.Fatalf("create: %v", err)
	}
	if res, err := run.query(ctx, "INSERT INTO items (id, name) VALUES (1, 'a'), (2, 'b')", limits); err != nil {
		t.Fatalf("insert: %v", err)
	} else if res.AffectedRows != 2 || res.CommandTag != "OK" {
		t.Fatalf("insert result = %+v", res)
	}
	res, err := run.query(ctx, "SELECT id, name FROM items ORDER BY id", limits)
	if err != nil {
		t.Fatalf("select: %v", err)
	}
	if res.Engine != EngineSQLite || res.RowCount != 2 || len(res.Rows) != 2 || len(res.Columns) != 2 {
		t.Fatalf("select result = %+v", res)
	}
	if got := res.Rows[0][1]; got != "a" {
		t.Fatalf("row[0][1] = %#v, want \"a\"", got)
	}
	if res, err := run.query(ctx, "UPDATE items SET name = 'c' WHERE id = 1", limits); err != nil {
		t.Fatalf("update: %v", err)
	} else if res.AffectedRows != 1 {
		t.Fatalf("update result = %+v", res)
	}
	if res, err := run.query(ctx, "DELETE FROM items WHERE id = 2", limits); err != nil {
		t.Fatalf("delete: %v", err)
	} else if res.AffectedRows != 1 {
		t.Fatalf("delete result = %+v", res)
	}
	if _, err := run.query(ctx, "SELECT * FROM no_such_table", limits); !errors.Is(err, ErrExecFailed) {
		t.Fatalf("bad query err = %v, want ErrExecFailed", err)
	}
}
