package claude

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"moengine/core/internal/lite/agent"
)

func TestToolDetails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	output := strings.Repeat("测试", 600)
	transcript := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"call1","name":"Bash","input":{"description":"check","command":"go test\n./..."}},{"type":"tool_use","id":"call2","name":"Read","input":{"file_path":"/src/chat.go","offset":120,"limit":121}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"call2","content":[{"type":"text","text":"abc"}]},{"type":"tool_result","tool_use_id":"call1","is_error":true,"content":"` + output + `"}]}}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"call3","name":"Edit","input":{"file_path":"/src/chat.go","old_string":"old","new_string":"new"}}]}}
`
	if err := os.WriteFile(path, []byte(transcript), 0600); err != nil {
		t.Fatal(err)
	}
	page, err := Read(path, -1)
	if err != nil || len(page.Items) != 3 || page.Items[0].Text != "执行 go test ./..." || !page.Items[0].Failed || page.Items[1].Text != "读取 chat.go:120-240" {
		t.Fatalf("%+v %v", page, err)
	}
	get := func(id string, full bool) *agent.ToolDetail {
		t.Helper()
		d, err := ReadTool(t.Context(), path, id, full)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	d := get("call1", false)
	if !d.Truncated || !d.Failed || !utf8.ValidString(d.Output) || len(d.Output)+len(d.Input)+len(d.Description) > 2048 {
		t.Fatal(d)
	}
	if get("call1", true).Output != output || get("call2", false).Output != "abc\n" {
		t.Fatal("wrong tool output")
	}
	if d := get("call3", false); d.Old != "old" || d.Input != "new" || d.Done {
		t.Fatal(d)
	}
	if _, err := ReadTool(t.Context(), path, "call", true); !os.IsNotExist(err) {
		t.Fatal("partial ID matched")
	}
}
