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
