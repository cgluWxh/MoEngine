package agent

import (
	"slices"
	"sync"
)

// Inbox holds messages sent to a run whose backend accepts them by command.
type Inbox struct {
	mu     sync.Mutex
	items  []Prompt
	closed bool
	ready  chan struct{}
}

func NewInbox() *Inbox { return &Inbox{ready: make(chan struct{}, 1)} }

func (in *Inbox) Send(p Prompt) bool {
	in.mu.Lock()
	defer in.mu.Unlock()
	if in.closed {
		return false
	}
	in.items = append(in.items, p)
	select {
	case in.ready <- struct{}{}:
	default:
	}
	return true
}

func (in *Inbox) Ready() <-chan struct{} { return in.ready }

// Take returns waiting messages up to one that needs a run of its own.
func (in *Inbox) Take() []Prompt {
	in.mu.Lock()
	defer in.mu.Unlock()
	n := slices.IndexFunc(in.items, Prompt.Compacts)
	if n < 0 {
		n = len(in.items)
	}
	out := slices.Clone(in.items[:n])
	in.items = slices.Delete(in.items, 0, n)
	return out
}

func (in *Inbox) Close() {
	in.mu.Lock()
	defer in.mu.Unlock()
	in.closed = true
}

// Compacts reports the one command that a backend may handle outside a turn.
func (p Prompt) Compacts() bool { return p.Text == "/compact" }
