// Package relay defines the wire format shared by the Core and Lite gateways.
package relay

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"
)

const Path = "/api/v1/remote/tunnel"
const Proof = "X-Moe-Node-Key"

type Entry struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Favorite bool   `json:"favorite"`
}
type Directory struct {
	Name string  `json:"name"`
	Apps []Entry `json:"apps"`
}
type Node struct {
	ID     string `json:"id"`
	Origin string `json:"origin"`
	Directory
}

// Only a node with the original random key can register the same origin again.
func ID(owner int64, key string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d:%s", owner, key))))[:26]
}
func Domain(core *url.URL) string { return strings.TrimPrefix(core.Hostname(), "app.") }
func Host(core *url.URL, label, id string) string {
	h := label + "-" + id + "-lite." + Domain(core)
	if p := core.Port(); p != "" {
		h += ":" + p
	}
	return h
}
func Origin(core *url.URL, id string) string { return core.Scheme + "://" + Host(core, "w", id) }

var remote = regexp.MustCompile(`^(w|a-[0-9a-f]{24})-([0-9a-f]{26})-lite$`)

func Parse(hostname, domain string) (string, string) {
	label, found := strings.CutSuffix(hostname, "."+domain)
	if !found {
		return "", ""
	}
	m := remote.FindStringSubmatch(label)
	if m == nil {
		return "", ""
	}
	return m[1], m[2]
}
func Reserved(host, platform string) bool {
	_, id := Parse(host, strings.TrimPrefix(platform, "app."))
	return id != ""
}

// One client-initiated stream carries directory snapshots. All other streams
// are opened by Core and carry ordinary HTTP, including streaming responses.
func Mux(ctx context.Context, ws *websocket.Conn, client bool) (*yamux.Session, error) {
	c := websocket.NetConn(ctx, ws, websocket.MessageBinary)
	cfg := yamux.DefaultConfig()
	cfg.LogOutput = io.Discard
	cfg.KeepAliveInterval = 15 * time.Second
	cfg.StreamOpenTimeout = 10 * time.Second
	cfg.StreamCloseTimeout = 15 * time.Second
	if client {
		return yamux.Client(c, cfg)
	}
	return yamux.Server(c, cfg)
}
