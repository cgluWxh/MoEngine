package lite

import (
	"database/sql"
	"testing"
)

func TestMaintenanceOwnership(t *testing.T) {
	home := canonicalTempDir(t)
	db, err := openDB(home + "/lite.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	p := project{Name: "ordinary", Dir: home, Open: "text"}
	h := &hosts{store: metadata{db, home}, projects: map[string]project{p.Name: p}}
	if actual, ok := h.tool(presentation{Name: "paper.typ", Handler: textEditor, Editor: p.Name}); !ok || actual != p {
		t.Fatal(actual, ok)
	}
	if _, ok := h.tool(presentation{Name: "paper.pdf", Handler: pdfReader, Editor: p.Name}); ok {
		t.Fatal("text app acquired a PDF")
	}
	start := func(id string) error {
		tx, e := db.Begin()
		if e != nil {
			return e
		}
		defer tx.Rollback()
		if e = startMaintenance(tx, p, id); e != nil {
			return e
		}
		return tx.Commit()
	}
	if err = start(testID); err != nil {
		t.Fatal(err)
	}
	const next = "ae967a56-279e-475c-a2d0-a606473dce5c"
	if start(next) == nil {
		t.Fatal("duplicate ownership")
	}
	if err = h.store.put("flags", map[string]string{testID: "archive"}); err != nil {
		t.Fatal(err)
	}
	if err = start(next); err != nil {
		t.Fatal(err)
	}
	info, err := h.maintenanceInfo(p)
	if err != nil || info.Preferred != next || len(info.Sessions) != 2 {
		t.Fatal(info, err)
	}
	if h.panel(next).ID != "" {
		t.Fatal("unexpected presentation")
	}
}

func TestSingleFileMaintenanceName(t *testing.T) {
	home := canonicalTempDir(t)
	db, err := openDB(home + "/lite.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	p := project{Name: "m-95e2", Stable: "m-95e2", Title: "PID 实验", Dir: home, File: home + "/pid.html"}
	h := &hosts{store: metadata{db, home}, projects: map[string]project{p.Name: p}}
	commit(t, db, func(tx *sql.Tx) error { return startMaintenance(tx, p, testID) })
	title := func() (work, session string) {
		t.Helper()
		if err := db.QueryRow(`SELECT w.title,s.title FROM workspaces w JOIN workspace_sessions s ON s.workspace=w.id`).Scan(&work, &session); err != nil {
			t.Fatal(err)
		}
		return
	}
	check := func() {
		t.Helper()
		if work, session := title(); work != "修改 PID 实验" || session != work {
			t.Fatal(work, session)
		}
	}
	check()
	// Titles written before this fix are corrected at startup.
	for _, table := range []string{"workspaces", "workspace_sessions"} {
		if _, err = db.Exec(`UPDATE ` + table + ` SET title='修改 m-95e2'`); err != nil {
			t.Fatal(err)
		}
	}
	h.nameMaintenance()
	check()
	info, err := h.maintenanceInfo(p)
	if err != nil || info.Name != "PID 实验" {
		t.Fatal(info, err)
	}
}
