package lite

import "testing"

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
