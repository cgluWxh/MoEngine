package platform

import "testing"

func TestCheckStatement(t *testing.T) {
	type c struct {
		sql, want string
		write     bool
		ok        bool
	}
	for _, tc := range []c{
		{"SELECT 1", "SELECT 1", false, true},
		{"  select 1;  ", "select 1", false, true},
		{"SELECT 1; -- done", "SELECT 1", false, true},
		{"SELECT ';' , \"a;b\", 'it''s;'", "SELECT ';' , \"a;b\", 'it''s;'", false, true},
		{"/* hi */ SELECT 1", "/* hi */ SELECT 1", false, true},
		{"WITH x AS (SELECT 1) SELECT * FROM x", "WITH x AS (SELECT 1) SELECT * FROM x", false, true},
		{"PRAGMA table_info(notes)", "PRAGMA table_info(notes)", false, true},
		{"SELECT 1; SELECT 2", "", false, false},
		{"SELECT 1; DROP TABLE x", "", true, false},
		{"", "", false, false},
		{" ; ", "", false, false},
		{"-- only a comment", "", false, false},
		{"SELECT 'open", "", false, false},
		{"INSERT INTO t VALUES (1)", "", false, false},
		{"INSERT INTO t VALUES (1)", "INSERT INTO t VALUES (1)", true, true},
		{"UPDATE t SET a = 1 RETURNING a", "", false, false},
		{"ATTACH 'x' AS y", "", true, false},
		{"/* x */ attach 'x' as y", "", true, false},
		{"DETACH y", "", true, false},
		{"VACUUM", "", true, false},
		{"PRAGMA query_only = 0", "", false, false},
		{"PRAGMA QUERY_ONLY(0)", "", false, false},
	} {
		got, _, err := checkStatement(tc.sql, tc.write)
		if (err == nil) != tc.ok || (tc.ok && got != tc.want) {
			t.Errorf("checkStatement(%q, write=%v) = %q, %v; want ok=%v %q", tc.sql, tc.write, got, err, tc.ok, tc.want)
		}
	}
}

func TestStatementKind(t *testing.T) {
	for sql, want := range map[string]stmtKind{
		"INSERT INTO t VALUES (1)":              stmtExec,
		"UPDATE t SET a = 1":                    stmtExec,
		"INSERT INTO t VALUES (1) RETURNING id": stmtQuery,
		"SELECT 1":                              stmtQuery,
		"CREATE TABLE t (a)":                    stmtExec,
	} {
		if _, kind, err := checkStatement(sql, true); err != nil || kind != want {
			t.Errorf("%q: kind %v, %v; want %v", sql, kind, err, want)
		}
	}
}
