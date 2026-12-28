// Package pi translates pi's session trees and RPC protocol.
package pi

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"moengine/core/internal/lite/agent"
)

type entry struct {
	Type, ID, Timestamp string
	ParentID            *string
	Cwd, Name           string
	Provider, ModelID   string
	Message             message
	start, end          int64
}

type message struct {
	Role, Provider, Model string
	Content               json.RawMessage
	StopReason            string
	ErrorMessage          string
	ToolCallID            string
	IsError               bool
	Usage                 struct{ TotalTokens, Output int }
}

func (m message) model() string {
	if m.Model == "" {
		return ""
	}
	return m.Provider + "/" + m.Model
}

type content struct {
	Type, Text, ID, Name string
	Data, MimeType       string
	Arguments            json.RawMessage
}

func (m message) parts() []content {
	var s string
	if json.Unmarshal(m.Content, &s) == nil {
		return []content{{Type: "text", Text: s}}
	}
	var parts []content
	_ = json.Unmarshal(m.Content, &parts)
	return parts
}

func (m message) text() string {
	var out []string
	for _, c := range m.parts() {
		if c.Type == "text" && strings.TrimSpace(c.Text) != "" {
			out = append(out, c.Text)
		}
	}
	return strings.Join(out, "\n")
}

type arguments struct {
	Command, Path, Pattern, Query, URL, Description string
	Content, OldText, NewText                       string
	Offset, Limit                                   int
	Edits                                           []struct{ OldText, NewText string }
}

var names = map[string][2]string{
	"bash": {"Bash", "执行"}, "powershell": {"PowerShell", "执行"}, "read": {"Read", "读取"}, "write": {"Write", "写入"}, "edit": {"Edit", "编辑"},
	"grep": {"Grep", "搜索"}, "find": {"Glob", "查找"}, "ls": {"LS", "列目录"},
}

func toolStatus(name string, raw json.RawMessage) string {
	var in arguments
	_ = json.Unmarshal(raw, &in)
	value := cmp.Or(in.Command, in.Pattern, in.Query, in.URL, in.Description)
	if value == "" && in.Path != "" {
		value = filepath.Base(in.Path)
	}
	return agent.ToolStatus(cmp.Or(names[name][1], name), value)
}

func toolDetail(name string, raw json.RawMessage) agent.ToolDetail {
	var in arguments
	_ = json.Unmarshal(raw, &in)
	d := agent.ToolDetail{Name: cmp.Or(names[name][0], name), Path: in.Path}
	switch name {
	case "bash", "powershell":
		d.Input = in.Command
	case "write":
		d.Input = in.Content
	case "edit":
		d.Old, d.Input = in.OldText, in.NewText
		for i, e := range in.Edits {
			if i > 0 {
				d.Old += "\n…\n"
				d.Input += "\n…\n"
			}
			d.Old += e.OldText
			d.Input += e.NewText
		}
	case "read":
	default:
		d.Input = string(raw)
	}
	return d
}

// branch returns the entries that lead to the last one before end. A session is
// a tree: entries of abandoned branches stay in the file between them.
func branch(path string, end int64) ([]entry, int64, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, err
	}
	if end < 0 {
		end = int64(len(data))
	}
	if end > int64(len(data)) {
		return nil, 0, errors.New("历史文件已变化，请刷新")
	}
	data = data[:end]
	type line struct {
		parent     string
		start, end int
	}
	lines := map[string]line{}
	leaf := ""
	for pos := 0; pos < len(data); {
		n := bytes.IndexByte(data[pos:], '\n') + 1
		if n == 0 {
			n = len(data) - pos
		}
		var head struct {
			Type, ID string
			ParentID *string
		}
		if json.Unmarshal(data[pos:pos+n], &head) == nil && head.ID != "" && head.Type != "session" {
			l := line{start: pos, end: pos + n}
			if head.ParentID != nil {
				l.parent = *head.ParentID
			}
			lines[head.ID] = l
			leaf = head.ID
		}
		pos += n
	}
	var out []entry
	for leaf != "" {
		l, ok := lines[leaf]
		if !ok {
			break
		}
		delete(lines, leaf) // A damaged file must not loop.
		var e entry
		if json.Unmarshal(data[l.start:l.end], &e) == nil {
			e.start, e.end = int64(l.start), int64(l.end)
			out = append(out, e)
		}
		leaf = l.parent
	}
	slices.Reverse(out)
	return out, end, nil
}

func (e entry) blocks(failed map[string]bool) []agent.Block {
	switch {
	case e.Type == "compaction":
		return []agent.Block{{Kind: "compact", Text: "已压缩上下文"}}
	case e.Type != "message":
		return nil
	case e.Message.Role == "user":
		b := agent.Block{Kind: "user", Text: strings.TrimSpace(e.Message.text())}
		for _, c := range e.Message.parts() {
			if c.Type == "image" && agent.ImageType(c.MimeType) && c.Data != "" {
				b.Images = append(b.Images, "data:"+c.MimeType+";base64,"+c.Data)
			}
		}
		if b.Text == "" && len(b.Images) == 0 {
			return nil
		}
		return []agent.Block{b}
	case e.Message.Role == "assistant":
		var out []agent.Block
		for _, c := range e.Message.parts() {
			switch {
			case c.Type == "text" && strings.TrimSpace(c.Text) != "":
				out = append(out, agent.Block{Kind: "assistant", Text: c.Text})
			case c.Type == "toolCall":
				out = append(out, agent.Block{Kind: "tool", ToolID: c.ID, Text: toolStatus(c.Name, c.Arguments), Failed: failed[c.ID]})
			}
		}
		return out
	}
	return nil
}

func (b *Backend) Read(s agent.Session, end int64) (agent.Page, error) {
	page := agent.Page{Items: []agent.Block{}}
	rows, end, err := branch(s.Path, end)
	if err != nil {
		return page, err
	}
	page.End = end
	failed := map[string]bool{}
	for _, e := range rows {
		if e.Message.Role == "toolResult" && e.Message.IsError {
			failed[e.Message.ToolCallID] = true
		}
	}
	var items []agent.Block
	var before []int64 // Where the branch ended just before each block's entry.
	previous := int64(0)
	var problem *agent.Block
	running := false // Between a message and the reply that ends its turn.
	for _, e := range rows {
		if e.Message.Role == "assistant" {
			// A failed attempt that was retried is not worth showing.
			problem = nil
			running = e.Message.StopReason == "toolUse"
			if e.Message.StopReason == "error" {
				problem = &agent.Block{Kind: "error", Text: agent.Short(e.Message.ErrorMessage, 1200), Offset: e.start, At: e.Timestamp}
			}
		}
		if e.Message.Role == "user" && problem != nil {
			items, before, problem = append(items, *problem), append(before, previous), nil
		}
		for _, block := range e.blocks(failed) {
			block.Offset, block.At = e.start, e.Timestamp
			if block.Kind == "user" {
				block.Joined = running
				running = true
			}
			items, before = append(items, block), append(before, previous)
		}
		if m := e.Message; m.Role == "assistant" && m.Usage.TotalTokens > 0 {
			page.Used, page.Model = m.Usage.TotalTokens, m.model()
		} else if e.Type == "compaction" {
			page.Used = 0
		}
		previous = e.end
	}
	if problem != nil {
		items, before = append(items, *problem), append(before, previous)
	}
	if i := len(items) - 150; i > 0 {
		for i > 0 && (items[i].Kind != "user" || items[i].Joined) {
			i--
		}
		if i > 0 {
			page.Before = before[i]
			items = items[i:]
		}
	}
	page.Items = append(page.Items, items...)
	return page, nil
}

func (b *Backend) Tool(_ context.Context, s agent.Session, id string, full bool, end int64) (*agent.ToolDetail, error) {
	rows, _, err := branch(s.Path, end)
	if err != nil {
		return nil, err
	}
	var d agent.ToolDetail
	for _, e := range rows {
		for _, c := range e.Message.parts() {
			if e.Message.Role == "assistant" && c.Type == "toolCall" && c.ID == id {
				d = toolDetail(c.Name, c.Arguments)
			}
			if e.Message.Role == "toolResult" && e.Message.ToolCallID == id && c.Type == "image" && d.Name == "Read" {
				d.Image = !e.Message.IsError
			}
		}
		if e.Message.Role == "toolResult" && e.Message.ToolCallID == id && d.Name != "" {
			d.Output, d.Done, d.Failed = e.Message.text(), true, e.Message.IsError
			break
		}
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
	rows, _, err := branch(s.Path, end)
	if err != nil {
		return agent.ForkPoint{}, err
	}
	for _, e := range slices.Backward(rows) {
		if e.Message.Role == "assistant" && e.Message.StopReason == "stop" {
			return agent.ForkPoint{Parent: s.ID, Boundary: e.ID, End: e.end}, nil
		}
	}
	return agent.ForkPoint{}, errors.New("还没有已完成的对话轮次，暂时不能分叉")
}

// pi keeps entry IDs when it copies a branch.
func (b *Backend) Materialized(s agent.Session, p agent.ForkPoint) bool {
	if s.Path == "" {
		return false
	}
	rows, _, err := branch(s.Path, -1)
	if err != nil {
		return false
	}
	i := slices.IndexFunc(rows, func(e entry) bool { return e.ID == p.Boundary })
	return i >= 0 && slices.ContainsFunc(rows[i:], func(e entry) bool { return e.Message.Role == "user" })
}

func (b *Backend) Size(s agent.Session) int64 {
	st, err := os.Stat(s.Path)
	if err != nil {
		return 0
	}
	return st.Size()
}
