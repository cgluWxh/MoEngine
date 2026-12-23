package lite

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDatabaseVersionGate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "lite.db")
	for range 2 { // New, then the same supported version.
		db, err := openDB(path)
		if err != nil {
			t.Fatal(err)
		}
		count(t, db, schemaVersion, `PRAGMA user_version`)
		db.Close()
	}
	empty := filepath.Join(dir, "空 #1.db")
	if err := os.WriteFile(empty, nil, 0600); err != nil {
		t.Fatal(err)
	}
	db, err := openDB(empty)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()

	for name, setup := range map[string]string{
		"old":    `CREATE TABLE metadata(owner INTEGER,key TEXT,value TEXT);INSERT INTO metadata VALUES(1,'tabs','{}')`,
		"future": `CREATE TABLE metadata(owner INTEGER);PRAGMA user_version=99`,
		"wal":    `PRAGMA journal_mode=WAL;CREATE TABLE workspace_sessions(session TEXT)`,
	} {
		path := filepath.Join(dir, name+".db")
		old, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = old.Exec(setup); err != nil {
			t.Fatal(err)
		}
		old.Close()
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if db, err := openDB(path); err == nil || !strings.Contains(err.Error(), "未做任何修改") {
			db.Close()
			t.Fatal(name, err)
		}
		if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
			t.Fatal("refused database was modified", name, err)
		}
	}
	bad := filepath.Join(dir, "bad.db")
	if err := os.WriteFile(bad, []byte(strings.Repeat("not a database ", 200)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := openDB(bad); err == nil {
		t.Fatal("accepted a foreign file")
	}
}

func TestDatabaseFixture(t *testing.T) {
	data, err := os.ReadFile("testdata/workbench-v1.sql")
	if err != nil {
		t.Fatal(err)
	}
	db, err := openDB(filepath.Join(t.TempDir(), "lite.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(string(data)); err != nil {
		t.Fatal(err)
	}
	h := &hosts{store: metadata{db: db}}
	uses, err := h.latestUses(`1`)
	if err != nil || len(uses) != 3 || uses[2].Scope != "" {
		t.Fatal(uses, err)
	}
}
