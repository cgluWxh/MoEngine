package codex

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"time"

	"moengine/core/internal/lite/agent"
)

type object = map[string]any

type message struct {
	ID     json.RawMessage
	Method string
	Params json.RawMessage
	Result json.RawMessage
	Error  *struct{ Message string }
}

// client speaks to one app-server over stdio. Only its owner's loop uses it.
type client struct {
	*agent.Process
	next    int
	pending map[string]func(json.RawMessage, error)
}

func start(dir string, env []string) (*client, error) {
	exe, err := agent.Locate("codex", "@openai/codex")
	if err != nil {
		return nil, errors.New("没有找到 codex，请先安装 Codex CLI")
	}
	p, err := agent.StartProcess(append(exe, "app-server"), dir, env)
	if err != nil {
		return nil, err
	}
	c := &client{Process: p, pending: map[string]func(json.RawMessage, error){}}
	c.call("initialize", object{"clientInfo": object{"name": "moengine", "title": "MoEngine", "version": "1"}}, nil)
	c.Send(object{"method": "initialized"})
	return c, nil
}

func (c *client) call(method string, params any, done func(json.RawMessage, error)) {
	c.next++
	id, _ := json.Marshal(c.next)
	c.pending[string(id)] = done
	c.Send(object{"id": c.next, "method": method, "params": params})
}

// handle settles responses and requests. It returns notifications only.
func (c *client) handle(line []byte) (message, bool) {
	var m message
	if json.Unmarshal(line, &m) != nil {
		return m, false
	}
	if m.Method != "" && len(m.ID) > 0 {
		// Nobody is watching a prompt here, so nothing beyond the sandbox is granted.
		c.Send(object{"id": m.ID, "error": object{"code": -32601, "message": "MoEngine cannot answer interactive requests"}})
		return m, false
	}
	if m.Method != "" {
		return m, true
	}
	if done, ok := c.pending[string(m.ID)]; ok {
		delete(c.pending, string(m.ID))
		var err error
		if m.Error != nil {
			err = errors.New(m.Error.Message)
		}
		if done != nil {
			done(m.Result, err)
		}
	}
	return m, false
}

// request runs one call on a server of its own.
func request(ctx context.Context, method string, params, out any) error {
	c, err := start("", os.Environ())
	if err != nil {
		return err
	}
	defer c.Close()
	finished := false
	c.call(method, params, func(raw json.RawMessage, e error) {
		finished = true
		if err = e; err == nil && out != nil {
			err = json.Unmarshal(raw, out)
		}
	})
	for !finished {
		select {
		case line, ok := <-c.Lines:
			if !ok {
				return c.Exit("Codex")
			}
			c.handle(line)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return err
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
	*client
	job    *job
	events agent.Events
	state  agent.Progress
	thread string
	turn   string
	sent   map[string]agent.Prompt // Steered, but not yet shown as read.
	blocks map[string]int          // Item ID to its reply or tool.
	tool   string
	base   int // Output tokens of earlier turns in this thread.
	seen   bool
	done   bool
	err    error
	failed error
	output int // Reported for this turn.
	bytes  int // Streamed since that report.
	quota  agent.Windows
}

// Writes stay in the conversation's directory and the temporary ones. Network
// access is what lets a sandboxed command reach $MOE_CLI on this machine.
func settings(s agent.Session, p agent.Prompt) object {
	return object{
		"cwd": s.Cwd, "model": p.Model, "sandbox": "workspace-write", "approvalPolicy": "never",
		"config":                object{"sandbox_workspace_write.network_access": true},
		"developerInstructions": agent.Instructions(),
	}
}

func input(p agent.Prompt) []object {
	var in []object
	for _, im := range p.Images {
		in = append(in, object{"type": "image", "url": im})
	}
	if p.Text != "" {
		in = append(in, object{"type": "text", "text": p.Text, "text_elements": []any{}})
	}
	return in
}

func (j *job) Run(ctx context.Context, ev agent.Events) error {
	defer j.Close()
	env, err := agent.Environ(os.Environ(), j.session, j.prompt)
	if err != nil {
		return err
	}
	clean := leftovers(j.session.Cwd)
	c, err := start(j.session.Cwd, env)
	if err != nil {
		return err
	}
	defer func() {
		c.Close()
		if ctx.Err() != nil {
			clean()
		}
	}()
	r := &run{client: c, job: j, events: ev, state: j.prompt.Initial("Codex"), sent: map[string]agent.Prompt{}, blocks: map[string]int{}}
	r.publish()
	r.open()
	stop := ctx.Done()
	var grace <-chan time.Time
	for !r.done {
		select {
		case line, ok := <-c.Lines:
			if !ok {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return c.Exit("Codex")
			}
			if m, ok := c.handle(line); ok {
				r.notice(m)
			}
		case <-j.Ready():
			r.steer()
		case <-stop:
			// Codex runs commands in groups of their own. Let it end them.
			stop = nil
			grace = time.After(3 * time.Second)
			if r.turn == "" {
				return ctx.Err()
			}
			c.call("turn/interrupt", object{"threadId": r.thread, "turnId": r.turn}, nil)
		case <-grace:
			return ctx.Err()
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return r.err
}

func (r *run) fail(err error) { r.err, r.done = err, true }

func (r *run) open() {
	j := r.job
	method, params := "thread/start", settings(j.session, j.prompt)
	if fork := j.prompt.Fork; fork != nil {
		method = "thread/fork"
		params["threadId"], params["lastTurnId"], params["excludeTurns"] = j.prompt.ForkSource.Native, fork.Boundary, true
	} else if j.session.Path != "" {
		method = "thread/resume"
		params["threadId"], params["excludeTurns"] = j.session.Native, true
	}
	r.call(method, params, func(raw json.RawMessage, err error) {
		var out struct{ Thread struct{ ID string } }
		if err == nil {
			err = json.Unmarshal(raw, &out)
		}
		if err == nil && out.Thread.ID == "" {
			err = errors.New("Codex 没有返回对话编号，请更新 CLI")
		}
		if err != nil {
			r.fail(err)
			return
		}
		r.thread = out.Thread.ID
		r.events.Native(r.thread)
		r.state.Status = "正在思考"
		r.publish()
		started := func(_ json.RawMessage, err error) {
			if err != nil {
				r.fail(err)
			}
		}
		if j.prompt.Compacts() {
			r.call("thread/compact/start", object{"threadId": r.thread}, started)
			return
		}
		r.call("turn/start", object{"threadId": r.thread, "clientUserMessageId": j.prompt.CID, "input": input(j.prompt), "model": j.prompt.Model, "effort": j.prompt.Effort}, started)
	})
}

func (r *run) steer() {
	if r.turn == "" || r.done || r.job.prompt.Compacts() {
		return
	}
	for _, p := range r.job.Take() {
		r.sent[p.CID] = p
		r.call("turn/steer", object{"threadId": r.thread, "expectedTurnId": r.turn, "clientUserMessageId": p.CID, "input": input(p)}, func(_ json.RawMessage, err error) {
			if err != nil {
				delete(r.sent, p.CID) // The next run starts with it.
			}
		})
	}
}

func (r *run) publish() { r.events.Progress(r.state.Snapshot()) }

func (r *run) notice(m message) {
	var p struct {
		ThreadID string
		ItemID   string
		Delta    string
		Item     liveItem
		Turn     struct {
			ID, Status string
			Error      *struct{ Message string }
		}
		Error struct {
			Message string
		}
		WillRetry  bool
		TokenUsage struct {
			Total, Last struct{ TotalTokens, OutputTokens int }
			Window      int `json:"modelContextWindow"`
		}
		RateLimits rateLimits
	}
	if json.Unmarshal(m.Params, &p) != nil {
		return
	}
	if m.Method == "account/rateLimits/updated" {
		if q, ok := p.RateLimits.merge(r.quota); ok {
			r.quota = q
			r.events.Quota(q)
		}
		return
	}
	if p.ThreadID != r.thread || r.thread == "" {
		return // A subagent's own thread.
	}
	switch m.Method {
	case "turn/started":
		r.turn = p.Turn.ID
		r.steer()
		return
	case "turn/completed":
		r.done = true
		r.err = r.failed
		if p.Turn.Status == "failed" && p.Turn.Error != nil {
			r.err = explain(p.Turn.Error.Message)
		} else if p.Turn.Status == "completed" {
			r.err = nil
		}
		return
	case "error":
		if p.WillRetry {
			r.state.Status, r.state.ActiveTool = "连接中断，正在重试", false
		} else {
			r.failed = explain(p.Error.Message)
		}
	case "item/started":
		r.begin(p.Item)
	case "item/agentMessage/delta":
		r.write(p.ItemID, p.Delta)
		r.bytes += len(p.Delta)
		r.estimate()
	case "item/completed":
		r.finish(p.Item)
	case "thread/tokenUsage/updated":
		u := p.TokenUsage
		if !r.seen {
			r.seen, r.base = true, u.Total.OutputTokens-u.Last.OutputTokens
		}
		r.bytes, r.output = 0, max(0, u.Total.OutputTokens-r.base)
		r.state.Output, r.state.Estimated = r.output, false
		if u.Last.TotalTokens > 0 {
			r.state.Used = u.Last.TotalTokens
		}
		if u.Window > 0 {
			r.events.Window(r.state.Model, u.Window)
		}
	default:
		return
	}
	r.publish()
}

// Codex reports usage after each reply. Estimate only until then.
func (r *run) estimate() {
	r.state.Output, r.state.Estimated = r.output+(r.bytes+3)/4, true
}

func explain(text string) error {
	if strings.Contains(text, "401") {
		text += "\n请在终端运行 codex login"
	}
	return errors.New(agent.Short(text, 1200))
}

func (r *run) write(id, text string) {
	if text == "" {
		return
	}
	i, ok := r.blocks[id]
	if !ok {
		i = len(r.state.Items)
		r.blocks[id] = i
		r.state.Items = append(r.state.Items, agent.Block{Kind: "assistant"})
	}
	r.state.Status, r.state.ActiveTool = "正在撰写", false
	r.state.Items[i].Text += text
}

func (r *run) begin(it liveItem) {
	switch it.Type {
	case "userMessage":
		if p, ok := r.sent[it.ClientID]; ok {
			delete(r.sent, it.ClientID)
			r.state.Items = append(r.state.Items, p.Block())
			r.state.Status, r.state.ActiveTool = "正在思考", false
		}
	case "agentMessage", "plan":
		r.state.Status, r.state.ActiveTool = "正在撰写", false
	case "reasoning":
		if !r.state.ActiveTool {
			r.state.Status = "正在思考"
		}
	case "contextCompaction":
		r.state.Status, r.state.ActiveTool = "正在压缩上下文", false
	default:
		text := it.tool().status()
		if text == "" {
			return
		}
		r.tool = it.ID
		r.blocks[it.ID] = len(r.state.Items)
		r.state.Status, r.state.ActiveTool = text, true
		r.state.Items = append(r.state.Items, agent.Block{Kind: "tool", ToolID: it.ID, Text: text})
	}
}

func (r *run) finish(it liveItem) {
	switch it.Type {
	case "agentMessage", "plan":
		if i, ok := r.blocks[it.ID]; ok {
			r.state.Items[i].Text = it.Text
		} else {
			r.write(it.ID, it.Text)
		}
	case "contextCompaction":
		r.state.Items = append(r.state.Items, agent.Block{Kind: "compact", Text: "已压缩上下文"})
		r.state.Status = "正在思考"
	default:
		i, ok := r.blocks[it.ID]
		if !ok {
			// Some calls are reported only once they are over.
			if r.begin(it); it.tool().status() == "" {
				return
			}
			i = r.blocks[it.ID]
		}
		if i >= len(r.state.Items) || r.state.Items[i].Kind != "tool" {
			return
		}
		r.state.Items = slices.Clone(r.state.Items)
		r.state.Items[i].Failed = it.Status == "failed" || it.Status == "declined"
		if r.tool == it.ID {
			r.state.Status, r.state.ActiveTool = "正在思考", false
		}
	}
}
