package agent

import (
	"slices"
	"sync"
	"time"
)

const (
	warmTime  = 15 * time.Minute
	warmLimit = 3
)

// Warm keeps the processes of finished runs, so that the next message of the
// same conversation need not start one. T is what a backend must know to go on.
type Warm[T any] struct {
	mu     sync.Mutex
	idle   []*parked[T] // Oldest first.
	closed bool
	wg     sync.WaitGroup
}

type parked[T any] struct {
	key        string
	p          *Process
	state      T
	stop, done chan struct{}
	dead       bool // Valid after done is closed.
}

// Park takes over p. It ends p after a while, when others need the room, or as
// soon as keep rejects something p says on its own.
func (w *Warm[T]) Park(key string, p *Process, state T, keep func(line []byte) bool) {
	e := &parked[T]{key: key, p: p, state: state, stop: make(chan struct{}), done: make(chan struct{})}
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		p.Close()
		return
	}
	w.idle = append(w.idle, e)
	if len(w.idle) > warmLimit {
		w.wg.Go(w.idle[0].end)
		w.idle = slices.Delete(w.idle, 0, 1)
	}
	w.wg.Go(func() { w.watch(e, keep) })
	w.mu.Unlock()
}

func (w *Warm[T]) watch(e *parked[T], keep func([]byte) bool) {
	timer := time.NewTimer(warmTime)
	defer timer.Stop()
	for alive := true; alive; {
		select {
		case <-e.stop:
			close(e.done)
			return
		case line, ok := <-e.p.Lines:
			alive = ok && keep(line)
		case <-timer.C:
			alive = false
		}
	}
	e.dead = true
	close(e.done)
	w.mu.Lock()
	w.idle = slices.DeleteFunc(w.idle, func(other *parked[T]) bool { return other == e })
	w.mu.Unlock()
	e.p.Close()
}

func (e *parked[T]) end() {
	close(e.stop)
	<-e.done
	e.p.Close()
}

// Take returns the live process of a conversation. The caller owns it again.
func (w *Warm[T]) Take(key string) (p *Process, state T, ok bool) {
	w.mu.Lock()
	i := slices.IndexFunc(w.idle, func(e *parked[T]) bool { return e.key == key })
	if i < 0 {
		w.mu.Unlock()
		return nil, state, false
	}
	e := w.idle[i]
	w.idle = slices.Delete(w.idle, i, i+1)
	w.mu.Unlock()
	close(e.stop)
	<-e.done
	if e.dead {
		return nil, state, false
	}
	return e.p, e.state, true
}

// Close ends every process, including those parked later.
func (w *Warm[T]) Close() error {
	w.mu.Lock()
	w.closed = true
	for _, e := range w.idle {
		w.wg.Go(e.end)
	}
	w.idle = nil
	w.mu.Unlock()
	w.wg.Wait()
	return nil
}
