//go:build unix

package lite

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"moengine/core/internal/lite/agent"
)

// fakeModel answers both APIs. A prompt "RUN <command> END" makes the agent run
// it; anything else gets a short reply.
func fakeModel(t *testing.T) *httptest.Server {
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			fmt.Fprint(w, `{"data":[],"models":[]}`)
			return
		}
		var body struct{ Input, Messages []json.RawMessage }
		_ = json.NewDecoder(r.Body).Decode(&body)
		n++
		items := append(body.Input, body.Messages...)
		last := string(items[len(items)-1])
		command := ""
		if _, rest, ok := strings.Cut(last, "RUN "); ok && strings.Contains(last, `"role":"user"`) {
			command, _, _ = strings.Cut(rest, " END")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		event := func(v map[string]any) {
			b, _ := json.Marshal(v)
			fmt.Fprintf(w, "event: %v\ndata: %s\n\n", v["type"], b)
			w.(http.Flusher).Flush()
		}
		type m = map[string]any
		if strings.HasSuffix(r.URL.Path, "/responses") {
			event(m{"type": "response.created", "response": m{"id": fmt.Sprint("r", n)}})
			item := m{"type": "message", "id": fmt.Sprint("m", n), "role": "assistant", "content": []m{{"type": "output_text", "text": fmt.Sprint("answer ", n)}}}
			if command != "" {
				args, _ := json.Marshal(m{"cmd": command})
				item = m{"type": "function_call", "id": fmt.Sprint("f", n), "call_id": fmt.Sprint("call_", n), "name": "exec_command", "arguments": string(args)}
			} else {
				event(m{"type": "response.output_item.added", "output_index": 0, "item": m{"type": "message", "id": item["id"], "role": "assistant", "content": []m{}}})
				event(m{"type": "response.output_text.delta", "item_id": item["id"], "output_index": 0, "content_index": 0, "delta": fmt.Sprint("answer ", n)})
			}
			event(m{"type": "response.output_item.done", "output_index": 0, "item": item})
			event(m{"type": "response.completed", "response": m{"id": fmt.Sprint("r", n), "usage": m{"input_tokens": 100, "output_tokens": 20, "total_tokens": 120}}})
			return
		}
		chunk := func(delta m, finish any) {
			b, _ := json.Marshal(m{"id": "c", "object": "chat.completion.chunk", "choices": []m{{"index": 0, "delta": delta, "finish_reason": finish}}, "usage": m{"prompt_tokens": 100, "completion_tokens": 20, "total_tokens": 120}})
			fmt.Fprintf(w, "data: %s\n\n", b)
		}
		if command != "" {
			args, _ := json.Marshal(m{"command": command})
			chunk(m{"role": "assistant", "tool_calls": []m{{"index": 0, "id": fmt.Sprint("call_", n), "type": "function", "function": m{"name": "bash", "arguments": string(args)}}}}, nil)
			chunk(m{}, "tool_calls")
		} else {
			chunk(m{"role": "assistant", "content": fmt.Sprint("answer ", n)}, nil)
			chunk(m{}, "stop")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv
}

// Real CLIs against a local model: MOE_AGENT_BIN names the directory that holds
// codex and pi. Skipped elsewhere, so the suite needs neither.
func TestRealAgents(t *testing.T) {
	bin := os.Getenv("MOE_AGENT_BIN")
	if bin == "" {
		t.Skip("set MOE_AGENT_BIN to the directory of codex and pi")
	}
	for _, name := range []string{"codex", "pi"} {
		t.Run(name, func(t *testing.T) { realAgent(t, bin, name) })
	}
}

func realAgent(t *testing.T, bin, name string) {
	// Codex refuses a home below the system temporary directory.
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	home, err := os.MkdirTemp(cache, "moe-agents-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	model := fakeModel(t)
	write := func(path, text string) {
		t.Helper()
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0700), os.WriteFile(path, []byte(text), 0600)); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(home, ".codex/config.toml"), fmt.Sprintf("model=\"gpt-5.5\"\nmodel_provider=\"mock\"\n[model_providers.mock]\nname=\"mock\"\nbase_url=%q\nwire_api=\"responses\"\n", model.URL+"/v1"))
	write(filepath.Join(home, ".pi/agent/models.json"), fmt.Sprintf(`{"providers":{"mock":{"baseUrl":%q,"api":"openai-completions","apiKey":"x","models":[{"id":"m1","name":"Mock","reasoning":true,"input":["text","image"]},{"id":"m2","name":"Other"}]}}}`, model.URL+"/v1"))
	write(filepath.Join(home, ".pi/agent/extensions/gate.ts"), `export default function (pi: any) {
	pi.on("tool_call", async (event: any, ctx: any) => {
		const command = event.input.command ?? ""
		if (command.includes("asks-select") && await ctx.ui.select("Run?\n" + command, ["Yes", "No"]) !== "Yes") return { block: true, reason: "denied" }
		if (command.includes("asks-confirm") && !await ctx.ui.confirm("Run?", command)) return { block: true, reason: "denied" }
		if (command.includes("asks-briefly") && !await ctx.ui.confirm("Run?", command, { timeout: 400 })) return { block: true, reason: "expired" }
	})
}
`)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(home, ".pi/agent"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	work := filepath.Join(home, "work")
	write(filepath.Join(work, "a.txt"), "x")
	mux := testRoutes(t, home)
	engine := map[string]string{"codex": "gpt-5.5", "pi": "mock/m1"}[name]
	call := func(method, path string, body any, code int) []byte {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, "/api/chat/"+path, jsonBody(t, body)))
		if w.Code != code {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		return w.Body.Bytes()
	}
	turn := 0
	send := func(id, text string, images ...string) string {
		t.Helper()
		turn++
		cid := fmt.Sprintf("00000000-0000-4000-a000-%012d", turn)
		call("POST", "send/"+id, map[string]any{"cwd": work, "cid": cid, "agent": name, "model": engine, "effort": "low", "text": text, "images": images}, 204)
		return cid
	}
	history := func(id string) (page agent.Page, s agent.Session) {
		t.Helper()
		var out struct {
			Page    agent.Page
			Session agent.Session
		}
		if err := json.Unmarshal(call("GET", "history/"+id, nil, 200), &out); err != nil {
			t.Fatal(err)
		}
		return out.Page, out.Session
	}
	srv := httptest.NewServer(mux)
	defer srv.Close()
	state := func(id string) (r run) {
		t.Helper()
		res, err := http.Get(srv.URL + "/api/chat/events/" + id)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out struct{ Run run }
		dec := make([]byte, 1<<20)
		n, _ := res.Body.Read(dec)
		line, _, _ := strings.Cut(strings.TrimPrefix(string(dec[:n]), "data: "), "\n\n")
		// The job is an interface and never leaves the server.
		if err := json.Unmarshal([]byte(line), &out); err != nil {
			t.Fatal(err, line)
		}
		return out.Run
	}
	until := func(id, what string, ok func(run) bool) run {
		t.Helper()
		end := time.Now().Add(20 * time.Second)
		for {
			r := state(id)
			if ok(r) {
				return r
			}
			if time.Now().After(end) {
				t.Fatalf("%s: %+v", what, r)
			}
			time.Sleep(30 * time.Millisecond)
		}
	}
	idle := func(id string) run {
		t.Helper()
		return until(id, "idle", func(r run) bool { return r.ID == "" && len(r.Queue) == 0 })
	}
	shape := func(items []agent.Block) string {
		var out []string
		for _, b := range items {
			s := b.Kind
			if b.Failed {
				s += "!"
			}
			if b.Joined {
				s += "+"
			}
			out = append(out, s)
		}
		return strings.Join(out, " ")
	}

	// A message sent while a tool runs joins the same turn.
	first := send(testID, `RUN echo $MOE_CHAT_SESSION; curl -s -o /dev/null -w %{http_code} `+model.URL+`; sleep 2 END`)
	until(testID, "tool", func(r run) bool { return r.Live.ActiveTool })
	send(testID, "steer")
	r := until(testID, "steered", func(r run) bool { return len(r.Queue) == 0 })
	if r.ID != first && r.ID != "" {
		t.Fatal("the message started another run")
	}
	if r = idle(testID); r.Error != "" {
		t.Fatal(r.Error)
	}
	page, s := history(testID)
	if shape(page.Items) != "user tool user+ assistant" || s.Agent != name || s.ID != testID || s.Cwd != work || page.Used == 0 {
		t.Fatalf("%s %+v", shape(page.Items), s)
	}
	var tool agent.ToolDetail
	if err := json.Unmarshal(call("GET", "tool/"+testID+"/"+page.Items[1].ToolID, nil, 200), &tool); err != nil {
		t.Fatal(err)
	}
	if tool.Name != "Bash" || !tool.Done || !strings.Contains(tool.Output, testID) || !strings.Contains(tool.Output, "200") {
		t.Fatalf("command could not reach this conversation or the local port: %+v", tool)
	}

	// Failure, then a second process continues the same conversation, with an image.
	send(testID, "RUN exit 3 END", "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==")
	idle(testID)
	page, _ = history(testID)
	if shape(page.Items) != "user tool user+ assistant user tool! assistant" || len(page.Items[4].Images) != 1 || page.Items[4].Text != "RUN exit 3 END" {
		t.Fatalf("%s %+v", shape(page.Items), page.Items[4:])
	}

	// A fork keeps history up to its cut even though the original goes on.
	call("POST", "fork/"+testID, map[string]any{"child": secondID, "rev": 0}, 204)
	send(testID, "only in the original")
	idle(testID)
	if page, s = history(secondID); len(page.Items) != 7 || s.Agent != name {
		t.Fatalf("%s %+v", shape(page.Items), s)
	}
	send(secondID, "only in the fork")
	if r = idle(secondID); r.Error != "" {
		t.Fatal(r.Error)
	}
	page, _ = history(secondID)
	if shape(page.Items) != "user tool user+ assistant user tool! assistant user assistant" || page.Items[7].Text != "only in the fork" {
		t.Fatalf("%s %+v", shape(page.Items), page.Items)
	}
	send(secondID, "again")
	idle(secondID)
	if page, _ = history(secondID); len(page.Items) != 11 {
		t.Fatal(shape(page.Items))
	}

	call("PATCH", "title/"+testID, map[string]string{"title": "新标题"}, 204)
	var list struct {
		Items  []summary
		Agents []agentOption
	}
	for range 200 {
		if err := json.Unmarshal(call("GET", "sessions", nil, 200), &list); err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(list.Agents, func(o agentOption) bool { return o.ID == name }) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	seen := map[string]string{}
	for _, s := range list.Items {
		seen[s.ID] = s.Title
	}
	if len(list.Items) != 2 || seen[testID] != "新标题" || seen[secondID] == "" {
		t.Fatalf("%+v", list.Items)
	}
	i := slices.IndexFunc(list.Agents, func(o agentOption) bool { return o.ID == name })
	if i < 0 || list.Agents[i].Model == "" || list.Agents[i].Effort == "" {
		t.Fatalf("%+v", list.Agents)
	}

	// Stopping ends the command too, and leaves nothing behind.
	nap := map[string]string{"codex": "41.7", "pi": "42.7"}[name]
	cid := send(testID, "RUN sleep "+nap+" END")
	until(testID, "tool", func(r run) bool { return r.Live.ActiveTool })
	time.Sleep(300 * time.Millisecond)
	call("POST", "control/"+testID, map[string]string{"action": "stop", "cid": cid}, 204)
	if r = idle(testID); r.Error != "已停止" {
		t.Fatal(r.Error)
	}
	procs, _ := filepath.Glob("/proc/[0-9]*/cmdline")
	for _, p := range procs {
		if b, _ := os.ReadFile(p); strings.Contains(string(b), "sleep\x00"+nap) {
			t.Fatal("the command survived", p)
		}
	}
	files, _ := os.ReadDir(work)
	if len(files) != 1 {
		t.Fatal("left in the working directory: ", files)
	}
	call("POST", "send/"+testID, map[string]any{"cwd": work, "cid": cidOne, "agent": "claude", "model": "sonnet", "effort": "low", "text": "x"}, 409)

	send(testID, "/compact")
	if r = idle(testID); r.Error != "" && name == "codex" {
		t.Fatal(r.Error)
	}
	if page, _ = history(testID); name == "codex" && page.Items[len(page.Items)-1].Kind != "compact" {
		t.Fatal(shape(page.Items))
	}
	if name != "pi" {
		return
	}

	output := func(id string) string {
		t.Helper()
		if r := idle(id); r.Error != "" {
			t.Fatal(r.Error)
		}
		page, _ := history(id)
		for _, b := range slices.Backward(page.Items) {
			if b.Kind == "tool" {
				var d agent.ToolDetail
				if err := json.Unmarshal(call("GET", "tool/"+id+"/"+b.ToolID, nil, 200), &d); err != nil {
					t.Fatal(err)
				}
				return strings.TrimSpace(d.Output)
			}
		}
		return ""
	}
	asks := func(id string) agent.Ask {
		t.Helper()
		return until(id, "question", func(r run) bool { return len(r.Live.Asks) == 1 }).Live.Asks[0]
	}
	answer := func(id string, a agent.Answer, code int) {
		t.Helper()
		call("POST", "control/"+id, map[string]any{"action": "answer", "answer": a}, code)
	}

	// Extensions ask people, and wait for exactly their answer.
	const third = "00000000-0000-4000-8000-0000000000c3"
	send(third, "RUN echo asks-select $PPID END")
	q := asks(third)
	if q.Kind != "select" || !slices.Equal(q.Options, []string{"Yes", "No"}) || !strings.HasPrefix(q.Title, "Run?\n") {
		t.Fatalf("%+v", q)
	}
	time.Sleep(200 * time.Millisecond)
	if r = state(third); r.Live.Status != "等你回答" || r.ID == "" {
		t.Fatalf("%+v", r.Live)
	}
	answer(third, agent.Answer{ID: q.ID, Value: "Yes"}, 204)
	answer(third, agent.Answer{ID: q.ID, Value: "No"}, 409)
	pid, ok := strings.CutPrefix(output(third), "asks-select ")
	if !ok {
		t.Fatal(output(third))
	}
	send(third, "RUN echo asks-confirm $PPID END")
	q = asks(third)
	if q.Kind != "confirm" || !strings.Contains(q.Message, "asks-confirm") {
		t.Fatalf("%+v", q)
	}
	answer(third, agent.Answer{ID: q.ID, Confirmed: true}, 204)
	if out := output(third); out != "asks-confirm "+pid {
		t.Fatal("another process, or no answer: ", out, pid)
	}
	send(third, "RUN echo asks-confirm END")
	answer(third, agent.Answer{ID: asks(third).ID}, 204)
	if out := output(third); out != "denied" {
		t.Fatal(out)
	}
	send(third, "RUN echo asks-briefly END")
	asks(third)
	if out := output(third); out != "expired" {
		t.Fatal(out)
	}

	// The kept process follows the chosen model, and carries no turn that would go stale.
	engine = "mock/m2"
	send(third, "RUN echo $PPID.$MOE_CHAT_TURN. END")
	if out := output(third); out != pid+".." {
		t.Fatal(out, pid)
	}
	if page, _ = history(third); page.Model != engine {
		t.Fatal(page.Model)
	}

	// It is given up once something else has touched the history.
	paths, _ := filepath.Glob(filepath.Join(home, ".pi/agent/sessions/*/*"+third+".jsonl"))
	if len(paths) != 1 {
		t.Fatal(paths)
	}
	if err := os.Chtimes(paths[0], time.Now(), time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	send(third, "RUN echo $PPID END")
	if out := output(third); out == pid || out == "" {
		t.Fatal("kept a stale process ", out)
	}

	// Stopping does not wait for an answer.
	cid = send(third, "RUN echo asks-confirm END")
	asks(third)
	begun := time.Now()
	call("POST", "control/"+third, map[string]string{"action": "stop", "cid": cid}, 204)
	if r = idle(third); r.Error != "已停止" || len(r.Live.Asks) > 0 || time.Since(begun) > 2*time.Second {
		t.Fatal(r.Error, r.Live.Asks, time.Since(begun))
	}
}
