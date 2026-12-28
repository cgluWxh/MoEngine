package claude

import (
	"context"
	"os"

	"moengine/core/internal/lite/agent"
)

// Backend is Claude Code. Its session IDs are chosen by the workbench.
type Backend struct{ *Index }

func New(home string) Backend { return Backend{NewIndex(home)} }

func (Backend) ID() string      { return "claude" }
func (Backend) Name() string    { return "Claude" }
func (Backend) Installed() bool { return installed() }

func (Backend) Size(s Session) int64 {
	st, err := os.Stat(s.Path)
	if err != nil {
		return 0
	}
	return st.Size()
}
func (Backend) Read(s Session, end int64) (Page, error) { return Read(s.Path, end) }
func (Backend) Tool(ctx context.Context, s Session, call string, full bool, end int64) (*agent.ToolDetail, error) {
	return ReadToolAt(ctx, s.Path, call, full, end)
}
func (Backend) LastTurn(s Session, end int64) (ForkPoint, error) { return LastTurn(s, end) }
func (Backend) Materialized(s Session, p ForkPoint) bool         { return materialized(p, s.Path) }
func (Backend) Rename(_ context.Context, s Session, title string) error {
	return rename(s, title)
}

func (Backend) Catalog(context.Context) (agent.Catalog, error) {
	c := agent.Catalog{Model: "sonnet"}
	for _, m := range [][2]string{{"opus", "Opus"}, {"sonnet", "Sonnet"}, {"haiku", "Haiku"}} {
		c.Models = append(c.Models, agent.Model{ID: m[0], Label: m[1], Efforts: []string{"low", "medium", "high", "xhigh", "max"}, Effort: "medium"})
	}
	return c, nil
}

type job struct {
	*Input
	session Session
	prompt  Prompt
}

func (Backend) Job(s Session, p Prompt) agent.Job { return job{NewInput(p), s, p} }

func (j job) Run(ctx context.Context, ev agent.Events) error {
	ev.Native(j.session.ID)
	return Run(ctx, j.session, j.prompt, j.Input, ev.Progress, ev.Quota, ev.Window)
}
