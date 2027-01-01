package platform

import (
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"
)

func TestTunnelWebSocket(t *testing.T) {
	near, far := net.Pipe()
	core, err := yamux.Server(near, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer core.Close()
	node, err := yamux.Client(far, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer node.Close()
	go http.Serve(node, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		for {
			kind, data, err := ws.Read(r.Context())
			if err != nil || ws.Write(r.Context(), kind, data) != nil {
				return
			}
		}
	}))
	front := httptest.NewServer(tunnelProxy(core))
	defer front.Close()
	ws, _, err := websocket.Dial(t.Context(), front.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	for _, text := range []string{"one", "two"} {
		if err = ws.Write(t.Context(), websocket.MessageText, []byte(text)); err != nil {
			t.Fatal(err)
		}
		if _, data, err := ws.Read(t.Context()); err != nil || string(data) != text {
			t.Fatal(string(data), err)
		}
	}
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Upgrade", "websocket")
	if appSocket(r, "w") || !appSocket(r, "a-1") {
		t.Fatal("WebSocket allowed for the wrong host")
	}
}
