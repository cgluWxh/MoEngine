//go:build unix

package lite

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDisconnectQueueResume(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	t.Setenv("PATH", home+":"+os.Getenv("PATH"))
	// A fake CLI writes the current turn before it finishes. No external account or network.
	script := `#!/bin/sh
set -eu
read -r prompt
mkdir -p projects/test
case "$*" in
 *--session-id*) mode=new;;
 *--resume*) mode=resume;;
 *) exit 2;;
esac
echo "$mode" >> calls
file=projects/test/` + testID + `.jsonl
printf '{"type":"user","cwd":"%s","message":{"content":"%s"}}\n' "$PWD" "$mode" >> "$file"
echo '{"type":"stream_event","event":{"type":"content_block_start","content_block":{"type":"text"}}}'
echo '{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"answer"}}}'
reply='{"type":"assistant","message":{"model":"sonnet","content":[{"type":"text","text":"answer"}]}}'
echo "$reply" >> "$file"
echo "$reply"
echo '{"type":"rate_limit_event","rate_limit_info":{"unifiedWindows":{"five_hour":{"utilization":0.5}}}}'
while [ ! -f release ]; do sleep 0.02; done
echo '{"type":"result","modelUsage":{"sonnet":{"contextWindow":200000}}}'
`
	if err := os.WriteFile(filepath.Join(home, "claude"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(testRoutes(t, home))
	defer srv.Close()
	client := &http.Client{Timeout: 4 * time.Second}
	url := func(op string) string { return srv.URL + "/api/chat/" + op + "/" + testID }
	post := func(n int) {
		t.Helper()
		body := fmt.Sprintf(`{"cwd":%q,"cid":"00000000-0000-4000-a000-00000000000%d","text":"hi","model":"sonnet","effort":"high"}`, home, n)
		res, err := client.Post(url("send"), "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != 204 {
			t.Fatal(res.Status)
		}
	}
	snapshot := func(done bool) {
		t.Helper()
		res, err := client.Get(url("events"))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		scan := bufio.NewScanner(res.Body)
		for scan.Scan() {
			line, ok := strings.CutPrefix(scan.Text(), "data: ")
			if !ok {
				continue
			}
			var data struct{ Run run }
			if err = json.Unmarshal([]byte(line), &data); err != nil {
				t.Fatal(err)
			}
			r := data.Run
			if r.Error != "" {
				t.Fatal(r.Error)
			}
			if done && r.ID == "" && len(r.Queue) == 0 {
				return
			}
			if !done && len(r.Live.Items) == 2 && r.Live.Items[1].Text == "answer" && len(r.Queue) == 1 {
				return
			}
		}
		t.Fatal("missing snapshot", scan.Err())
	}
	post(1)
	post(1)
	post(2)
	snapshot(false)
	snapshot(false)
	history := func(want int) {
		t.Helper()
		res, err := client.Get(url("history"))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var data struct {
			Page   struct{ Items []any }
			Window int
		}
		if err = json.NewDecoder(res.Body).Decode(&data); err != nil || len(data.Page.Items) != want || want > 0 && data.Window != 200000 {
			t.Fatalf("history: %+v %v", data, err)
		}
	}
	history(0)
	if err := os.WriteFile(filepath.Join(home, "release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	snapshot(true)
	history(4)
	calls, err := os.ReadFile(filepath.Join(home, "calls"))
	if err != nil || string(calls) != "new\nresume\n" {
		t.Fatal(string(calls), err)
	}
}
