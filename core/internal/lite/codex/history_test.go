package codex

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"moengine/core/internal/lite/agent"
)

const (
	oldID   = "019e3672-d112-7311-9560-590000000001"
	childID = "01a2bbea-f0ff-7a83-821c-fe0000000002"
)

func save(t *testing.T, home, id string, lines ...string) {
	t.Helper()
	dir := filepath.Join(home, ".codex", "sessions", "2026", "01", "02")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	for _, l := range lines {
		kind, payload, _ := strings.Cut(l, " ")
		fmt.Fprintf(&out, `{"timestamp":"2026-01-02T03:04:05.000Z",%s,"payload":%s}`+"\n", kind, payload)
	}
	if err := os.WriteFile(filepath.Join(dir, "rollout-2026-01-02T03-04-05-"+id+".jsonl"), []byte(out.String()), 0600); err != nil {
		t.Fatal(err)
	}
}

func shape(items []agent.Block) string {
	var out []string
	for _, b := range items {
		s := b.Kind + ":" + b.Text
		if b.Failed {
			s += "!"
		}
		if b.Joined {
			s += "+"
		}
		out = append(out, s)
	}
	return strings.Join(out, " | ")
}

func TestVersions(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", "")
	b := New(home)
	save(t, home, oldID,
		`"type":"session_meta" {"id":"`+oldID+`","cwd":"/work","source":"cli"}`,
		// Raw messages only: injected context is not something the person said.
		`"type":"event_msg" {"type":"task_started","turn_id":"t1"}`,
		`"type":"response_item" {"type":"message","role":"user","content":[{"type":"input_text","text":"# AGENTS.md instructions for /work"},{"type":"input_text","text":"<environment_context>x</environment_context>"}]}`,
		`"type":"turn_context" {"turn_id":"t1","model":"gpt-5"}`,
		`"type":"response_item" {"type":"message","role":"user","content":[{"type":"input_text","text":"<image name=[Image #1]>"},{"type":"input_image","image_url":"data:image/png;base64,AA=="},{"type":"input_text","text":"</image>"},{"type":"input_text","text":"first"}]}`,
		`"type":"response_item" {"type":"function_call","name":"shell","arguments":"{\"command\":[\"bash\",\"-lc\",\"make test\"]}","call_id":"c1"}`,
		`"type":"response_item" {"type":"function_call_output","call_id":"c1","output":"{\"output\":\"Exit code: 2\\nboom\"}"}`,
		`"type":"response_item" {"type":"message","role":"assistant","content":[{"type":"output_text","text":"one"}]}`,
		`"type":"event_msg" {"type":"task_complete","turn_id":"t1"}`,
		// Events beside the raw messages, and a patch with its display item.
		`"type":"event_msg" {"type":"task_started","turn_id":"t2"}`,
		`"type":"response_item" {"type":"message","role":"user","content":[{"type":"input_text","text":"second"}]}`,
		`"type":"event_msg" {"type":"user_message","message":"second"}`,
		`"type":"response_item" {"type":"custom_tool_call","name":"apply_patch","call_id":"c2","input":"*** Update File: a.go"}`,
		`"type":"event_msg" {"type":"item_completed","turn_id":"t2","item":{"type":"FileChange","id":"c2","status":"completed","changes":{"/work/a.go":{"type":"update","unified_diff":"@@ -1 +1 @@\n-a\n+b\n"}}}}`,
		`"type":"event_msg" {"type":"agent_message","message":"two"}`,
		`"type":"response_item" {"type":"message","role":"assistant","content":[{"type":"output_text","text":"two"}]}`,
		`"type":"event_msg" {"type":"task_complete","turn_id":"t2"}`,
		// Scripted calls are listed one by one instead of as a script.
		`"type":"event_msg" {"type":"task_started","turn_id":"t3"}`,
		`"type":"event_msg" {"type":"item_completed","turn_id":"t3","item":{"type":"UserMessage","content":[{"type":"text","text":"third"}]}}`,
		`"type":"response_item" {"type":"custom_tool_call","name":"exec","call_id":"c3","input":"await tools.exec_command({cmd:\"ls\"})"}`,
		`"type":"event_msg" {"type":"item_completed","turn_id":"t3","item":{"type":"CommandExecution","id":"exec-1","status":"completed","command":["/bin/bash","-lc","ls"],"aggregated_output":"a.go","exit_code":0}}`,
		`"type":"event_msg" {"type":"item_completed","turn_id":"t3","item":{"type":"UserMessage","content":[{"type":"text","text":"also"}]}}`,
		`"type":"event_msg" {"type":"item_completed","turn_id":"t3","item":{"type":"AgentMessage","content":[{"type":"Text","text":"three"}]}}`,
		`"type":"event_msg" {"type":"token_count","info":{"last_token_usage":{"total_tokens":77},"model_context_window":1000}}`,
		`"type":"event_msg" {"type":"task_complete","turn_id":"t3"}`,
	)
	s := b.Find(oldID)
	if s.Title != "first" && s.Title != "[图片] first" || s.Cwd != "/work" || s.Model != "gpt-5" || len(b.List()) != 1 {
		t.Fatalf("%+v", s)
	}
	page, err := b.Read(s, -1)
	want := "user:first | tool:执行 make test! | assistant:one | user:second | tool:编辑 a.go | assistant:two | user:third | tool:执行 ls | user:also+ | assistant:three"
	if err != nil || shape(page.Items) != want || len(page.Items[0].Images) != 1 || page.Used != 77 || page.Window != 1000 {
		t.Fatalf("%v\n%s\n%s", err, shape(page.Items), want)
	}
	for id, want := range map[string]string{"c1": "make test", "c2": "/work/a.go\n@@ -1 +1 @@", "exec-1": "ls"} {
		d, err := b.Tool(t.Context(), s, id, false, -1)
		if err != nil || !d.Done || !strings.Contains(d.Input, want) || d.Failed != (id == "c1") {
			t.Fatalf("%s: %+v %v", id, d, err)
		}
	}
}

func TestForkedHistory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", "")
	b := New(home)
	turn := func(n int, id, text string) []string {
		return []string{
			fmt.Sprintf(`"ordinal":%d,"type":"event_msg" {"type":"task_started","turn_id":"%s"}`, n, id),
			fmt.Sprintf(`"ordinal":%d,"type":"event_msg" {"type":"item_completed","turn_id":"%s","item":{"type":"UserMessage","content":[{"type":"text","text":"%s"}]}}`, n+1, id, text),
			fmt.Sprintf(`"ordinal":%d,"type":"event_msg" {"type":"task_complete","turn_id":"%s"}`, n+2, id),
		}
	}
	lines := append([]string{`"ordinal":0,"type":"session_meta" {"cwd":"/work","source":"vscode"}`}, turn(1, "a", "shared")...)
	save(t, home, oldID, append(lines, turn(4, "b", "original only")...)...)
	meta := `"ordinal":4,"type":"session_meta" {"cwd":"/work","source":"vscode","forked_from_id":"` + oldID + `","forked_from_ordinal_exclusive":4}`
	save(t, home, childID, meta)
	parent, child := b.Find(oldID), b.Find(childID)
	point, err := b.LastTurn(child, -1)
	if err != nil || point.Boundary != "a" || point.End > b.Size(parent) || b.Materialized(child, point) {
		t.Fatal(point, err)
	}
	save(t, home, childID, append([]string{meta}, turn(5, "c", "fork only")...)...)
	child = b.Find(childID)
	page, err := b.Read(child, -1)
	if err != nil || shape(page.Items) != "user:shared | user:fork only" || !b.Materialized(child, point) {
		t.Fatal(shape(page.Items), err)
	}
	if page, err = b.Read(child, page.Items[1].Offset); err != nil || shape(page.Items) != "user:shared" {
		t.Fatal(shape(page.Items), err)
	}
	if _, err = b.Read(child, b.Size(child)+1); err == nil {
		t.Fatal("read past the end")
	}
}

func TestPages(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", "")
	b := New(home)
	lines := []string{`"type":"session_meta" {"cwd":"/work"}`}
	for i := range 400 {
		lines = append(lines,
			fmt.Sprintf(`"type":"event_msg" {"type":"task_started","turn_id":"t%d"}`, i),
			fmt.Sprintf(`"type":"event_msg" {"type":"item_completed","turn_id":"t%d","item":{"type":"UserMessage","content":[{"type":"text","text":"%d"}]}}`, i, i))
	}
	save(t, home, oldID, lines...)
	s := b.Find(oldID)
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
	if len(all) != 400 || pages != 3 {
		t.Fatal(len(all), pages)
	}
}

func TestUnwrap(t *testing.T) {
	for in, want := range map[string]string{
		`/bin/bash -lc 'echo '\''hi'\'''`: `echo 'hi'`,
		`/bin/zsh -lc "echo \"$A\""`:      `echo "$A"`,
		`bash -c ls`:                      `ls`,
		`python a.py`:                     `python a.py`,
		`'C:\Program Files\PowerShell\7\pwsh.exe' -NoProfile -Command 'ls "a b"'`: `ls "a b"`,
		`powershell.exe -Command Get-Date`:                                        `Get-Date`,
	} {
		if got := unwrap(in); got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
}

func TestConfiguredModel(t *testing.T) {
	c := catalog{agent.Catalog{Model: "a", Models: []agent.Model{{ID: "a", Efforts: efforts, Effort: "low"}, {ID: "b", Efforts: []string{"low"}, Effort: "low"}}}}
	c.prefer("", "high")
	if c.Model != "a" || c.Models[0].Effort != "high" {
		t.Fatal(c)
	}
	if c.prefer("b", "max"); c.Model != "b" || c.Models[1].Effort != "low" {
		t.Fatal(c)
	}
	if c.prefer("own", "minimal"); c.Model != "own" || len(c.Models) != 3 || c.Models[0].Effort != "minimal" {
		t.Fatal(c)
	}
}

func TestPowerShellCommand(t *testing.T) {
	c := script([]string{`C:\pwsh.exe`, "-NoProfile", "-Command", "[Console]::OutputEncoding=[System.Text.Encoding]::UTF8;\nls 'x'"})
	if c.name != "PowerShell" || c.input != "ls 'x'" {
		t.Errorf("%+v", c)
	}
	if c = script([]string{"bash", "-lc", "powershell -Command x"}); c.name != "Bash" || c.input != "powershell -Command x" {
		t.Errorf("%+v", c)
	}
}
