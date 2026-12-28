package pi

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"runtime"
	"strings"
	"time"

	"moengine/core/internal/lite/agent"
)

type object = map[string]any

// event covers both responses and session events.
type event struct {
	Type, ID, Command, Error string
	Success                  bool
	Data                     json.RawMessage
	Method                   string
	Message                  message
	ToolCallID, ToolName     string
	Args                     json.RawMessage
	IsError                  bool
	Aborted                  bool
	ErrorMessage             string
	Result                   json.RawMessage
	Update                   struct{ Type, Delta string } `json:"assistantMessageEvent"`
}

const pkg = "@earendil-works/pi-coding-agent"

func start(args []string, dir string, env []string) (*agent.Process, error) {
	exe, err := agent.Locate("pi", pkg)
	if err != nil {
		return nil, errors.New("没有找到 pi，请先安装 pi coding agent")
	}
	exe = append(exe, "--mode", "rpc")
	if runtime.GOOS == "windows" && agent.GitBash() == "" {
		// pi would look for any other bash, which may be WSL's.
		exe = append(exe, "--tools", "-bash,+powershell")
	}
	return agent.StartProcess(append(exe, args...), dir, append(env, "PI_SKIP_VERSION_CHECK=1"))
}

type job struct {
	*agent.Inbox
	session agent.Session
	prompt  agent.Prompt
}

func (b *Backend) Job(s agent.Session, p agent.Prompt) agent.Job {
	return &job{agent.NewInbox(), s, p}
}

type run struct {
	*agent.Process
	job     *job
	events  agent.Events
	state   agent.Progress
	first   bool                    // The prompt this run began with has been read.
	waiting map[string]agent.Prompt // Sent, but not accepted yet.
	queued  []agent.Prompt          // Accepted. pi reads them in this order.
	settled bool
	newText bool
	done    bool
	output  int
	bytes   int
	err     error
}

// fork gives pi exactly the history up to the cut. It copies whole sessions, and
// the original may have continued since.
func fork(p agent.Prompt) (path string, cleanup func(), err error) {
	source := p.ForkSource.Path
	if st, err := os.Stat(source); err == nil && st.Size() == p.Fork.End {
		return source, func() {}, nil
	}
	in, err := os.Open(source)
	if err != nil {
		return "", nil, err
	}
	defer in.Close()
	out, err := os.CreateTemp("", "moe-fork-*.jsonl")
	if err != nil {
		return "", nil, err
	}
	cleanup = func() { _ = os.Remove(out.Name()) }
	_, err = io.CopyN(out, in, p.Fork.End)
	if err = errors.Join(err, out.Close()); err != nil {
		cleanup()
		return "", nil, err
	}
	return out.Name(), cleanup, nil
}

func prompt(p agent.Prompt) object {
	var images []object
	for _, im := range p.Images {
		kind, data, _ := strings.Cut(im, ";base64,")
		images = append(images, object{"type": "image", "mimeType": strings.TrimPrefix(kind, "data:"), "data": data})
	}
	cmd := object{"id": p.CID, "type": "prompt", "message": p.Text, "streamingBehavior": "steer"}
	if len(images) > 0 {
		cmd["images"] = images
	}
	return cmd
}

func (j *job) Run(ctx context.Context, ev agent.Events) error {
	defer j.Close()
	env, err := agent.Environ(os.Environ(), j.session, j.prompt)
	if err != nil {
		return err
	}
	// pi rebuilds its system prompt every time it starts.
	args := []string{"--append-system-prompt", agent.Instructions(), "--model", j.prompt.Model, "--thinking", j.prompt.Effort}
	if j.prompt.Fork != nil {
		path, cleanup, err := fork(j.prompt)
		if err != nil {
			return err
		}
		defer cleanup()
		args = append(args, "--fork", path, "--session-id", j.session.ID)
	} else if j.session.Path != "" {
		args = append(args, "--session", j.session.Path)
	} else {
		args = append(args, "--session-id", j.session.ID)
	}
	p, err := start(args, j.session.Cwd, env)
	if err != nil {
		return err
	}
	defer p.Close()
	r := &run{Process: p, job: j, events: ev, state: j.prompt.Initial("pi"), waiting: map[string]agent.Prompt{}, newText: true}
	ev.Native(j.session.ID)
	r.publish()
	if j.prompt.Compacts() {
		r.first = true
		p.Send(object{"id": j.prompt.CID, "type": "compact"})
	} else {
		r.waiting[j.prompt.CID] = j.prompt
		p.Send(prompt(j.prompt))
	}
	p.Send(object{"type": "get_state"}) // For the context window.
	stop := ctx.Done()
	var grace <-chan time.Time
	for !r.done {
		select {
		case line, ok := <-p.Lines:
			if !ok {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return p.Exit("pi")
			}
			var e event
			if json.Unmarshal(line, &e) == nil {
				r.handle(e)
			}
		case <-j.Ready():
			r.steer()
		case <-stop:
			// pi runs commands in groups of their own. Let it end them.
			stop = nil
			grace = time.After(3 * time.Second)
			p.Send(object{"type": "abort"})
		case <-grace:
			return ctx.Err()
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return r.err
}

func (r *run) publish() { r.events.Progress(r.state.Snapshot()) }

func (r *run) steer() {
	if !r.first || r.done || r.job.prompt.Compacts() {
		return
	}
	for _, p := range r.job.Take() {
		r.waiting[p.CID] = p
		r.Send(prompt(p))
	}
}

func (r *run) finishIfIdle() {
	if r.settled && len(r.waiting) == 0 {
		r.done = true
	}
}

func (r *run) response(e event) {
	if e.Command == "compact" {
		if r.done = true; !e.Success {
			r.err = errors.New(cmp.Or(e.Error, "压缩上下文失败"))
		}
		return
	}
	if e.Command == "get_state" {
		var state struct {
			Model struct {
				ID, Provider string
				Window       int `json:"contextWindow"`
			}
		}
		if json.Unmarshal(e.Data, &state) == nil && state.Model.Window > 0 {
			r.events.Window(state.Model.Provider+"/"+state.Model.ID, state.Model.Window)
		}
		return
	}
	p, ok := r.waiting[e.ID]
	if !ok {
		return
	}
	delete(r.waiting, e.ID)
	initial := e.ID == r.job.prompt.CID
	var data struct{ Disposition string }
	_ = json.Unmarshal(e.Data, &data)
	switch {
	case !e.Success && initial:
		r.err, r.done = errors.New(e.Error), true
	case !e.Success: // The next run starts with it.
	case data.Disposition == "handled":
		// An extension consumed it, so it will never appear as read.
		if initial {
			r.first, r.settled = true, true
		} else {
			r.state.Items = append(r.state.Items, p.Block())
		}
	case data.Disposition == "started" && !initial:
		r.settled = false
		if !r.consumed(p.CID) {
			r.queued = append(r.queued, p)
		}
	case !initial:
		if !r.consumed(p.CID) {
			r.queued = append(r.queued, p)
		}
	}
	r.finishIfIdle()
}

func (r *run) consumed(cid string) bool {
	for _, b := range r.state.Items {
		if b.CID == cid {
			return true
		}
	}
	return false
}

func (r *run) handle(e event) {
	switch e.Type {
	case "response":
		r.response(e)
	case "extension_ui_request":
		// Nobody can answer a dialog here. Without a reply the tool would wait.
		switch e.Method {
		case "select", "confirm", "input", "editor":
			r.Send(object{"type": "extension_ui_response", "id": e.ID, "cancelled": true})
		}
		return
	case "agent_start":
		r.settled = false
		r.state.Status = "正在思考"
	case "agent_settled":
		r.settled = true
		r.finishIfIdle()
	case "message_start":
		switch e.Message.Role {
		case "user":
			if !r.first {
				r.first = true
				r.steer()
			} else {
				r.read(strings.TrimSpace(e.Message.text()))
			}
			r.newText = true
		case "assistant":
			r.state.Status, r.state.ActiveTool = "正在思考", false
			r.newText = true
		}
	case "message_update":
		switch e.Update.Type {
		case "thinking_start":
			r.state.Status = "正在思考"
		case "text_start":
			r.state.Status, r.newText = "正在撰写", true
		case "text_delta":
			if e.Update.Delta != "" {
				if r.newText {
					r.state.Items = append(r.state.Items, agent.Block{Kind: "assistant"})
					r.newText = false
				}
				r.state.Items[len(r.state.Items)-1].Text += e.Update.Delta
			}
		}
		r.bytes += len(e.Update.Delta)
		r.state.Output, r.state.Estimated = r.output+(r.bytes+3)/4, true
	case "message_end":
		if e.Message.Role != "assistant" {
			return
		}
		m := e.Message
		r.output += m.Usage.Output
		r.bytes = 0
		r.state.Output, r.state.Estimated = r.output, false
		if m.Usage.TotalTokens > 0 {
			r.state.Used = m.Usage.TotalTokens
		}
		if name := m.model(); name != "" {
			r.state.Model = name
		}
		r.err = nil
		if m.StopReason == "error" {
			r.err = errors.New(agent.Short(cmp.Or(m.ErrorMessage, "模型返回错误"), 1200))
		}
	case "tool_execution_start":
		text := toolStatus(e.ToolName, e.Args)
		r.state.Status, r.state.ActiveTool = text, true
		r.state.Items = append(r.state.Items, agent.Block{Kind: "tool", ToolID: e.ToolCallID, Text: text})
		r.newText = true
	case "tool_execution_end":
		for i := range r.state.Items {
			if r.state.Items[i].ToolID == e.ToolCallID {
				r.state.Items[i].Failed = e.IsError
				if i == len(r.state.Items)-1 {
					r.state.Status, r.state.ActiveTool = "正在思考", false
				}
			}
		}
	case "compaction_start":
		r.state.Status, r.state.ActiveTool = "正在压缩上下文", false
	case "compaction_end":
		if len(e.Result) > 0 && string(e.Result) != "null" && !e.Aborted {
			r.state.Items = append(r.state.Items, agent.Block{Kind: "compact", Text: "已压缩上下文"})
			r.state.Used = 0
		}
		r.state.Status, r.newText = "正在思考", true
	case "auto_retry_start":
		r.state.Status, r.state.ActiveTool = "请求失败，正在重试", false
	default:
		return
	}
	r.publish()
}

// read marks a steered message as seen. pi may report it before accepting it.
func (r *run) read(text string) {
	if len(r.queued) > 0 {
		p := r.queued[0]
		r.queued = r.queued[1:]
		r.state.Items = append(r.state.Items, p.Block())
		return
	}
	for _, p := range r.waiting {
		if strings.TrimSpace(p.Text) == text {
			r.state.Items = append(r.state.Items, p.Block())
			return
		}
	}
}
