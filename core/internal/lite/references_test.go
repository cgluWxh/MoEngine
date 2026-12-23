package lite

import (
	"strings"
	"testing"
)

func TestReferenceNotes(t *testing.T) {
	ref := frozenReference{ID: "res_quiz", Name: "quiz"}
	prefix := strings.Repeat("题", descriptionPreviewRunes-1) + "🌟"
	for _, suffix := range []string{"", "尾"} {
		ref.description = prefix + suffix
		other := ref
		other.Usage = "another"
		text := referenceBlocks([]frozenReference{ref, other})
		if strings.Count(text, prefix) != 1 || strings.Contains(text, "尾") || !strings.Contains(text, "another") {
			t.Fatal(text)
		}
		if strings.Contains(text, "\n> Truncated. Full notes: \"$MOE_CLI\" describe res_quiz") != (suffix != "") {
			t.Fatal(text)
		}
	}
}

func TestResourceTargets(t *testing.T) {
	home := canonicalTempDir(t)
	db, err := openDB(home + "/lite.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	const dest = secondID
	join(t, db, testID, thirdID, dest)
	h := &hosts{store: metadata{db, home}, workspace: func(string) string { return home }}
	p := project{Name: "quiz", Dir: home, Title: "Quiz"}
	if err = h.update(p, false); err != nil {
		t.Fatal(err)
	}
	p = h.projects[p.Name]
	id, err := h.projectResource(p)
	if err != nil {
		t.Fatal(err)
	}
	generic := resourceTarget{ResourceID: id, Version: referenceVersion(p, presentation{})}
	targets := []resourceTarget{generic, generic}
	for _, session := range []string{testID, thirdID} {
		if err = h.show(session, p.Name); err != nil {
			t.Fatal(err)
		}
		rows, e := h.sessionUses(session)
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
	if text := referenceBlocks(refs); strings.Contains(text, "Usage notes:") || strings.Contains(text, "describe") {
		t.Fatal(refs)
	}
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
	if route, e := h.route(dest, p); e != nil || route.data != p.id() || route.bound {
		t.Fatal("reference changed route", route, e)
	}
	if data, e := h.referencedData(dest, p, refs[2].Usage); e != nil || data != refs[2].Data {
		t.Fatal(data, e)
	}
	if _, e := h.referencedData(testID, p, refs[2].Usage); e == nil {
		t.Fatal("read a source this conversation never referenced")
	}
	if e := h.use(t.Context(), dest, p.Name, "share", "unknown"); e == nil {
		t.Fatal("accepted unknown usage")
	}
	if e := h.use(t.Context(), dest, p.Name, "share", refs[2].Usage); e != nil {
		t.Fatal(e)
	}
	if e := h.use(t.Context(), dest, p.Name, "share", refs[1].Usage); e == nil {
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
