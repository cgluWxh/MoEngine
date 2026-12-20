//go:build !windows

package claude

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestLiveToolAndOutput(t *testing.T) {
	dir := t.TempDir()
	const script = `#!/bin/sh
case " $* " in *" --autocompact 400000 "*) ;; *) exit 1 ;; esac
cat >/dev/null
cat <<'EOF'
{"type":"stream_event","event":{"type":"message_start"}}
{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"abcdefgh"}}}
{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"input_json_delta","partial_json":"1234"}}}
{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"description":"test"}}],"usage":{"output_tokens":5}}}
{"type":"stream_event","event":{"type":"message_delta","usage":{"output_tokens":5}}}
{"type":"stream_event","event":{"type":"message_start"}}
{"type":"stream_event","event":{"type":"message_delta","usage":{"output_tokens":7}}}
{"type":"result"}
EOF
`
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	var states []Progress
	err := Run(context.Background(), Session{Cwd: dir}, Prompt{AutoCompact: 400000}, func(p Progress) {
		states = append(states, p)
	}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(states) != 8 || states[2].Output != 2 || states[3].Output != 3 || !states[3].Estimated {
		t.Fatalf("stream estimates: %+v", states)
	}
	if p := states[5]; !p.ActiveTool || len(p.Items) != 2 || p.Items[1].Text != p.Status || p.Output != 5 || p.Estimated {
		t.Fatalf("active tool: %+v", p)
	}
	if p := states[7]; p.ActiveTool || p.Status != "正在思考" || len(p.Items) != 2 || p.Output != 12 {
		t.Fatalf("next message: %+v", p)
	}
}
