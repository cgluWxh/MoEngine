package lite

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHandoffProjectDocs(t *testing.T) {
	p := project{Dir: t.TempDir()}
	check := func(dev, discussion string) {
		t.Helper()
		for _, c := range []struct{ prompt, want string }{{developmentPrompt(p), dev}, {discussionPrompt(p), discussion}, {reusePrompt(p), ""}} {
			for _, name := range []string{"AGENTS.md", "CLAUDE.md", "APP_USAGE_CONTEXT.md"} {
				if strings.Contains(c.prompt, name) != strings.Contains(c.want, name) || strings.Contains(c.prompt, "private document body") {
					t.Fatalf("want references %q, got %s", c.want, c.prompt)
				}
			}
		}
	}
	check("", "")
	add := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(p.Dir, name), []byte("private document body"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	add("CLAUDE.md")
	check("CLAUDE.md", "")
	add("AGENTS.md")
	add("APP_USAGE_CONTEXT.md")
	check("AGENTS.md CLAUDE.md", "APP_USAGE_CONTEXT.md")
	p.File = filepath.Join(p.Dir, "quiz.html")
	check("", "")
}
