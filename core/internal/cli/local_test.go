package cli

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Pages default to the user's data and the CLI to shared data. A miss says what
// was searched, and names the other scope only when the answer is there.
func TestLocalDataMiss(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user := strings.Contains(r.URL.Path, "/kv/user")
		switch {
		case strings.HasSuffix(r.URL.Path, "/kv/user/progress"):
			w.Write([]byte(`{"key":"progress","value":1}`))
		case strings.Contains(r.URL.Path, "/kv/") && strings.Count(r.URL.Path, "/") > 7:
			w.WriteHeader(404)
			w.Write([]byte(`{"error":"not_found"}`))
		case user:
			w.Write([]byte(`{"items":[{"key":"progress"}]}`))
		default:
			w.Write([]byte(`{"items":[],"files":[]}`))
		}
	}))
	defer server.Close()
	shared, user := DataScope{}, DataScope{User: "@current"}
	run := func(local bool, f func(*Client) error) string {
		var out bytes.Buffer
		c := New(Config{Server: server.URL, Token: "t"}, &out)
		c.local = local
		if err := f(c); err != nil {
			return err.Error()
		}
		return strings.TrimSpace(out.String())
	}
	ctx := context.Background()
	for _, test := range []struct {
		local bool
		f     func(*Client) error
		want  string
	}{
		{true, func(c *Client) error { return c.KVGet(ctx, "a", shared, "progress") }, `Not found: "progress" in shared app data | Exists in the current user's data: add --current-user`},
		{true, func(c *Client) error { return c.KVGet(ctx, "a", user, "none") }, `Not found: "none" in the current user's data or shared app data`},
		{false, func(c *Client) error { return c.KVGet(ctx, "a", shared, "progress") }, "not_found (HTTP 404)"},
		{true, func(c *Client) error { return c.KVList(ctx, "a", shared, "", false) }, "Empty: shared app data | The current user's data has entries: add --current-user"},
		{true, func(c *Client) error { return c.FilesList(ctx, "a", shared) }, "Empty: shared app data and the current user's data"},
		{true, func(c *Client) error { return c.Invalidate(ctx, "a", shared, "x") }, `Sent: "x" to pages subscribed in shared app data`},
	} {
		if got := run(test.local, test.f); got != test.want {
			t.Errorf("got  %s\nwant %s", got, test.want)
		}
	}
}
