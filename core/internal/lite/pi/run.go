package pi

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"runtime"
	"slices"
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
	backend *Backend
	session agent.Session
	prompt  agent.Prompt
}

func (b *Backend) Job(s agent.Session, p agent.Prompt) agent.Job {
	return &job{agent.NewInbox(), b, s, p}
}

type run struct {
	*agent.Process
	job      *job
	events   agent.Events
	state    agent.Progress
	first    bool                    // The prompt this run began with has been read.
	waiting  map[string]agent.Prompt // Sent, but not accepted yet.
	queued   []agent.Prompt          // Accepted. pi reads them in this order.
	settled  bool
	newText  bool
	done     bool
	stopping bool
	output   int
	bytes    int
	err      error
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
	p, model := j.resume()
	if p == nil {
		var cleanup func()
		var err error
		if p, cleanup, err = j.launch(); err != nil {
			return err
		}
		defer cleanup()
		model = j.prompt.Model
	}
	keep := false
	defer func() {
		if !keep {
			p.Close()
		}
	}()
	r := &run{Process: p, job: j, events: ev, state: j.prompt.Initial("pi"), waiting: map[string]agent.Prompt{}, newText: true}
	ev.Native(j.session.ID)
	if model != j.prompt.Model {
		provider, id, _ := strings.Cut(j.prompt.Model, "/")
		p.Send(object{"type": "set_model", "provider": provider, "modelId": id})
	} else {
		r.open()
	}
	r.publish()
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
			r.line(line)
		case <-j.Ready():
			r.answer()
			r.steer()
		case <-stop:
			// pi runs commands in groups of their own. Let it end them.
			stop = nil
			r.stopping = true
			grace = time.After(3 * time.Second)
			p.Send(object{"type": "abort"})
			r.dismiss() // It waits for these before it stops.
		case <-grace:
			return ctx.Err()
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if r.err == nil {
		r.dismiss()
		keep = j.park(p)
	}
	return r.err
}

// launch starts a pi for this conversation. cleanup may run once pi has answered.
func (j *job) launch() (p *agent.Process, cleanup func(), err error) {
	// It may serve later turns too.
	env, err := agent.Environ(os.Environ(), j.session, agent.Prompt{})
	if err != nil {
		return nil, nil, err
	}
	cleanup = func() {}
	// pi rebuilds its system prompt every time it starts.
	args := []string{"--append-system-prompt", agent.Instructions(), "--model", j.prompt.Model, "--thinking", j.prompt.Effort}
	if j.prompt.Fork != nil {
		var path string
		if path, cleanup, err = fork(j.prompt); err != nil {
			return nil, nil, err
		}
		args = append(args, "--fork", path, "--session-id", j.session.ID)
	} else if j.session.Path != "" {
		args = append(args, "--session", j.session.Path)
	} else {
		args = append(args, "--session-id", j.session.ID)
	}
	if p, err = start(args, j.session.Cwd, env); err != nil {
		cleanup()
	}
	return p, cleanup, err
}

// resident is what a kept pi was doing, to notice that it no longer fits.
type resident struct {
	model, path string
	size, mtime int64
}

func stamp(path string) (size, mtime int64) {
	if st, err := os.Stat(path); err == nil {
		return st.Size(), st.ModTime().UnixNano()
	}
	return -1, 0
}

func (j *job) resume() (*agent.Process, string) {
	p, was, ok := j.backend.warm.Take(j.session.ID)
	if !ok {
		return nil, ""
	}
	// A terminal may have continued the conversation since.
	size, mtime := stamp(was.path)
	if j.prompt.Fork != nil || was.path != j.session.Path || size != was.size || mtime != was.mtime {
		p.Close()
		return nil, ""
	}
	return p, was.model
}

func (j *job) park(p *agent.Process) bool {
	native := cmp.Or(j.session.Native, j.session.ID)
	path := cmp.Or(j.session.Path, j.backend.Find(native).Path)
	size, mtime := stamp(path)
	if size < 0 {
		return false
	}
	// An extension may have moved it to another session or model.
	p.Send(object{"type": "get_state"})
	j.backend.warm.Park(j.session.ID, p, resident{j.prompt.Model, path, size, mtime}, func(line []byte) bool {
		var e struct {
			Type, Command, ID, Method string
			Data                      state
		}
		if json.Unmarshal(line, &e) != nil {
			return true
		}
		switch e.Type {
		case "agent_start": // Nobody would see this turn.
			return false
		case "extension_ui_request":
			if asks(e.Method) {
				p.Send(object{"type": "extension_ui_response", "id": e.ID, "cancelled": true})
			}
		case "response":
			return e.Command != "get_state" || e.Data.SessionID == native && e.Data.model() == j.prompt.Model
		}
		return true
	})
	return true
}

type state struct {
	SessionID string
	Model     struct {
		ID, Provider string
		Window       int `json:"contextWindow"`
	}
}

func (s state) model() string { return s.Model.Provider + "/" + s.Model.ID }

func (r *run) open() {
	j := r.job
	if j.prompt.Compacts() {
		r.first = true
		r.Send(object{"id": j.prompt.CID, "type": "compact"})
	} else {
		r.waiting[j.prompt.CID] = j.prompt
		r.Send(object{"type": "set_thinking_level", "level": j.prompt.Effort})
		r.Send(prompt(j.prompt))
	}
	r.Send(object{"type": "get_state"}) // For the context window.
}

func asks(method string) bool {
	return slices.Contains([]string{"select", "confirm", "input", "editor"}, method)
}

// line keeps dialogs apart: their message is text, not a session message.
func (r *run) line(b []byte) {
	var head struct{ Type string }
	if json.Unmarshal(b, &head) != nil {
		return
	}
	if head.Type != "extension_ui_request" {
		var e event
		if json.Unmarshal(b, &e) == nil {
			r.handle(e)
		}
		return
	}
	var d struct {
		ID, Method, Title, Message, Placeholder, Prefill string
		Options                                          []string
		Timeout                                          int64
	}
	if json.Unmarshal(b, &d) != nil && d.ID == "" || !asks(d.Method) {
		return // Only decoration for a terminal.
	}
	r.state.Asks = append(r.state.Asks, agent.Ask{ID: d.ID, Kind: d.Method, Title: d.Title, Message: d.Message, Options: d.Options, Placeholder: d.Placeholder, Text: d.Prefill})
	if r.stopping {
		r.dismiss()
		return
	}
	if d.Timeout > 0 {
		// pi goes on by itself then, without saying so.
		time.AfterFunc(time.Duration(d.Timeout)*time.Millisecond, func() {
			r.job.Answer(agent.Answer{ID: d.ID, Cancelled: true})
		})
	}
	r.publish()
}

func (r *run) answer() {
	for _, a := range r.job.Answers() {
		i := slices.IndexFunc(r.state.Asks, func(q agent.Ask) bool { return q.ID == a.ID })
		if i < 0 {
			continue
		}
		reply := object{"type": "extension_ui_response", "id": a.ID}
		switch {
		case a.Cancelled:
			reply["cancelled"] = true
		case r.state.Asks[i].Kind == "confirm":
			reply["confirmed"] = a.Confirmed
		default:
			reply["value"] = a.Value
		}
		r.Send(reply)
		r.state.Asks = slices.Delete(r.state.Asks, i, i+1)
		r.publish()
	}
}

// dismiss cancels what nobody will answer any more.
func (r *run) dismiss() {
	for _, q := range r.state.Asks {
		r.Send(object{"type": "extension_ui_response", "id": q.ID, "cancelled": true})
	}
	r.state.Asks = nil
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
		var s state
		if json.Unmarshal(e.Data, &s) == nil && s.Model.Window > 0 {
			r.events.Window(s.model(), s.Model.Window)
		}
		return
	}
	if e.Command == "set_model" {
		if e.Success {
			r.open()
		} else {
			r.err, r.done = errors.New(e.Error), true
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
	case data.Disposition == "started":
		r.settled = false
		if !initial && !r.consumed(p.CID) {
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
