package lite

import (
	"os"
	"path/filepath"
	"testing"
)

// Opening a page as source, running it and picking it from another root are
// uses of one file, whichever happens first.
func TestSingleFileIdentity(t *testing.T) {
	for _, runFirst := range []bool{true, false} {
		root := canonicalTempDir(t)
		dir := filepath.Join(root, "sub")
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "quiz.html")
		if err := os.WriteFile(path, []byte("<title>Quiz</title>"), 0600); err != nil {
			t.Fatal(err)
		}
		db, err := openDB(filepath.Join(root, "lite.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		join(t, db, testID)
		cwd := root
		h := &hosts{store: metadata{db, root}, projects: map[string]project{}, workspace: func(string) string { return cwd }}
		run := func() {
			if err := h.show(testID, path); err != nil {
				t.Fatal(err)
			}
		}
		if runFirst {
			run()
		}
		for _, cwd = range []string{root, dir} {
			if err = h.presentWith(testID, path, false, textEditor); err != nil {
				t.Fatal(err)
			}
		}
		if !runFirst {
			run()
		}
		_, tabs, err := h.snapshot(testID)
		if err != nil || len(tabs) != 2 || tabs[0].ResourceID != tabs[1].ResourceID || tabs[0].Resource == tabs[1].Resource {
			t.Fatal(tabs, err)
		}
		count(t, db, 1, `SELECT count(*) FROM node_resources`)
		id, err := h.describeID("", path)
		if err != nil || id != tabs[0].ResourceID {
			t.Fatal(id, err)
		}
	}
}
