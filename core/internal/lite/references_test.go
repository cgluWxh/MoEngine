package lite

import (
	"strings"
	"testing"
)

func TestResourceTargets(t *testing.T) {
	home := t.TempDir()
	db, err := openDB(home + "/lite.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	h := &hosts{store: metadata{db, home}, workspace: func(string) string { return home }}
	p := project{Name: "quiz", Dir: home, Title: "Quiz"}
	if err = h.update(p, false); err != nil {
		t.Fatal(err)
	}
	p = h.projects[p.Name]
	generic := resourceTarget{ResourceID: "res_" + p.id(), Version: referenceVersion(p, presentation{})}
	targets := []resourceTarget{generic, generic}
	for _, session := range []string{testID, "c3c9eb8e-6f5e-4985-a483-121a9d281199"} {
		if err = h.show(session, p.Name); err != nil {
			t.Fatal(err)
		}
		rows, e := h.localResources(session)
		if e != nil || len(rows) != 1 {
			t.Fatal(rows, e)
		}
		row := rows[0]
		targets = append(targets, resourceTarget{row.ResourceID, row.Resource, row.ReferenceVersion})
	}
	refs, err := h.freezeReferences(targets)
	if err != nil || len(refs) != 3 || refs[0].Data != "" || refs[1].Usage == refs[2].Usage {
		t.Fatal(refs, err)
	}
	if !strings.Contains(referenceBlocks(refs), "moe describe "+generic.ResourceID) {
		t.Fatal(refs)
	}
	const dest = "ae967a56-279e-475c-a2d0-a606473dce5c"
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err = storeReferences(tx, dest, "message", refs); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if route, e := h.route(dest, p); e != nil || route.pending || route.bound {
		t.Fatal("reference changed route", route, e)
	}
	if _, e := h.useRoute(dest, p, ""); e == nil {
		t.Fatal("ambiguous reference chose data")
	}
	if _, e := db.Exec(`DELETE FROM message_resources WHERE session=? AND usage=?`, dest, refs[1].Usage); e != nil {
		t.Fatal(e)
	}
	if d, e := h.useRoute(dest, p, ""); e != nil || !d.pending || d.data != refs[2].Data {
		t.Fatal(d, e)
	}
	if e := h.useFrom(t.Context(), dest, p.Name, "share", "unknown"); e == nil {
		t.Fatal("accepted unknown usage")
	}
	if e := h.useFrom(t.Context(), dest, p.Name, "share", refs[2].Usage); e != nil {
		t.Fatal(e)
	}
	if e := h.useFrom(t.Context(), dest, p.Name, "share", refs[1].Usage); e == nil {
		t.Fatal("replaced binding")
	}
	if _, err = db.Exec(`UPDATE workspace_resources SET data_id='changed' WHERE id=?`, refs[1].Usage); err != nil {
		t.Fatal(err)
	}
	if _, err = h.freezeReferences(targets); err == nil {
		t.Fatal("accepted rebound usage")
	}
	for _, remove := range []bool{true, false} {
		if err = h.update(p, remove); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = h.freezeReferences(targets[:1]); err == nil {
		t.Fatal("accepted stale registration")
	}
}
