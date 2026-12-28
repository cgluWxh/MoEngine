// Package codex translates Codex CLI's rollouts and app-server protocol.
package codex

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"moengine/core/internal/lite/agent"
)

type cached struct {
	session     agent.Session
	size, mtime int64
	hidden      bool
}
type prefixKey struct {
	path    string
	ordinal int64
}

// Backend is Codex CLI. It assigns its own conversation IDs.
type Backend struct {
	root     string
	mu       sync.Mutex
	cache    map[string]cached
	prefixes map[prefixKey]int64
	names    map[string]string
	namesAt  int64
}

func New(home string) *Backend {
	root := os.Getenv("CODEX_HOME")
	if root == "" {
		root = filepath.Join(home, ".codex")
	}
	return &Backend{root: root, cache: map[string]cached{}, prefixes: map[prefixKey]int64{}}
}

func (*Backend) ID() string   { return "codex" }
func (*Backend) Name() string { return "Codex" }
func (*Backend) Installed() bool {
	_, err := agent.Locate("codex", "@openai/codex")
	return err == nil
}

func (b *Backend) path(id string) string {
	paths, _ := filepath.Glob(filepath.Join(b.root, "sessions", "*", "*", "*", "rollout-*-"+id+".jsonl"))
	if len(paths) == 0 {
		return ""
	}
	return paths[len(paths)-1]
}

func (b *Backend) Find(id string) agent.Session {
	if path := b.path(id); path != "" {
		s, _ := b.describe(path)
		return s
	}
	return agent.Session{ID: id}
}

func (b *Backend) List() []agent.Session {
	paths, _ := filepath.Glob(filepath.Join(b.root, "sessions", "*", "*", "*", "rollout-*.jsonl"))
	var out []agent.Session
	for _, p := range paths {
		if s, hidden := b.describe(p); !hidden && s.Title != "" && s.Cwd != "" {
			out = append(out, s)
		}
	}
	return out
}

// Names are appended to one index for all threads. The last one counts.
func (b *Backend) name(id string) string {
	path := filepath.Join(b.root, "session_index.jsonl")
	st, err := os.Stat(path)
	if err != nil {
		return ""
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if at := st.ModTime().UnixNano() + st.Size(); b.names == nil || b.namesAt != at {
		b.names, b.namesAt = map[string]string{}, at
		data, _ := os.ReadFile(path)
		for line := range bytes.SplitSeq(data, []byte{'\n'}) {
			var r struct {
				ID   string
				Name string `json:"thread_name"`
			}
			if json.Unmarshal(line, &r) == nil && r.ID != "" {
				b.names[r.ID] = r.Name
			}
		}
	}
	return b.names[id]
}

func (b *Backend) describe(path string) (agent.Session, bool) {
	st, err := os.Stat(path)
	if err != nil {
		return agent.Session{}, true
	}
	b.mu.Lock()
	c, ok := b.cache[path]
	b.mu.Unlock()
	if !ok || c.size != st.Size() || c.mtime != st.ModTime().UnixNano() {
		c = read(path, st)
		b.mu.Lock()
		b.cache[path] = c
		b.mu.Unlock()
	}
	s := c.session
	if name := b.name(s.ID); name != "" {
		s.Title, s.NamedTitle, s.CustomTitle = name, name, name
	}
	return s, c.hidden
}

func read(path string, st os.FileInfo) cached {
	base := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	c := cached{size: st.Size(), mtime: st.ModTime().UnixNano()}
	s := agent.Session{ID: base[max(0, len(base)-36):], Path: path}
	f, err := os.Open(path)
	if err != nil {
		return c
	}
	defer f.Close()
	apply := func(r record) {
		p := r.Payload
		switch r.Type {
		case "session_meta":
			// Reviews and subagents are part of another conversation.
			if len(p.Source) > 0 && p.Source[0] == '{' || strings.Contains(p.Thread, "agent") || strings.Contains(p.Thread, "review") {
				c.hidden = true
			}
			s.Cwd = p.Cwd
		case "turn_context":
			s.Model = p.Model
		}
		if s.Title == "" {
			if rows := blocks([]record{r}); len(rows) > 0 && rows[0].Kind == "user" {
				s.HasHistory = true
				if s.Title = agent.Title(rows[0].Text); s.Title == "" {
					s.Title = "图片"
				}
				s.FirstPrompt = s.Title
			}
		}
		if t, err := time.Parse(time.RFC3339Nano, r.Timestamp); err == nil {
			s.At = t.UnixMilli()
		}
	}
	lines := bufio.NewReaderSize(io.LimitReader(f, 32<<20), 256<<10)
	for s.Title == "" || s.Model == "" {
		line, err := lines.ReadBytes('\n')
		var r record
		if json.Unmarshal(line, &r) == nil {
			apply(r)
		}
		if err != nil {
			break
		}
	}
	if data, start, err := agent.ReadWindow(f, st.Size(), 256<<10); err == nil {
		for _, r := range records(data, start) {
			if r.Type != "session_meta" {
				apply(r)
			}
		}
	}
	if s.At == 0 {
		s.At = st.ModTime().UnixMilli()
	}
	c.session = s
	return c
}

func (b *Backend) Rename(ctx context.Context, s agent.Session, title string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return request(ctx, "thread/name/set", object{"threadId": s.Native, "name": title}, nil)
}

// For a configured model that Codex does not list.
var efforts = []string{"low", "medium", "high", "xhigh", "max"}

func (b *Backend) Catalog(ctx context.Context) (agent.Catalog, error) {
	var out struct {
		Data []struct {
			Model, DisplayName string
			Hidden, IsDefault  bool
			Default            string `json:"defaultReasoningEffort"`
			Supported          []struct {
				Effort string `json:"reasoningEffort"`
			} `json:"supportedReasoningEfforts"`
		}
	}
	if err := request(ctx, "model/list", object{}, &out); err != nil {
		return agent.Catalog{}, err
	}
	var c catalog
	for _, m := range out.Data {
		if m.Hidden {
			continue
		}
		model := agent.Model{ID: m.Model, Label: m.DisplayName, Effort: m.Default}
		if model.Label == "" {
			model.Label = m.Model
		}
		for _, e := range m.Supported {
			model.Efforts = append(model.Efforts, e.Effort)
		}
		c.Models = append(c.Models, model)
		if m.IsDefault || c.Model == "" {
			c.Model = m.Model
		}
	}
	// The person's own configuration decides, also when its model is not listed.
	var own struct {
		Config struct {
			Model  string
			Effort string `json:"model_reasoning_effort"`
		}
	}
	if request(ctx, "config/read", object{"includeLayers": false}, &own) == nil {
		c.prefer(own.Config.Model, own.Config.Effort)
	}
	return c.Catalog, nil
}

type catalog struct{ agent.Catalog }

func (c *catalog) prefer(model, effort string) {
	if model == "" {
		model = c.Model
	}
	c.Model = model
	i := slices.IndexFunc(c.Models, func(m agent.Model) bool { return m.ID == model })
	if i < 0 {
		i = 0
		own := agent.Model{ID: model, Label: model, Efforts: slices.Clone(efforts), Effort: "medium"}
		if effort != "" && !slices.Contains(efforts, effort) {
			own.Efforts = append(own.Efforts, effort)
		}
		c.Models = append([]agent.Model{own}, c.Models...)
	}
	if slices.Contains(c.Models[i].Efforts, effort) {
		c.Models[i].Effort = effort
	}
}

type rateLimits struct {
	ID                 string `json:"limitId"`
	Primary, Secondary *struct {
		Used    float64  `json:"usedPercent"`
		Minutes int      `json:"windowDurationMins"`
		Resets  *float64 `json:"resetsAt"`
	}
}

// Updates are sparse: a missing window says nothing about the last one seen.
func (l rateLimits) merge(q agent.Windows) (agent.Windows, bool) {
	if l.ID != "" && l.ID != "codex" {
		return q, false
	}
	changed := false
	for i, w := range []*struct {
		Used    float64  `json:"usedPercent"`
		Minutes int      `json:"windowDurationMins"`
		Resets  *float64 `json:"resetsAt"`
	}{l.Primary, l.Secondary} {
		if w == nil {
			continue
		}
		used := w.Used / 100
		value := &agent.Window{Utilization: &used, ResetsAt: w.Resets}
		if w.Minutes == 7*24*60 || w.Minutes == 0 && i == 1 {
			q.Seven = value
		} else if w.Minutes == 5*60 || w.Minutes == 0 {
			q.Five = value
		} else {
			continue
		}
		changed = true
	}
	q.At = time.Now().UnixMilli()
	return q, changed
}
