package lite

import (
	"path/filepath"
	"testing"
)

func TestCatalogBackfill(t *testing.T) {
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, r := range [][3]string{{"a", dir, "work/a.pdf"}, {"b", filepath.Join(dir, "work"), "a.pdf"}, {"c", dir, "a.pdf"}} {
		if _, err = db.Exec(`INSERT INTO workspace_resources VALUES(?,?,'file','','',?,?,'PDF',1,'',0)`, r[0], r[0], r[1], r[2]); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err = migrateRelations(db); err != nil {
			t.Fatal(err)
		}
	}
	var total, distinct, same int
	if err = db.QueryRow(`SELECT count(*),count(DISTINCT resource_id),count(DISTINCT CASE WHEN usage IN ('a','b') THEN resource_id END) FROM resource_links`).Scan(&total, &distinct, &same); err != nil || total != 3 || distinct != 2 || same != 1 {
		t.Fatal(total, distinct, same, err)
	}
}
