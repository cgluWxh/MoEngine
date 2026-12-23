package lite

import (
	"path/filepath"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

// One directory watch survives editors that save by replacing the file. Each
// SSE connection receives only invalidations for its own open document.
type documentWatches struct {
	mu   sync.Mutex
	dirs map[string]*watchedDir
}

type watchedDir struct {
	watcher   *fsnotify.Watcher
	listeners map[chan string]string
}

func (w *documentWatches) subscribe(path string) (<-chan string, func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	dir := filepath.Dir(path)
	ch := make(chan string, 2)
	d := w.dirs[dir]
	if d == nil {
		watcher, err := fsnotify.NewWatcher()
		if err == nil {
			err = watcher.Add(dir)
		}
		if err != nil {
			if watcher != nil {
				watcher.Close()
			}
			ch <- "watch-error"
			return ch, func() {}
		}
		if w.dirs == nil {
			w.dirs = make(map[string]*watchedDir)
		}
		d = &watchedDir{watcher, make(map[chan string]string)}
		w.dirs[dir] = d
		go w.run(d, dir)
	}
	d.listeners[ch] = path
	return ch, func() {
		w.mu.Lock()
		delete(d.listeners, ch)
		last := len(d.listeners) == 0
		if last {
			delete(w.dirs, dir)
		}
		w.mu.Unlock()
		if last {
			d.watcher.Close()
		}
	}
}

func (w *documentWatches) run(d *watchedDir, dir string) {
	pending := make(map[string]bool)
	var flush <-chan time.Time
	notify := func(kind string) {
		w.mu.Lock()
		defer w.mu.Unlock()
		for ch, path := range d.listeners {
			if kind == "document-changed" && !pending[path] {
				continue
			}
			select {
			case ch <- kind:
			default:
			} // A queued invalidation already triggers a fresh read.
		}
	}
	for {
		select {
		case ev, ok := <-d.watcher.Events:
			if !ok {
				return
			}
			if ev.Name == dir && ev.Op&(fsnotify.Remove|fsnotify.Rename) != 0 {
				notify("watch-error")
				return
			}
			pending[ev.Name] = true
			if flush == nil {
				flush = time.After(80 * time.Millisecond)
			}
		case err, ok := <-d.watcher.Errors:
			if !ok {
				return
			}
			if err == fsnotify.ErrEventOverflow {
				notify("sync")
			} else {
				notify("watch-error")
			}
		case <-flush:
			notify("document-changed")
			clear(pending)
			flush = nil
		}
	}
}
