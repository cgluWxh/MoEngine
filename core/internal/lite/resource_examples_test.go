package lite

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Reproduce the actual model-facing text without a provider, browser or user DB.
func TestResourceExamples(t *testing.T) {
	home := canonicalTempDir(t)
	db, err := openDB(filepath.Join(home, "lite.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	h := &hosts{store: metadata{db, home}, workspace: func(string) string { return home }, fileInstance: "test-node", secret: "test"}
	const second, dest = secondID, thirdID
	request := func(data any) *bytes.Reader {
		b, e := json.Marshal(data)
		if e != nil {
			t.Fatal(e)
		}
		return bytes.NewReader(b)
	}
	log := func(label, text string) { t.Log(label, strings.ReplaceAll(text, home, "/example")) }
	path := filepath.Join(home, "report.pdf")
	if err = os.WriteFile(path, []byte("%PDF-1.4"), 0600); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.openNode(w, httptest.NewRequest("POST", "/", request(map[string]string{"instance": "test-node", "handler": pdfReader, "path": path})))
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	count(t, db, 0, `SELECT count(*) FROM workspace_sessions`)
	rows, err := h.latestUses("1")
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	pdf := rows[0]
	describe := func(payload map[string]string) {
		r := httptest.NewRequest("POST", "/api/lite/describe", request(payload))
		r.Header.Set("Authorization", "Bearer test")
		w := httptest.NewRecorder()
		h.command(w, r)
		if w.Code != 200 {
			t.Fatal(w.Body.String())
		}
		log("moe describe", w.Body.String())
	}
	join(t, db, testID, second)
	describe(map[string]string{"target": pdf.ResourceID})
	describe(map[string]string{"target": pdf.ResourceID, "description": "答辩参考\n保留原件"})
	if err = h.show(testID, path); err != nil {
		t.Fatal(err)
	}
	p := project{Name: "quiz", Title: "Quiz", Dir: home}
	if err = h.update(p, false); err != nil {
		t.Fatal(err)
	}
	p = h.projects[p.Name]
	quiz, err := h.projectResource(p)
	if err != nil {
		t.Fatal(err)
	}
	targets := []resourceTarget{{ResourceID: pdf.ResourceID}, {ResourceID: quiz, Version: referenceVersion(p, presentation{})}}
	for i, session := range []string{testID, second} {
		tab, e := h.presentation(home, p.Name)
		if e != nil {
			t.Fatal(e)
		}
		tab.dataID = []string{"d-first", "d-second"}[i]
		tab.AppID = dataSite(p, home, tab.dataID)
		commit(t, db, func(tx *sql.Tx) error {
			_, e := h.recordUse(tx, session, session, tab, false)
			return e
		})
		items, e := h.sessionUses(session)
		if e != nil {
			t.Fatal(e)
		}
		for _, row := range items {
			if row.Handler != "" {
				describe(map[string]string{"target": row.Resource})
				continue
			}
			targets = append(targets, resourceTarget{row.ResourceID, row.Resource, row.ReferenceVersion})
		}
	}
	c := pausedChat(t, h, dest)
	for range 2 {
		c.testSend(t, dest, second, map[string]any{
			"references": targets, "text": "对比两套题库",
		}, 204)
	}
	runState := c.sessions[dest]
	count(t, db, 1, `SELECT count(*) FROM workspace_sessions WHERE session=?`, dest)
	if len(runState.Queue) != 2 {
		t.Fatal("duplicate queue entry")
	}
	text := runState.Queue[1].Text
	log("queued message", text)
	if !strings.Contains(text, "d-first") || !strings.Contains(text, "d-second") || !strings.Contains(text, `> Usage notes: "答辩参考\n保留原件"`) {
		t.Fatal(text)
	}
	count(t, db, 4, `SELECT count(*) FROM message_resources WHERE session=?`, dest)
	q := askRequest{Intent: h.panel(second).ID, Target: "repair"}
	_, rec, err := h.resolveAsk(q)
	if err != nil || rec.Session != second {
		t.Fatal(rec, err)
	}
	log("repair before maintenance", rec.Session)
	const maintainer = cidOne
	commit(t, db, func(tx *sql.Tx) error { return startMaintenance(tx, p, maintainer) })
	_, rec, err = h.resolveAsk(q)
	if err != nil || rec.Session != maintainer {
		t.Fatal(rec, err)
	}
	log("repair after maintenance", rec.Session)
	describe(map[string]string{"target": "quiz"})
}
