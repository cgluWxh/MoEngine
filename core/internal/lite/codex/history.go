package codex

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"

	"moengine/core/internal/lite/agent"
)

type payload struct {
	Type, Role, Name, Input, Arguments string
	Message                            string
	ID                                 string
	Cwd, Model                         string
	Turn                               string `json:"turn_id"`
	Call                               string `json:"call_id"`
	Output                             json.RawMessage
	Content                            []content
	Item                               item
	Images                             []string
	Turns                              int `json:"num_turns"`
	Action                             struct{ Query string }
	Info                               struct {
		Last struct {
			Total int `json:"total_tokens"`
		} `json:"last_token_usage"`
		Window int `json:"model_context_window"`
	}
	Pass struct {
		Turn string `json:"turn_id"`
	} `json:"internal_chat_message_metadata_passthrough"`
	Attribution struct {
		Turn string `json:"turn_id"`
	} `json:"turn_attribution"`
	ForkedFrom string          `json:"forked_from_id"`
	ForkedAt   *int64          `json:"forked_from_ordinal_exclusive"`
	Source     json.RawMessage `json:"source"`
	Thread     string          `json:"thread_source"`
}

func (p payload) turn() string { return cmp.Or(p.Turn, p.Attribution.Turn, p.Pass.Turn) }

type record struct {
	Timestamp, Type string
	Payload         payload
	start, end      int64
}

// transcript reads a rollout as one file. A forked rollout holds only what came
// after the fork and names how much of its parent precedes that.
type transcript struct {
	parts []part
	size  int64
}
type part struct {
	file         *os.File
	start, limit int64
}

func (t *transcript) Close() {
	for _, p := range t.parts {
		p.file.Close()
	}
}

func (t *transcript) ReadAt(b []byte, off int64) (int, error) {
	n := 0
	for _, p := range t.parts {
		if len(b) == n {
			break
		}
		if at := off + int64(n) - p.start; at >= 0 && at < p.limit {
			want := min(int64(len(b)-n), p.limit-at)
			got, err := p.file.ReadAt(b[n:n+int(want)], at)
			n += got
			if int64(got) < want {
				return n, cmp.Or(err, io.ErrUnexpectedEOF)
			}
		}
	}
	if n < len(b) {
		return n, io.EOF
	}
	return n, nil
}

func (b *Backend) open(s agent.Session) (*transcript, error) {
	t := &transcript{}
	path, limit := s.Path, int64(-1)
	for range 64 {
		f, err := os.Open(path)
		if err != nil {
			t.Close()
			return nil, err
		}
		if limit < 0 {
			st, err := f.Stat()
			if err != nil {
				f.Close()
				t.Close()
				return nil, err
			}
			limit = st.Size()
		}
		t.parts = append(t.parts, part{file: f, limit: limit})
		parent, at := forkedFrom(f)
		if parent == "" {
			break
		}
		if path = b.path(parent); path == "" {
			break // The parent was deleted. Show what this file still has.
		}
		if limit, err = b.prefix(path, at); err != nil {
			t.Close()
			return nil, err
		}
	}
	slices.Reverse(t.parts)
	for i := range t.parts {
		t.parts[i].start = t.size
		t.size += t.parts[i].limit
	}
	return t, nil
}

func forkedFrom(f *os.File) (string, int64) {
	line, _ := bufio.NewReaderSize(io.NewSectionReader(f, 0, 4<<20), 64<<10).ReadBytes('\n')
	var r record
	if json.Unmarshal(line, &r) != nil || r.Type != "session_meta" || r.Payload.ForkedAt == nil {
		return "", 0
	}
	return r.Payload.ForkedFrom, *r.Payload.ForkedAt
}

// prefix finds where an ordinal begins. Rollouts only grow, so it never moves.
func (b *Backend) prefix(path string, ordinal int64) (int64, error) {
	key := prefixKey{path, ordinal}
	b.mu.Lock()
	n, ok := b.prefixes[key]
	b.mu.Unlock()
	if ok {
		return n, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	read := bufio.NewReaderSize(f, 256<<10)
	var pos int64
	for {
		line, err := read.ReadBytes('\n')
		var r struct{ Ordinal *int64 }
		if len(line) > 0 && json.Unmarshal(line, &r) == nil && r.Ordinal != nil && *r.Ordinal >= ordinal {
			break
		}
		if err == io.EOF {
			// Not written yet, or an incomplete last line: use what is complete.
			return pos, nil
		}
		if err != nil {
			return 0, err
		}
		pos += int64(len(line))
	}
	b.mu.Lock()
	b.prefixes[key] = pos
	b.mu.Unlock()
	return pos, nil
}

func (b *Backend) Size(s agent.Session) int64 {
	t, err := b.open(s)
	if err != nil {
		return 0
	}
	defer t.Close()
	return t.size
}

// records parses complete lines and gives each the turn it belongs to.
func records(data []byte, start int64) []record {
	var out []record
	turn, first := "", -1
	for len(data) > 0 {
		n := bytes.IndexByte(data, '\n') + 1
		if n == 0 {
			n = len(data)
		}
		line := data[:n]
		data = data[n:]
		var r record
		err := json.Unmarshal(line, &r)
		r.start, r.end = start, start+int64(n)
		start = r.end
		if err != nil {
			continue
		}
		if t := r.Payload.turn(); t != "" {
			if turn == "" {
				first = len(out)
			}
			turn = t
		}
		r.Payload.Turn = turn
		out = append(out, r)
	}
	// A window may begin in the middle of a turn.
	if first > 0 && out[first].Payload.Type != "task_started" {
		for i := range first {
			out[i].Payload.Turn = out[first].Payload.Turn
		}
	}
	return out
}

var imageTag = regexp.MustCompile(`^\s*</?image\b[^>]*>\s*$`)
var injected = regexp.MustCompile(`^\s*(?:<[a-z_]+[\s>]|# AGENTS\.md instructions)`)

func userBlock(parts []content, raw bool) (agent.Block, bool) {
	b := agent.Block{Kind: "user"}
	var text []string
	for _, c := range parts {
		if url := cmp.Or(c.ImageURL, c.URL); url != "" || strings.Contains(strings.ToLower(c.Type), "image") {
			kind, _, _ := strings.Cut(strings.TrimPrefix(url, "data:"), ";base64,")
			if strings.HasPrefix(url, "data:") && agent.ImageType(kind) {
				b.Images = append(b.Images, url)
			} else {
				text = append(text, "[图片]")
			}
			continue
		}
		if c.Text == "" || imageTag.MatchString(c.Text) || raw && injected.MatchString(c.Text) {
			continue
		}
		text = append(text, c.Text)
	}
	b.Text = strings.TrimSpace(strings.Join(text, "\n"))
	// An editor extension puts its own context before what the person typed.
	if strings.HasPrefix(b.Text, "# Context from my IDE setup:") {
		if _, own, ok := strings.Cut(b.Text, "## My request for Codex:"); ok {
			b.Text = strings.TrimSpace(own)
		}
	}
	return b, b.Text != "" || len(b.Images) > 0
}

func replyText(parts []content) string {
	var out strings.Builder
	for _, c := range parts {
		out.WriteString(c.Text)
	}
	return strings.TrimSpace(out.String())
}

// blocks chooses one source per turn. Versions differ in which of the display
// items, the older events and the raw model messages they save.
func blocks(rows []record) []agent.Block {
	const raw, events, items = 0, 1, 2
	source := map[string]int{}
	covered := map[string]bool{} // Calls that also have a display item.
	inner := map[string]bool{}   // Turns whose scripted calls are listed one by one.
	failed := map[string]bool{}
	for _, r := range rows {
		p := r.Payload
		switch {
		case p.Type == "item_completed":
			switch p.Item.Type {
			case "UserMessage", "AgentMessage", "ContextCompaction":
				source[p.Turn] = items
			}
			if p.Item.tool().name != "" {
				covered[p.Item.ID] = true
				if strings.HasPrefix(p.Item.ID, "exec-") && p.Item.Type == "CommandExecution" {
					inner[p.Turn] = true
				}
			}
		case r.Type == "event_msg" && (p.Type == "user_message" || p.Type == "agent_message"):
			source[p.Turn] = max(source[p.Turn], events)
		case strings.HasSuffix(p.Type, "_call_output"):
			failed[p.Call] = outputFailed(outputText(p.Output))
		}
	}
	var out []agent.Block
	spoken := map[string]bool{} // Turns that already have their first message.
	add := func(r record, b agent.Block) {
		b.Offset, b.At = r.start, r.Timestamp
		out = append(out, b)
	}
	user := func(r record, parts []content, raw bool) {
		if b, ok := userBlock(parts, raw); ok {
			b.Joined = r.Payload.Turn != "" && spoken[r.Payload.Turn]
			spoken[r.Payload.Turn] = true
			add(r, b)
		}
	}
	reply := func(r record, text string) {
		if text = strings.TrimSpace(text); text != "" {
			add(r, agent.Block{Kind: "assistant", Text: text})
		}
	}
	for _, r := range rows {
		p := r.Payload
		from := source[p.Turn]
		switch r.Type {
		case "compacted":
			add(r, agent.Block{Kind: "compact", Text: "已压缩上下文"})
		case "event_msg":
			switch p.Type {
			case "item_completed":
				switch p.Item.Type {
				case "UserMessage":
					user(r, p.Item.Content, false)
				case "AgentMessage":
					reply(r, replyText(p.Item.Content))
				case "Plan":
					reply(r, p.Item.Text)
				default:
					if text := p.Item.tool().status(); text != "" {
						add(r, agent.Block{Kind: "tool", ToolID: p.Item.ID, Text: text, Failed: p.Item.failed()})
					}
				}
			case "user_message":
				if from == events {
					parts := []content{{Text: p.Message}}
					for _, url := range p.Images {
						parts = append(parts, content{URL: url})
					}
					user(r, parts, false)
				}
			case "agent_message":
				if from == events {
					reply(r, p.Message)
				}
			case "error":
				if p.Message != "" {
					add(r, agent.Block{Kind: "error", Text: agent.Short(p.Message, 1200)})
				}
			case "thread_rolled_back":
				for range p.Turns {
					i := len(out) - 1
					for i >= 0 && (out[i].Kind != "user" || out[i].Joined) {
						i--
					}
					out = out[:max(0, i)]
				}
			}
		case "response_item":
			switch {
			case p.Type == "message" && from == raw && p.Role == "user":
				user(r, p.Content, true)
			case p.Type == "message" && from == raw && p.Role == "assistant":
				reply(r, replyText(p.Content))
			case strings.HasSuffix(p.Type, "_call"):
				if covered[p.Call] || inner[p.Turn] && (p.Name == "exec" || p.Name == "wait") || p.Name == "wait" {
					continue
				}
				if text := p.tool().status(); text != "" {
					add(r, agent.Block{Kind: "tool", ToolID: cmp.Or(p.Call, p.ID), Text: text, Failed: failed[p.Call]})
				}
			}
		}
	}
	return out
}

func (b *Backend) Read(s agent.Session, end int64) (agent.Page, error) {
	page := agent.Page{Items: []agent.Block{}}
	t, err := b.open(s)
	if err != nil {
		return page, err
	}
	defer t.Close()
	if end < 0 {
		end = t.size
	}
	if end > t.size {
		return page, errors.New("历史文件已变化，请刷新")
	}
	data, start, err := agent.ReadWindow(t, end, 6<<20)
	if err != nil {
		return page, err
	}
	page.Before, page.End = start, end
	rows := records(data, start)
	items := blocks(rows)
	if len(items) > 150 {
		// Cut before a message: a turn is only understood as a whole.
		i := len(items) - 150
		for i > 0 && (items[i].Kind != "user" || items[i].Joined) {
			i--
		}
		if i > 0 {
			page.Before = turnStart(rows, items[i].Offset)
			items = items[i:]
		}
	}
	page.Items = append(page.Items, items...)
	for _, r := range slices.Backward(rows) {
		p := r.Payload
		if page.Model == "" && r.Type == "turn_context" {
			page.Model = p.Model
		}
		if page.Used == 0 && p.Type == "token_count" {
			page.Used, page.Window = p.Info.Last.Total, p.Info.Window
		}
	}
	return page, nil
}

func turnStart(rows []record, offset int64) int64 {
	i := slices.IndexFunc(rows, func(r record) bool { return r.start == offset })
	for j := i; j >= 0 && rows[j].Payload.Turn == rows[i].Payload.Turn; j-- {
		if rows[j].Payload.Type == "task_started" {
			return rows[j].start
		}
	}
	return offset
}

func (b *Backend) Tool(ctx context.Context, s agent.Session, id string, full bool, end int64) (*agent.ToolDetail, error) {
	t, err := b.open(s)
	if err != nil {
		return nil, err
	}
	defer t.Close()
	if end < 0 || end > t.size {
		end = t.size
	}
	scan := bufio.NewScanner(io.NewSectionReader(t, 0, end))
	scan.Buffer(nil, 64<<20)
	needle := []byte(id)
	var d agent.ToolDetail
	for scan.Scan() {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !bytes.Contains(scan.Bytes(), needle) {
			continue
		}
		var r record
		if json.Unmarshal(scan.Bytes(), &r) != nil {
			continue
		}
		p := r.Payload
		if p.Type == "item_completed" && p.Item.ID == id {
			if c := p.Item.tool(); c.name != "" {
				d = c.detail()
				d.Done, d.Failed = true, p.Item.failed()
				break
			}
		}
		if strings.HasSuffix(p.Type, "_call") && cmp.Or(p.Call, p.ID) == id {
			d = p.tool().detail()
			d.Done = p.Type == "web_search_call"
		}
		if strings.HasSuffix(p.Type, "_call_output") && p.Call == id && d.Name != "" {
			d.Output = outputText(p.Output)
			d.Done, d.Failed = true, outputFailed(d.Output)
		}
	}
	if err = scan.Err(); err != nil {
		return nil, err
	}
	if d.Name == "" {
		return nil, os.ErrNotExist
	}
	if !full {
		d.Truncate()
	}
	return &d, nil
}

func (b *Backend) LastTurn(s agent.Session, end int64) (agent.ForkPoint, error) {
	none := errors.New("还没有已完成的对话轮次，暂时不能分叉")
	t, err := b.open(s)
	if err != nil {
		return agent.ForkPoint{}, err
	}
	defer t.Close()
	if end < 0 {
		end = t.size
	}
	if end > t.size {
		return agent.ForkPoint{}, errors.New("分叉点所在历史已变化")
	}
	for end > 0 {
		data, start, err := agent.ReadWindow(t, end, 6<<20)
		if err != nil {
			return agent.ForkPoint{}, err
		}
		if start >= end {
			break
		}
		for _, r := range slices.Backward(records(data, start)) {
			if r.Payload.Type == "thread_rolled_back" {
				return agent.ForkPoint{}, errors.New("这段历史刚被回退，请先发送一条消息再分叉")
			}
			if r.Payload.Type == "task_complete" && r.Payload.Turn != "" {
				return agent.ForkPoint{Parent: s.ID, Boundary: r.Payload.Turn, End: r.end}, nil
			}
		}
		end = start
	}
	return agent.ForkPoint{}, none
}

func (b *Backend) Materialized(s agent.Session, p agent.ForkPoint) bool {
	f, err := os.Open(s.Path)
	if err != nil {
		return false
	}
	defer f.Close()
	parent, _ := forkedFrom(f)
	found := parent != "" // Everything in this file already follows the fork.
	scan := bufio.NewScanner(f)
	scan.Buffer(nil, 64<<20)
	for scan.Scan() {
		if !bytes.Contains(scan.Bytes(), []byte(`"task_`)) {
			continue
		}
		var r record
		if json.Unmarshal(scan.Bytes(), &r) != nil {
			continue
		}
		if found && r.Payload.Type == "task_started" {
			return true
		}
		if r.Payload.Type == "task_complete" && r.Payload.turn() == p.Boundary {
			found = true
		}
	}
	return false
}
