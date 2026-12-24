//go:build !windows

package claude

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLiveToolAndOutput(t *testing.T) {
	dir := t.TempDir()
	const script = `#!/bin/sh
case " $* " in *" --autocompact 400000 "*) ;; *) exit 1 ;; esac
read -r _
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
	err := Run(context.Background(), Session{Cwd: dir}, Prompt{AutoCompact: 400000}, NewInput(Prompt{}), func(p Progress) {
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

func TestMessageJoinsRun(t *testing.T) {
	dir := t.TempDir()
	const script = `#!/bin/sh
case " $* " in *" --replay-user-messages "*) ;; *) exit 1 ;; esac
read -r _
echo '{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"description":"test"}}]}}'
read -r line
case "$line" in *'"uuid":"second"'*) ;; *) exit 1 ;; esac
cat <<'EOF'
{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"a"}]}
{"type":"user","isReplay":true,"uuid":"second","message":{"content":[{"type":"text","text":"change course"}]}}
{"type":"assistant","message":{"content":[{"type":"text","text":"ok"}]}}
{"type":"result"}
EOF
read -r _
cat <<'EOF'
{"type":"system","subtype":"background_tasks_changed","tasks":[]}
{"type":"user","isReplay":true,"uuid":"third","message":{"content":[{"type":"text","text":"and this"}]}}
{"type":"assistant","message":{"content":[{"type":"text","text":"done"}]}}
{"type":"result"}
EOF
cat >/dev/null
`
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	first := Prompt{CID: "first", Text: "start"}
	in := NewInput(first)
	var last Progress
	err := Run(ctx, Session{Cwd: dir}, first, in, func(p Progress) {
		last = p
		switch n := len(p.Items); {
		case n == 2 && p.ActiveTool:
			in.Send(Prompt{CID: "second", Text: "change course"})
		case n == 4:
			in.Send(Prompt{CID: "third", Text: "and this"}) // Background work goes on.
		}
	}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, b := range last.Items {
		got = append(got, b.Kind+":"+b.Text)
	}
	if s := strings.Join(got, "|"); s != "user:start|tool:执行 test|user:change course|assistant:ok|user:and this|assistant:done" {
		t.Fatal(s)
	}
	if in.Send(first) {
		t.Fatal("a finished run accepted a message")
	}
}
