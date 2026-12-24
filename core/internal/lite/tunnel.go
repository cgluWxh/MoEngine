package lite

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/coder/websocket"
	"moengine/core/internal/relay"
)

func (h *hosts) directorySnapshot() relay.Directory {
	name, _ := os.Hostname()
	if name == "" {
		name = "Lite"
	}
	d := relay.Directory{Name: name, Apps: []relay.Entry{}}
	h.mu.Lock()
	defer h.mu.Unlock()
	pins := h.pins()
	for _, p := range h.projects {
		// Core only shows other machines' pinned apps, so nothing else leaves here.
		if id, err := h.projectResource(p); err == nil && pins[id] {
			d.Apps = append(d.Apps, relay.Entry{ID: "app:" + p.id(), Title: p.Title, Favorite: true})
		}
	}
	sort.Slice(d.Apps, func(i, j int) bool { return d.Apps[i].ID < d.Apps[j].ID })
	return d
}

// Validate the exact public origin independently of Core. Never dial a loopback port.
func (h *hosts) serveRemote(w http.ResponseWriter, r *http.Request) {
	b := h.bridge
	label, id := relay.Parse(strings.Split(r.Host, ":")[0], relay.Domain(b.core))
	if id != b.node || r.Host != relay.Host(b.core, label, id) || r.URL.IsAbs() {
		http.NotFound(w, r)
		return
	}
	if label == "w" {
		b.remoteConsole(w, r)
		return
	}
	h.serveApp(w, r, true)
}

func (h *hosts) startTunnel(ctx context.Context) {
	handler := http.HandlerFunc(h.serveRemote)
	b := h.bridge
	linkCtx, cancel := context.WithCancel(ctx)
	b.cancelTunnel = cancel
	go b.watch(ctx)
	go b.watchDevices(ctx)
	go func() {
		defer cancel()
		delay := time.Second
		for linkCtx.Err() == nil {
			start := time.Now()
			err := h.tunnel(linkCtx, handler)
			if linkCtx.Err() != nil {
				return
			}
			if time.Since(start) > time.Minute {
				delay = time.Second
			}
			if delay == time.Second {
				fmt.Fprintln(os.Stderr, "远端隧道断开，正在重连：", err)
			}
			select {
			case <-linkCtx.Done():
				return
			case <-time.After(delay):
			}
			delay = min(30*time.Second, delay*2)
		}
	}()
}

func (h *hosts) tunnel(ctx context.Context, handler http.Handler) error {
	b := h.bridge
	// Core's online registry is volatile. Re-register immediately after a
	// restart instead of waiting for the next session heartbeat.
	if _, err := b.request(ctx, "", nil, false); err != nil {
		return err
	}
	u := "ws" + strings.TrimPrefix(b.config.Server, "http") + relay.Path
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+b.config.Token)
	headers.Set(relay.Proof, b.key)
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	dial, done := context.WithTimeout(ctx, 10*time.Second)
	defer done()
	ws, _, err := websocket.Dial(dial, u, &websocket.DialOptions{HTTPHeader: headers, HTTPClient: client})
	if err != nil {
		return err
	}
	defer ws.CloseNow()
	session, err := relay.Mux(ctx, ws, true)
	if err != nil {
		return err
	}
	defer session.Close()
	control, err := session.Open()
	if err != nil {
		return err
	}
	defer control.Close()
	// This listener is not the CLI/loopback router. Only the explicit browser
	// handler below is reachable, regardless of the headers sent by the peer.
	srv := http.Server{Handler: handler, ReadHeaderTimeout: 8 * time.Second, IdleTimeout: 45 * time.Second}
	defer srv.Close()
	result := make(chan error, 1)
	go func() { result <- srv.Serve(session) }()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var revision uint64
	var sent time.Time
	for {
		if v := h.version(); sent.IsZero() || v != revision || time.Since(sent) >= 15*time.Second {
			data, err := json.Marshal(h.directorySnapshot())
			if err != nil {
				return err
			}
			control.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err = binary.Write(control, binary.BigEndian, uint32(len(data))); err != nil {
				return err
			}
			if _, err = control.Write(data); err != nil {
				return err
			}
			sent = time.Now()
			revision = v
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-result:
			return err
		case <-tick.C:
		}
	}
}
