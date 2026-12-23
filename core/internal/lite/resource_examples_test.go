package lite

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"moengine/core/internal/lite/claude"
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
	const second = "ae967a56-279e-475c-a2d0-a606473dce5c"
	const dest = "c3c9eb8e-6f5e-4985-a483-121a9d281199"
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
	var count int
	if err = db.QueryRow(`SELECT count(*) FROM workspace_sessions`).Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	rows, err := h.localResources("")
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
	targets := []resourceTarget{{ResourceID: pdf.ResourceID}, {ResourceID: "res_" + p.id(), Version: referenceVersion(p, presentation{})}}
	for i, session := range []string{testID, second} {
		tab, e := h.presentation(home, p.Name)
		if e != nil {
			t.Fatal(e)
		}
		tab.dataID = []string{"d-first", "d-second"}[i]
		tab.AppID = dataSite(p, home, tab.dataID)
		tx, e := db.Begin()
		if e != nil {
			t.Fatal(e)
		}
		if e = recordShow(tx, session, p.id(), tab, false); e != nil {
			tx.Rollback()
			t.Fatal(e)
		}
		if e = tx.Commit(); e != nil {
			t.Fatal(e)
		}
		items, e := h.localResources(session)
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
	runState := &run{Queue: []claude.Prompt{{Text: "paused"}}}
	c := chat{metadata: h.store, hosts: h, index: claude.NewIndex(home), ctx: t.Context(), sessions: map[string]*run{dest: runState}, seen: map[string]time.Time{}}
	for range 2 {
		r := httptest.NewRequest("POST", "/", request(map[string]any{"cwd": home, "cid": second, "references": targets, "model": "sonnet", "effort": "high", "text": "对比两套题库"}))
		r.SetPathValue("id", dest)
		w = httptest.NewRecorder()
		c.send(w, r)
		if w.Code != 204 {
			t.Fatal(w.Body.String())
		}
	}
	if len(runState.Queue) != 2 {
		t.Fatal("duplicate queue entry")
	}
	text := runState.Queue[1].Text
	log("queued message", text)
	if !strings.Contains(text, "d-first") || !strings.Contains(text, "d-second") || strings.Contains(text, "答辩参考") {
		t.Fatal(text)
	}
	if err = db.QueryRow(`SELECT count(*) FROM message_resources WHERE session=?`, dest).Scan(&count); err != nil || count != 4 {
		t.Fatal(count, err)
	}
	q := askRequest{Intent: h.panel(second).ID, Target: "repair"}
	_, rec, err := h.resolveAsk(q)
	if err != nil || rec.Session != second {
		t.Fatal(rec, err)
	}
	log("repair before maintenance", rec.Session)
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err = startMaintenance(tx, p, dest); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	_, rec, err = h.resolveAsk(q)
	if err != nil || rec.Session != dest {
		t.Fatal(rec, err)
	}
	log("repair after maintenance", rec.Session)
	describe(map[string]string{"target": "quiz"})
}
