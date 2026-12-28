package pi

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"moengine/core/internal/lite/agent"
)

const id = "e5144d77-6298-49e0-8469-b9220bf7c630"

func save(t *testing.T, b *Backend, lines ...string) agent.Session {
	t.Helper()
	dir := filepath.Join(b.root, "--work--")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	text := `{"type":"session","version":3,"id":"` + id + `","cwd":"/work"}` + "\n" + strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, "2026_"+id+".jsonl"), []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	return b.Find(id)
}

func entryLine(id, parent, body string) string {
	return fmt.Sprintf(`{"type":"message","id":%q,"parentId":%q,"timestamp":"2026-01-02T03:04:05.000Z","message":{%s}}`, id, parent, body)
}

func texts(items []agent.Block) string {
	var out []string
	for _, b := range items {
		s := b.Text
		if b.Joined {
			s += "+"
		}
		if b.Failed {
			s += "!"
		}
		out = append(out, s)
	}
	return strings.Join(out, " | ")
}

func TestBranch(t *testing.T) {
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")
	b := New(t.TempDir())
	s := save(t, b,
		entryLine("u1", "", `"role":"user","content":"hello"`),
		entryLine("a1", "u1", `"role":"assistant","provider":"p","model":"m","stopReason":"toolUse","content":[{"type":"toolCall","id":"c1","name":"edit","arguments":{"path":"/work/a.go","edits":[{"oldText":"a","newText":"b"}]}}]`),
		entryLine("r1", "a1", `"role":"toolResult","toolCallId":"c1","isError":true,"content":[{"type":"text","text":"no match"}]`),
		entryLine("u2", "r1", `"role":"user","content":[{"type":"text","text":"joined"}]`),
		entryLine("a2", "u2", `"role":"assistant","provider":"p","model":"m","stopReason":"stop","usage":{"totalTokens":9},"content":[{"type":"text","text":"done"}]`),
		entryLine("x1", "a2", `"role":"user","content":"abandoned"`),
		entryLine("x2", "x1", `"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"abandoned too"}]`),
		entryLine("u3", "a2", `"role":"user","content":"kept"`),
		entryLine("a3", "u3", `"role":"assistant","stopReason":"error","errorMessage":"overloaded","content":[]`),
	)
	page, err := b.Read(s, -1)
	if err != nil || texts(page.Items) != "hello | 编辑 a.go! | joined+ | done | kept | overloaded" || page.Used != 9 || page.Model != "p/m" || s.Title != "hello" {
		t.Fatal(texts(page.Items), page, err)
	}
	d, err := b.Tool(t.Context(), s, "c1", false, -1)
	if err != nil || d.Name != "Edit" || d.Old != "a" || d.Input != "b" || !d.Failed || !d.Done {
		t.Fatalf("%+v %v", d, err)
	}
	point, err := b.LastTurn(s, -1)
	if err != nil || point.Boundary != "a2" || !b.Materialized(s, point) {
		t.Fatal(point, err)
	}
	if page, err = b.Read(s, point.End); err != nil || texts(page.Items) != "hello | 编辑 a.go! | joined+ | done" {
		t.Fatal(texts(page.Items), err)
	}
}

// Older pages must stay on the branch even where an abandoned one lies between.
func TestPages(t *testing.T) {
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")
	b := New(t.TempDir())
	var lines []string
	parent := ""
	for i := range 400 {
		lines = append(lines, entryLine(fmt.Sprint("x", i), parent, `"role":"user","content":"abandoned"`))
		id := fmt.Sprint("u", i)
		lines = append(lines, entryLine(id, parent, fmt.Sprintf(`"role":"user","content":"%d"`, i)))
		lines = append(lines, entryLine(id+"a", id, `"role":"assistant","stopReason":"stop","content":[]`))
		parent = id + "a"
	}
	s := save(t, b, lines...)
	var all []agent.Block
	pages := 0
	for end := int64(-1); end != 0; pages++ {
		page, err := b.Read(s, end)
		if err != nil || pages > 5 {
			t.Fatal(pages, err)
		}
		all = append(page.Items, all...)
		end = page.Before
	}
	for i, item := range all {
		if item.Text != fmt.Sprint(i) {
			t.Fatal(i, item)
		}
	}
	if len(all) != 400 {
		t.Fatal(len(all))
	}
}
