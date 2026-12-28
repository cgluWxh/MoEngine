package pi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"moengine/core/internal/lite/agent"
)

type cached struct {
	session     agent.Session
	size, mtime int64
}

// Backend is the pi coding agent. It accepts conversation IDs chosen here.
type Backend struct {
	root  string
	mu    sync.Mutex
	cache map[string]cached
	warm  agent.Warm[resident]
}

func New(home string) *Backend {
	root := os.Getenv("PI_CODING_AGENT_SESSION_DIR")
	if root == "" {
		dir := os.Getenv("PI_CODING_AGENT_DIR")
		if dir == "" {
			dir = filepath.Join(home, ".pi", "agent")
		}
		root = filepath.Join(dir, "sessions")
	}
	return &Backend{root: root, cache: map[string]cached{}}
}

// Close ends the processes kept for a next message.
func (b *Backend) Close() error { return b.warm.Close() }

func (*Backend) ID() string   { return "pi" }
func (*Backend) Name() string { return "pi" }
func (*Backend) Installed() bool {
	_, err := agent.Locate("pi", pkg)
	return err == nil
}

func (b *Backend) Find(id string) agent.Session {
	paths, _ := filepath.Glob(filepath.Join(b.root, "*", "*_"+id+".jsonl"))
	if len(paths) == 0 {
		return agent.Session{ID: id}
	}
	return b.describe(paths[len(paths)-1])
}

func (b *Backend) List() []agent.Session {
	paths, _ := filepath.Glob(filepath.Join(b.root, "*", "*_*.jsonl"))
	var out []agent.Session
	for _, p := range paths {
		if s := b.describe(p); s.Title != "" && s.Cwd != "" {
			out = append(out, s)
		}
	}
	return out
}

func (b *Backend) describe(path string) agent.Session {
	st, err := os.Stat(path)
	if err != nil {
		return agent.Session{}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if c, ok := b.cache[path]; ok && c.size == st.Size() && c.mtime == st.ModTime().UnixNano() {
		return c.session
	}
	_, id, _ := strings.Cut(strings.TrimSuffix(filepath.Base(path), ".jsonl"), "_")
	s := agent.Session{ID: id, Path: path}
	f, err := os.Open(path)
	if err != nil {
		return s
	}
	defer f.Close()
	apply := func(line []byte) {
		var e entry
		if json.Unmarshal(line, &e) != nil {
			return
		}
		switch e.Type {
		case "session":
			s.Cwd = e.Cwd
		case "session_info":
			s.CustomTitle, s.NamedTitle = e.Name, e.Name
		case "model_change":
			s.Model = e.Provider + "/" + e.ModelID
		case "message":
			if m := e.Message.model(); e.Message.Role == "assistant" && m != "" {
				s.Model = m
			}
			if e.Message.Role != "user" {
				break
			}
			if t, err := time.Parse(time.RFC3339Nano, e.Timestamp); err == nil {
				s.At = t.UnixMilli()
			}
			s.HasHistory = true
			if s.FirstPrompt == "" {
				if s.FirstPrompt = agent.Title(e.Message.text()); s.FirstPrompt == "" {
					s.FirstPrompt = "图片"
				}
			}
		}
	}
	lines := bufio.NewReaderSize(io.LimitReader(f, 32<<20), 256<<10)
	for s.FirstPrompt == "" {
		line, err := lines.ReadBytes('\n')
		apply(line)
		if err != nil {
			break
		}
	}
	if data, _, err := agent.ReadWindow(f, st.Size(), 256<<10); err == nil {
		for line := range strings.Lines(string(data)) {
			apply([]byte(line))
		}
	}
	s.Title = s.CustomTitle
	if s.Title == "" {
		s.Title = s.FirstPrompt
	}
	s.At = max(s.At, st.ModTime().UnixMilli())
	b.cache[path] = cached{s, st.Size(), st.ModTime().UnixNano()}
	return s
}

// request runs commands on a pi of its own and returns their data in order.
func request(ctx context.Context, args []string, dir string, commands ...object) ([]json.RawMessage, error) {
	p, err := start(args, dir, os.Environ())
	if err != nil {
		return nil, err
	}
	defer p.Close()
	for _, c := range commands {
		p.Send(c)
	}
	var out []json.RawMessage
	for len(out) < len(commands) {
		select {
		case line, ok := <-p.Lines:
			if !ok {
				return nil, p.Exit("pi")
			}
			var ev event
			if json.Unmarshal(line, &ev) != nil || ev.Type != "response" {
				continue
			}
			if !ev.Success {
				return nil, errors.New(ev.Error)
			}
			out = append(out, ev.Data)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return out, nil
}

func (b *Backend) Rename(ctx context.Context, s agent.Session, title string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	_, err := request(ctx, []string{"--session", s.Path}, s.Cwd, object{"type": "set_session_name", "name": title})
	return err
}

func (b *Backend) Catalog(ctx context.Context) (agent.Catalog, error) {
	var c agent.Catalog
	data, err := request(ctx, []string{"--no-session"}, "", object{"type": "get_state"}, object{"type": "get_available_models"})
	if err != nil {
		return c, err
	}
	type model struct {
		ID, Name, Provider string
		Reasoning          bool
		Levels             map[string]*string `json:"thinkingLevelMap"`
	}
	var state struct {
		Model *model
		Level string `json:"thinkingLevel"`
	}
	var list struct{ Models []model }
	// Responses are matched by content because pi may answer out of order.
	for _, raw := range data {
		_ = json.Unmarshal(raw, &state)
		_ = json.Unmarshal(raw, &list)
	}
	if state.Model != nil {
		c.Model = state.Model.Provider + "/" + state.Model.ID
	}
	for _, m := range list.Models {
		item := agent.Model{ID: m.Provider + "/" + m.ID, Label: m.Name + " · " + m.Provider, Efforts: []string{"off"}, Effort: "off"}
		if m.Reasoning {
			item.Efforts, item.Effort = nil, "medium"
			for _, level := range []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"} {
				mapped, listed := m.Levels[level]
				optional := level == "xhigh" || level == "max"
				if listed && mapped != nil || !listed && !optional {
					item.Efforts = append(item.Efforts, level)
				}
				if level == state.Level && len(item.Efforts) > 0 && item.Efforts[len(item.Efforts)-1] == level {
					item.Effort = level
				}
			}
		}
		c.Models = append(c.Models, item)
	}
	if c.Model == "" && len(c.Models) > 0 {
		c.Model = c.Models[0].ID
	}
	return c, nil
}
