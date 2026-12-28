package claude

import (
	"io"
	"slices"
	"sync"
)

// Input feeds messages to a running Claude. One sent while a tool runs is read
// right after that tool; one sent during the final answer starts another turn.
type Input struct {
	mu     sync.Mutex
	ready  sync.Cond
	buf    []byte
	unread []Prompt
	closed bool
}

func NewInput(first Prompt) *Input {
	in := &Input{buf: input(first, "")}
	in.ready.L = &in.mu
	return in
}

// Send reports false once this process takes no more messages.
func (in *Input) Send(p Prompt) bool {
	in.mu.Lock()
	defer in.mu.Unlock()
	if in.closed {
		return false
	}
	in.buf = append(in.buf, input(p, p.CID)...)
	in.unread = append(in.unread, p)
	in.ready.Signal()
	return true
}

// Claude still handles what it was sent before the end of input.
func (in *Input) Close() {
	in.mu.Lock()
	defer in.mu.Unlock()
	in.closed = true
	in.ready.Signal()
}

func (in *Input) Read(b []byte) (int, error) {
	in.mu.Lock()
	defer in.mu.Unlock()
	for len(in.buf) == 0 && !in.closed {
		in.ready.Wait()
	}
	if len(in.buf) == 0 {
		return 0, io.EOF
	}
	n := copy(b, in.buf)
	in.buf = in.buf[n:]
	return n, nil
}

// take matches Claude's acknowledgement to a message sent during the run.
func (in *Input) take(cid string) (Prompt, bool) {
	in.mu.Lock()
	defer in.mu.Unlock()
	i := slices.IndexFunc(in.unread, func(p Prompt) bool { return p.CID == cid })
	if i < 0 {
		return Prompt{}, false
	}
	p := in.unread[i]
	in.unread = slices.Delete(in.unread, i, i+1)
	return p, true
}
