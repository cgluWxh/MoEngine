package moeapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func TestMigrateLegacy(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	core, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "core.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer core.Close()
	for _, q := range []string{
		`CREATE TABLE kv (app_id TEXT NOT NULL, owner_id INTEGER NOT NULL, key TEXT NOT NULL, value TEXT NOT NULL, version INTEGER NOT NULL, updated_at INTEGER NOT NULL, PRIMARY KEY (app_id, owner_id, key))`,
		`CREATE TABLE files (id TEXT PRIMARY KEY, app_id TEXT NOT NULL, owner_id INTEGER NOT NULL, name TEXT NOT NULL, mime TEXT NOT NULL, size INTEGER NOT NULL, sha256 TEXT NOT NULL, created_by INTEGER, created_at INTEGER NOT NULL)`,
		`INSERT INTO kv VALUES ('a', 0, 'k1', '{"x":1}', 3, 10), ('a', 7, 'k2', '"v"', 1, 11), ('b', 0, 'k1', '2', 5, 12)`,
		`INSERT INTO files VALUES ('f_1', 'a', 7, 'n.txt', 'text/plain', 5, 'ab12', NULL, 20)`,
	} {
		if _, err := core.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	oldBlob := filepath.Join(dir, "files", "a", "ab", "ab12")
	os.MkdirAll(filepath.Dir(oldBlob), 0o755)
	os.WriteFile(oldBlob, []byte("hello"), 0o644)

	stores := NewStores(dir)
	defer stores.Close()
	if err := stores.MigrateLegacy(ctx, core, dir); err != nil {
		t.Fatal(err)
	}
	if err := stores.MigrateLegacy(ctx, core, dir); err != nil { // 再执行一次什么也不做
		t.Fatal(err)
	}
	kv := NewKV(stores)
	e, err := kv.Get(ctx, "a", 0, "k1")
	if err != nil || string(e.Value) != `{"x":1}` || e.Version != 3 || e.UpdatedAt != 10 {
		t.Fatalf("a/k1: %+v %v", e, err)
	}
	if _, err := kv.Get(ctx, "a", 7, "k2"); err != nil {
		t.Fatal(err)
	}
	if _, err := kv.Get(ctx, "b", 7, "k2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("apps must be isolated: %v", err)
	}
	file, err := NewFiles(stores, 0).Get(ctx, "a", "f_1")
	if err != nil || file.Name != "n.txt" || file.owner != 7 {
		t.Fatalf("file: %+v %v", file, err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "moe", "a", "blobs", "ab", "ab12")); err != nil || string(data) != "hello" {
		t.Fatalf("blob: %q %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "files")); !os.IsNotExist(err) {
		t.Errorf("old files dir should be gone: %v", err)
	}
	var n int
	if err := core.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name IN ('kv','files')`).Scan(&n); err != nil || n != 0 {
		t.Errorf("legacy tables left: %d %v", n, err)
	}
}

func TestStoresRejectBadAppID(t *testing.T) {
	stores := NewStores(t.TempDir())
	defer stores.Close()
	for _, id := range []string{"", "../x", "a/b", ".hidden"} {
		if _, err := stores.DB(id); err == nil {
			t.Errorf("app id %q accepted", id)
		}
	}
}

func TestListStopsAtByteLimit(t *testing.T) {
	ctx := context.Background()
	stores := NewStores(t.TempDir())
	defer stores.Close()
	kv := NewKV(stores)
	big, _ := json.Marshal(strings.Repeat("x", 3<<20))
	for _, key := range []string{"a", "b", "c", "d"} {
		if _, err := kv.Put(ctx, "app", 0, key, big, 0); err != nil {
			t.Fatal(err)
		}
	}
	list, next, err := kv.List(ctx, "app", 0, "", "", 100, true)
	if err != nil || len(list) != 2 || next != "b" {
		t.Fatalf("page 1: %d %q %v", len(list), next, err)
	}
	list, next, err = kv.List(ctx, "app", 0, "", next, 100, true)
	if err != nil || len(list) != 2 || next != "" {
		t.Fatalf("page 2: %d %q %v", len(list), next, err)
	}
	if list, next, _ = kv.List(ctx, "app", 0, "", "", 3, false); len(list) != 3 || next != "c" {
		t.Fatalf("keys only: %d %q", len(list), next)
	}
}
