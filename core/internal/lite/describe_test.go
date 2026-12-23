package lite

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDescribeRoundTrip(t *testing.T) {
	home := canonicalTempDir(t)
	db, err := openDB(home + "/lite.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	h := &hosts{store: metadata{db, home}, secret: "test"}
	p := project{Name: "quiz", Dir: home}
	if err = h.update(p, false); err != nil {
		t.Fatal(err)
	}
	request := func(local bool, q map[string]any, status int) resourceFact {
		t.Helper()
		b, _ := json.Marshal(q)
		r := httptest.NewRequest("POST", "/api/lite/describe", bytes.NewReader(b))
		w := httptest.NewRecorder()
		if local {
			r.Header.Set("Authorization", "Bearer test")
			h.command(w, r)
		} else {
			h.describe(w, r, false)
		}
		if w.Code != status {
			t.Fatal(w.Code, w.Body.String())
		}
		var f resourceFact
		if status == 200 {
			if e := json.Unmarshal(w.Body.Bytes(), &f); e != nil {
				t.Fatal(e)
			}
		}
		return f
	}
	text := "报告\n**说明**"
	f := request(true, map[string]any{"target": "quiz", "description": text}, 200)
	if f.Path != home || f.Description != text || f.ID == "" {
		t.Fatal(f)
	}
	for _, remove := range []bool{true, false} {
		if err = h.update(p, remove); err != nil {
			t.Fatal(err)
		}
	}
	view := request(false, map[string]any{"target": f.ID}, 200)
	if view.Description != text || view.Path != "" {
		t.Fatal(view)
	}
	request(false, map[string]any{"target": f.ID, "revision": 0, "description": "old"}, 409)
	request(true, map[string]any{"target": f.ID, "description": strings.Repeat("中", 6000)}, 400)
	request(false, map[string]any{"target": f.ID, "revision": view.Revision, "description": ""}, 200)
	if got := request(true, map[string]any{"target": "quiz"}, 200); got.Description != "" {
		t.Fatal(got)
	}
}
