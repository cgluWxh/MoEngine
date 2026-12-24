package claude

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHistoryPages(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	var b strings.Builder
	for i := 0; i < 155; i++ {
		fmt.Fprintf(&b, `{"type":"user","message":{"content":"%d"}}`+"\n", i)
	}
	b.WriteString(`{"type":"user","message":{"content":[{"type":"tool_result","content":"` + strings.Repeat("x", 100000) + `"}]}}
{"type":"assistant","isSidechain":true,"message":{"content":[{"type":"text","text":"hidden"}]}}
{"type":"system","subtype":"compact_boundary"}
{"type":"user","isCompactSummary":true,"message":{"content":"hidden"}}
{"type":"assistant","message":{"model":"sonnet","usage":{"input_tokens":20,"cache_read_input_tokens":50},"content":[{"type":"text","text":"before"},{"type":"tool_use","name":"Read","input":{"file_path":"main.go"}},{"type":"text","text":"after"}]}}
{"type":"user","mes`)
	if err := os.WriteFile(path, []byte(b.String()), 0600); err != nil {
		t.Fatal(err)
	}
	last, err := Read(path, -1)
	if err != nil || last.Before == 0 || last.Used != 70 {
		t.Fatalf("tail cursor=%d used=%d error=%v", last.Before, last.Used, err)
	}
	first, err := Read(path, last.Before)
	if err != nil || first.Before != 0 {
		t.Fatal(err, first.Before)
	}
	if last.End != int64(b.Len()) || first.End != last.Before || last.Items[0].Offset != last.Before || first.Items[0].Offset != 0 {
		t.Fatal("record offsets must stay absolute across pages")
	}
	all := append(first.Items, last.Items...)
	if len(all) != 159 {
		t.Fatal(len(all))
	}
	for i := 0; i < 155; i++ {
		if all[i].Text != fmt.Sprint(i) {
			t.Fatalf("wrong row %d: %s", i, all[i].Text)
		}
	}
	if all[155].Kind != "compact" || all[156].Text != "before" || all[157].Kind != "tool" || all[158].Text != "after" {
		t.Fatal(all[155:])
	}
}

func TestHistoryWokenTurn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	line := func(kind, entry, at, extra string) string {
		return fmt.Sprintf(`{"type":%q,"entrypoint":%q,"timestamp":%q%s,"message":{"content":[{"type":"text","text":"x"}]}}`+"\n", kind, entry, at, extra)
	}
	const notice = `,"origin":{"kind":"task-notification"}`
	data := line("user", "cli", "1", "") + line("assistant", "cli", "2", "") + line("user", "cli", "3", notice) + line("assistant", "cli", "4", "") +
		line("user", "sdk-cli", "5", notice) + line("assistant", "sdk-cli", "6", "") + line("user", "cli", "7", notice) + line("user", "cli", "8", "")
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	page, err := Read(path, -1)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, b := range page.Items {
		got = append(got, b.At+":"+b.Since)
	}
	if strings.Join(got, " ") != "1: 2: 4:3 6: 8:" {
		t.Fatal(got)
	}
}

func TestHistoryJoinedMessage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	line := func(mode, prompt, extra string) string {
		return fmt.Sprintf(`{"type":"attachment","timestamp":"1","attachment":{"type":"queued_command","commandMode":%q,"prompt":%s%s}}`+"\n", mode, prompt, extra)
	}
	data := line("prompt", `"typed"`, `,"origin":{"kind":"human"}`) +
		line("prompt", `[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AA=="}},{"type":"text","text":"sent"}]`, "") +
		line("prompt", `"from another agent"`, `,"origin":{"kind":"peer"}`) +
		line("task-notification", `"done"`, "") +
		`{"type":"attachment","attachment":{"type":"file","prompt":"x"}}` + "\n"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	page, err := Read(path, -1)
	if err != nil {
		t.Fatal(err)
	}
	if b := page.Items; len(b) != 2 || !b[0].Joined || b[0].Text != "typed" || b[1].Text != "sent" || len(b[1].Images) != 1 {
		t.Fatalf("%+v", b)
	}
}
