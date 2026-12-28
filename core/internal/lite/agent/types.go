// Package agent holds what the workbench shares with every local coding agent.
// Each backend translates its own transcript and protocol into these shapes.
package agent

import (
	"bytes"
	"context"
	"io"
	"slices"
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
	Agent       string `json:"agent,omitempty"`
	Native      string `json:"-"` // The backend's own ID, if it assigns one.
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
	Window int     `json:"-"` // Context window, if the transcript records it.
}

type Prompt struct {
	Controls    map[string]int64 `json:"-"`
	Fork        *ForkPoint       `json:"-"`
	ForkSource  Session          `json:"-"`
	AutoCompact int              `json:"-"`
	Page        string           `json:"-"`
	Text        string           `json:"text"`
	Images      []string         `json:"images,omitempty"`
	Model       string           `json:"model"`
	Effort      string           `json:"effort"`
	CID         string           `json:"cid"`
}

func (p Prompt) Block() Block {
	return Block{Kind: "user", CID: p.CID, Text: p.Text, Images: p.Images}
}

func (p Prompt) Initial(name string) Progress {
	return Progress{Model: p.Model, Status: "正在启动 " + name, Items: []Block{p.Block()}}
}

type Progress struct {
	Items      []Block `json:"items"`
	Asks       []Ask   `json:"asks,omitempty"`
	Status     string  `json:"status"`
	ActiveTool bool    `json:"activeTool"`
	Output     int     `json:"output"`
	Estimated  bool    `json:"estimated"`
	Used       int     `json:"used"`
	Model      string  `json:"model"`
}

// Snapshot can be read while the run keeps changing its own items.
func (p Progress) Snapshot() Progress {
	p.Items, p.Asks = slices.Clone(p.Items), slices.Clone(p.Asks)
	if len(p.Asks) > 0 {
		p.Status, p.ActiveTool = "等你回答", false
	}
	return p
}

type Windows struct {
	Five  *Window `json:"five_hour"`
	Seven *Window `json:"seven_day"`
	At    int64   `json:"at"`
}

type Window struct {
	Utilization *float64 `json:"utilization"`
	ResetsAt    *float64 `json:"resetsAt"`
}

type ToolDetail struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Path        string `json:"path,omitempty"`
	Input       string `json:"input,omitempty"`
	Old         string `json:"old,omitempty"`
	Output      string `json:"output,omitempty"`
	Image       bool   `json:"image,omitempty"`
	Done        bool   `json:"done"`
	Failed      bool   `json:"failed"`
	Truncated   bool   `json:"truncated"`
}

// ForkPoint refers only to a completed response in the original transcript.
// End is for reading its prefix; Boundary names the same place to the backend.
type ForkPoint struct {
	Parent, Boundary string
	End              int64
}

type Model struct {
	ID      string   `json:"id"`
	Label   string   `json:"label"`
	Efforts []string `json:"efforts"`
	Effort  string   `json:"effort"` // Used unless the person chose one.
}

// Catalog is what this machine's installation can run right now.
type Catalog struct {
	Models []Model
	Model  string
}

// Events reports a run. Progress may be replaced by a later value at any time.
type Events struct {
	Progress func(Progress)
	Quota    func(Windows)
	Window   func(model string, tokens int)
	Native   func(id string) // Called before the backend writes under its own ID.
}

// Job is one run of a conversation. It already holds its first prompt.
type Job interface {
	// Send reports false once this run takes no more messages. A message is
	// read only when its CID appears in the progress; otherwise the next run
	// starts with it.
	Send(Prompt) bool
	Run(context.Context, Events) error
}

// Backend is one kind of local agent. Offsets are opaque to callers, but grow
// with the transcript and never exceed Size.
type Backend interface {
	ID() string
	Name() string
	Installed() bool
	Find(native string) Session
	List() []Session
	Size(Session) int64
	Read(s Session, end int64) (Page, error)
	Tool(ctx context.Context, s Session, call string, full bool, end int64) (*ToolDetail, error)
	LastTurn(s Session, end int64) (ForkPoint, error)
	// Materialized reports whether s already continues past the fork.
	Materialized(s Session, p ForkPoint) bool
	Rename(ctx context.Context, s Session, title string) error
	Catalog(context.Context) (Catalog, error)
	Job(Session, Prompt) Job
}

// ReadWindow returns a bounded window ending at a complete line boundary. An
// oversized line gets its own page; beyond the cap skip to the prior line.
func ReadWindow(f io.ReaderAt, end, size int64) ([]byte, int64, error) {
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
