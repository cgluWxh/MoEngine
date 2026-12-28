package lite

import (
	"context"
	"encoding/json"
	"io"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"moengine/core/internal/lite/agent"
	"moengine/core/internal/lite/claude"
	"moengine/core/internal/lite/codex"
	"moengine/core/internal/lite/pi"
)

const defaultAgent = "claude"

// agents finds a conversation wherever its history lives. The workbench names
// conversations itself; link records the backend and the ID it assigned, for
// conversations started here with anything but Claude Code.
type agents struct {
	store    metadata
	backends []agent.Backend
	mu       sync.Mutex
	links    map[string]link
	catalogs map[string]*catalogState
}

type link struct {
	Agent  string `json:"agent"`
	Native string `json:"native,omitempty"`
}

type catalogState struct {
	catalog agent.Catalog
	next    time.Time
	loading bool
}

const linkPrefix = "agent:"

func newAgents(m metadata) *agents {
	a := &agents{store: m, backends: []agent.Backend{claude.New(m.home), codex.New(m.home), pi.New(m.home)}, links: map[string]link{}, catalogs: map[string]*catalogState{}}
	rows, err := m.db.Query(`SELECT key,value FROM metadata WHERE owner=1 AND key GLOB 'agent:*'`)
	if err != nil {
		return a
	}
	defer rows.Close()
	for rows.Next() {
		var key, raw string
		var l link
		if rows.Scan(&key, &raw) == nil && json.Unmarshal([]byte(raw), &l) == nil {
			a.links[strings.TrimPrefix(key, linkPrefix)] = l
		}
	}
	return a
}

// close ends whatever the backends keep between runs.
func (a *agents) close() {
	for _, b := range a.backends {
		if b, ok := b.(io.Closer); ok {
			_ = b.Close()
		}
	}
}

func (a *agents) backend(id string) agent.Backend {
	for _, b := range a.backends {
		if b.ID() == id {
			return b
		}
	}
	return a.backends[0]
}

func (a *agents) known(id string) bool {
	return slices.ContainsFunc(a.backends, func(b agent.Backend) bool { return b.ID() == id })
}

func (a *agents) of(s agent.Session) agent.Backend { return a.backend(s.Agent) }

// bind may run while another goroutine holds the only database connection and
// waits for this lock, so it never writes under it.
func (a *agents) bind(id string, l link) error {
	a.mu.Lock()
	old, linked := a.links[id]
	// Unlinked conversations are looked up by their own ID, as Claude Code's are.
	keep := old == l || !linked && l.Agent == defaultAgent
	if !keep {
		a.links[id] = l
	}
	a.mu.Unlock()
	if keep {
		return nil
	}
	return a.store.put(linkPrefix+id, l)
}

func (a *agents) Find(id string) agent.Session {
	a.mu.Lock()
	l, linked := a.links[id]
	a.mu.Unlock()
	if linked {
		s := agent.Session{}
		if l.Native != "" {
			s = a.backend(l.Agent).Find(l.Native)
		}
		s.ID, s.Agent, s.Native = id, l.Agent, l.Native
		return s
	}
	for _, b := range a.backends {
		if s := b.Find(id); s.Path != "" {
			s.Agent, s.Native = b.ID(), s.ID
			return s
		}
	}
	return agent.Session{ID: id}
}

func (a *agents) List() []agent.Session {
	a.mu.Lock()
	ids := map[link]string{}
	for id, l := range a.links {
		ids[l] = id
	}
	a.mu.Unlock()
	var out []agent.Session
	for _, b := range a.backends {
		for _, s := range b.List() {
			s.Agent, s.Native = b.ID(), s.ID
			if id := ids[link{s.Agent, s.Native}]; id != "" {
				s.ID = id
			}
			out = append(out, s)
		}
	}
	return out
}

type agentOption struct {
	ID     string        `json:"id"`
	Name   string        `json:"name"`
	Models []agent.Model `json:"models"`
	inference
}

// options lists agents that can run now. Asking an agent for its models starts
// it, so that happens in the background; changed announces the answer.
func (a *agents) options(ctx context.Context, wg *sync.WaitGroup, changed func()) []agentOption {
	out := []agentOption{}
	for _, b := range a.backends {
		if !b.Installed() {
			continue
		}
		id := b.ID()
		a.mu.Lock()
		c := a.catalogs[id]
		if c == nil {
			c = &catalogState{}
			a.catalogs[id] = c
		}
		if id == defaultAgent {
			c.catalog, _ = b.Catalog(ctx) // Fixed. It starts nothing.
		} else if !c.loading && time.Now().After(c.next) && ctx.Err() == nil {
			c.loading = true
			wg.Go(func() {
				ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
				defer cancel()
				catalog, err := b.Catalog(ctx)
				a.mu.Lock()
				c.loading, c.next = false, time.Now().Add(10*time.Minute)
				if err == nil {
					c.catalog = catalog
				}
				a.mu.Unlock()
				if err == nil {
					changed()
				}
			})
		}
		catalog := c.catalog
		a.mu.Unlock()
		if len(catalog.Models) == 0 {
			continue
		}
		o := agentOption{ID: id, Name: b.Name(), Models: catalog.Models, inference: inference{Model: catalog.Model}}
		var last inference
		a.store.get("agent-inference:"+id, &last)
		if slices.ContainsFunc(catalog.Models, func(m agent.Model) bool { return m.ID == last.Model }) {
			o.inference = last
		}
		for _, m := range catalog.Models {
			if m.ID == o.Model && !slices.Contains(m.Efforts, o.Effort) {
				o.Effort = m.Effort
			}
		}
		out = append(out, o)
	}
	return out
}

var modelName = regexp.MustCompile(`^[A-Za-z0-9][\w.:/@+-]{0,199}$`)
var effortName = regexp.MustCompile(`^[A-Za-z0-9][\w-]{0,31}$`)

func validFor(backend, model, effort string) bool {
	if backend == "" || backend == defaultAgent {
		return validInference(model, effort)
	}
	return modelName.MatchString(model) && effortName.MatchString(effort)
}
