// Package claude translates Claude Code's local transcript and print protocol.
package claude

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

type Block struct {
	Offset int64    `json:"offset"`
	ToolID string   `json:"toolId,omitempty"`
	Failed bool     `json:"failed,omitempty"`
	Kind   string   `json:"kind"`
	Text   string   `json:"text"`
	At     string   `json:"at,omitempty"`
	Since  string   `json:"since,omitempty"`  // Starts a turn nobody typed, at this time.
	Joined bool     `json:"joined,omitempty"` // Sent into the turn already running.
	CID    string   `json:"cid,omitempty"`
	Images []string `json:"images,omitempty"`
}
type Session struct {
	ID          string `json:"id"`
	Path        string `json:"-"`
	Title       string `json:"title"`
	NamedTitle  string `json:"-"` // Explicit or AI-generated title, distinct from the prompt preview.
	FirstPrompt string `json:"-"`
	CustomTitle string `json:"-"`
	HasHistory  bool   `json:"-"`
	Forked      bool   `json:"-"`
	Cwd         string `json:"cwd"`
	Model       string `json:"model"`
	At          int64  `json:"at"`
}
type Page struct {
	Items  []Block `json:"items"`
	Before int64   `json:"before"`
	End    int64   `json:"end"`
	Used   int     `json:"used"`
	Model  string  `json:"model"`
}
type usage struct {
	Input   int `json:"input_tokens"`
	Read    int `json:"cache_read_input_tokens"`
	Created int `json:"cache_creation_input_tokens"`
	Output  int `json:"output_tokens"`
}

func (u usage) tokens() int { return u.Input + u.Read + u.Created + u.Output }

type part struct {
	Type, Text, Name, ID string
	ToolID               string `json:"tool_use_id"`
	Failed               bool   `json:"is_error"`
	Input                toolInput
	Source               struct {
		Media string `json:"media_type"`
		Data  string
	}
}

func Short(s string, n int) string {
	s = strings.TrimSpace(s)
	for i := range s {
		if s[i] == '\n' || i >= n {
			return s[:i] + "…"
		}
	}
	return s
}

const titleRunes = 48

// Title previews a conversation by what the person wrote. Cards precede the
// message body. If nothing follows them, the first card's own name is used.
func Title(text string) string {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if cards, body, ok := strings.Cut(text+"\n", "\n\n---\n"); ok && onlyCards(cards) {
		text = body
		if strings.TrimSpace(body) == "" {
			text, _, _ = strings.Cut(cards, "\n")
			text = strings.TrimPrefix(text, "> ")
			if strings.HasPrefix(text, "[") {
				text = strings.TrimSuffix(text[1:], "]")
				text, _, _ = strings.Cut(text, " | ")
			}
		}
	}
	title := []rune(strings.Join(strings.Fields(text), " "))
	if len(title) > titleRunes {
		return strings.TrimSpace(string(title[:titleRunes])) + "…"
	}
	return string(title)
}

// A separator the person typed in ordinary prose does not end a card group.
func onlyCards(text string) bool {
	for block := range strings.SplitSeq(text, "\n\n") {
		first, _, _ := strings.Cut(block, "\n")
		if !strings.HasPrefix(first, "> ") && !(strings.HasPrefix(first, "[") && strings.HasSuffix(first, "]")) {
			return false
		}
	}
	return true
}

type record struct {
	Type, Subtype, Cwd, Timestamp, CustomTitle, AiTitle, Entrypoint string
	IsMeta, IsSidechain, IsCompactSummary                           bool
	Origin                                                          *struct{ Kind string }
	Message                                                         struct {
		Content json.RawMessage
		Model   string
		Usage   usage
	}
	Content    string
	Attachment struct {
		Type, CommandMode string
		Prompt            json.RawMessage
		Origin            *struct{ Kind string }
	}
}

var command = regexp.MustCompile(`<command-name>([^<]*)</command-name>`)

func (r record) blocks(images bool) []Block {
	if r.IsMeta || r.IsSidechain || r.IsCompactSummary {
		return nil
	}
	if r.Type == "system" {
		if r.Subtype == "compact_boundary" {
			return []Block{{Kind: "compact", Text: "已压缩上下文", At: r.Timestamp}}
		}
		if r.Subtype == "local_command" && strings.Contains(r.Content, "local-command-stderr") {
			return []Block{{Kind: "error", Text: r.Content, At: r.Timestamp}}
		}
		return nil
	}
	// Claude records a message it read during a turn as an attachment.
	joined := r.Type == "attachment" && r.Attachment.Type == "queued_command" && r.Attachment.CommandMode == "prompt"
	if joined {
		r.Message.Content, r.Origin = r.Attachment.Prompt, r.Attachment.Origin
	} else if r.Type != "assistant" && r.Type != "user" {
		return nil
	}
	var parts []part
	if len(r.Message.Content) > 0 && r.Message.Content[0] == '"' {
		var s string
		_ = json.Unmarshal(r.Message.Content, &s)
		parts = []part{{Type: "text", Text: s}}
	} else if json.Unmarshal(r.Message.Content, &parts) != nil {
		return nil
	}
	if r.Type == "assistant" {
		var out []Block
		for _, p := range parts {
			switch p.Type {
			case "text":
				if p.Text != "" {
					out = append(out, Block{Kind: "assistant", Text: p.Text, At: r.Timestamp})
				}
			case "tool_use", "server_tool_use":
				out = append(out, Block{Kind: "tool", ToolID: p.ID, Text: p.tool(), At: r.Timestamp})
			}
		}
		return out
	}
	if r.Origin != nil && r.Origin.Kind != "human" {
		return nil
	}
	b := Block{Kind: "user", At: r.Timestamp, Joined: joined}
	var text []string
	for _, p := range parts {
		switch p.Type {
		case "tool_result":
			return nil
		case "image":
			if images && ImageType(p.Source.Media) && p.Source.Data != "" {
				b.Images = append(b.Images, "data:"+p.Source.Media+";base64,"+p.Source.Data)
			} else {
				text = append(text, "[图片]")
			}
		case "text":
			s := strings.TrimSpace(p.Text)
			if match := command.FindStringSubmatch(s); match != nil {
				s = match[1]
			}
			hidden := false
			for _, prefix := range []string{"<system-reminder>", "<local-command", "<bash-", "<task-notification>", "<side-sessions", "[Request interrupted", "Caveat: ", "Base directory for this skill:"} {
				if strings.HasPrefix(s, prefix) {
					hidden = true
					break
				}
			}
			if !hidden && s != "" {
				text = append(text, s)
			}
		}
	}
	b.Text = strings.Join(text, "\n")
	if b.Text == "" && len(b.Images) == 0 {
		return nil
	}
	return []Block{b}
}

// A finished background task wakes an idle terminal session for a turn of its
// own. In print mode the same notice belongs to the turn that is still running.
func (r record) wakes() bool {
	return r.Type == "user" && r.Entrypoint == "cli" && !r.IsSidechain && r.Origin != nil && r.Origin.Kind != "human"
}
func ImageType(s string) bool {
	return s == "image/png" || s == "image/jpeg" || s == "image/gif" || s == "image/webp"
}

// Read a bounded window ending at a complete line boundary. An oversized line
// gets its own page; for tool dumps larger than the cap skip to the prior line.
func window(f *os.File, end, size int64) ([]byte, int64, error) {
	const capBytes = 32 << 20
	for {
		start := max(0, end-size)
		b := make([]byte, end-start)
		if _, err := f.ReadAt(b, start); err != nil {
			return nil, 0, err
		}
		if start == 0 {
			return b, 0, nil
		}
		if i := bytes.IndexByte(b, '\n'); i >= 0 && i < len(b)-1 {
			return b[i+1:], start + int64(i+1), nil
		}
		if size < capBytes {
			size = min(size*2, capBytes)
			continue
		}
		return nil, start, nil
	}
}
func Read(path string, end int64) (Page, error) {
	page := Page{Items: []Block{}}
	f, err := os.Open(path)
	if err != nil {
		return page, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return page, err
	}
	if end < 0 {
		end = st.Size()
	}
	if end > st.Size() {
		return page, errors.New("历史文件已变化，请刷新")
	}
	data, start, err := window(f, end, 6<<20)
	if err != nil {
		return page, err
	}
	page.Before = start
	page.End = end
	failed := map[string]bool{}
	haveUsage := false
	for len(data) > 0 {
		chunk := bytes.TrimSuffix(data, []byte{'\n'})
		pos := bytes.LastIndexByte(chunk, '\n') + 1
		line := chunk[pos:]
		data = data[:pos]
		var r record
		if json.Unmarshal(line, &r) != nil {
			continue
		}
		if !haveUsage && r.Type == "assistant" && !r.IsSidechain && r.Message.Model != "<synthetic>" {
			if page.Model == "" {
				page.Model = r.Message.Model
			}
			if n := r.Message.Usage.tokens(); n > 0 && r.Message.Model == page.Model {
				page.Used = n
				haveUsage = true
			}
		}
		if r.Subtype == "compact_boundary" {
			haveUsage = true
		}
		if r.Type == "user" && bytes.Contains(r.Message.Content, []byte(`"is_error"`)) {
			var results []part
			_ = json.Unmarshal(r.Message.Content, &results)
			for _, p := range results {
				if p.ToolID != "" && p.Failed {
					failed[p.ToolID] = true
				}
			}
		}
		if n := len(page.Items); n > 0 && r.wakes() && page.Items[n-1].Kind != "user" {
			page.Items[n-1].Since = r.Timestamp
		}
		blocks := r.blocks(true)
		for i := range blocks {
			blocks[i].Offset = start + int64(pos)
			blocks[i].Failed = failed[blocks[i].ToolID]
		}
		slices.Reverse(blocks)
		page.Items = append(page.Items, blocks...)
		if len(page.Items) >= 150 {
			page.Before = start + int64(len(data))
			break
		}
	}
	slices.Reverse(page.Items)
	return page, nil
}

type cached struct {
	session     Session
	size, mtime int64
}
type Index struct {
	Root  string
	mu    sync.Mutex
	cache map[string]cached
}

func NewIndex(home string) *Index {
	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	if dir == "" {
		dir = filepath.Join(home, ".claude")
	}
	return &Index{Root: filepath.Join(dir, "projects"), cache: make(map[string]cached)}
}
func (i *Index) Find(id string) Session {
	paths, _ := filepath.Glob(filepath.Join(i.Root, "*", id+".jsonl"))
	if len(paths) == 0 {
		return Session{ID: id}
	}
	return i.describe(paths[0])
}
func (i *Index) List() []Session {
	paths, _ := filepath.Glob(filepath.Join(i.Root, "*", "*.jsonl"))
	out := []Session{}
	for _, p := range paths {
		s := i.describe(p)
		if s.Title != "" && s.Cwd != "" {
			out = append(out, s)
		}
	}
	slices.SortFunc(out, func(a, b Session) int { return int(b.At - a.At) })
	return out
}
func (i *Index) describe(path string) Session {
	st, err := os.Stat(path)
	if err != nil {
		return Session{}
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	if old, ok := i.cache[path]; ok && old.size == st.Size() && old.mtime == st.ModTime().UnixNano() {
		return old.session
	}
	s := Session{ID: strings.TrimSuffix(filepath.Base(path), ".jsonl"), Path: path}
	f, err := os.Open(path)
	if err != nil {
		return s
	}
	defer f.Close()
	scan := func(data []byte) {
		for line := range bytes.SplitSeq(data, []byte{'\n'}) {
			var r record
			if json.Unmarshal(line, &r) != nil || r.IsSidechain {
				continue
			}
			if s.Cwd == "" {
				s.Cwd = r.Cwd
			}
			if r.Message.Model != "" && r.Message.Model != "<synthetic>" {
				s.Model = r.Message.Model
			}
			if r.Type == "derived-from" {
				s.Forked = true
			}
			if r.Type == "user" || r.Type == "assistant" {
				s.HasHistory = true
				if t, e := time.Parse(time.RFC3339Nano, r.Timestamp); e == nil {
					s.At = t.UnixMilli()
				}
			}
			if s.Title == "" && r.Type == "user" {
				if b := r.blocks(false); len(b) > 0 {
					s.Title = Title(b[0].Text)
					s.FirstPrompt = s.Title
				}
			}
			if r.CustomTitle != "" {
				s.CustomTitle = r.CustomTitle
			} else if r.AiTitle != "" {
				s.Title, s.NamedTitle = r.AiTitle, r.AiTitle
			}
		}
	}
	const chunk = 256 << 10
	head, _ := io.ReadAll(io.LimitReader(f, chunk))
	scan(head)
	if st.Size() > chunk {
		if s.Title == "" || s.Cwd == "" {
			_, _ = f.Seek(0, 0)
			deep, _ := io.ReadAll(io.LimitReader(f, 32<<20))
			scan(deep)
		}
		tail := make([]byte, chunk)
		_, _ = f.ReadAt(tail, st.Size()-chunk)
		scan(tail)
	}
	if s.CustomTitle == "" {
		s.CustomTitle = sideTitle(path, s.ID)
	}
	if s.CustomTitle != "" {
		s.Title, s.NamedTitle = s.CustomTitle, s.CustomTitle
	}
	if s.At == 0 {
		s.At = st.ModTime().UnixMilli()
	}
	i.cache[path] = cached{s, st.Size(), st.ModTime().UnixNano()}
	return s
}
