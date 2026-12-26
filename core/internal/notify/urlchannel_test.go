package notify

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestURLChannel(t *testing.T) {
	var got *http.Request
	status := http.StatusOK
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		w.WriteHeader(status)
	}))
	defer server.Close()

	s, _ := newService(t, Config{}, false)
	s.publicOrigin, _ = url.Parse("https://app.example.com")
	c := s.channel("url")

	endpoint := marshal(urlEndpoint{server.URL + "/KEY/{title}/{body}?group={app}&url={url}"})
	n := notification{appID: "a", appName: "A B", title: "t/1", body: "x&y={title}?", data: map[string]any{"url": "/console/workbench?q=1"}}
	if _, err := c.deliver(context.Background(), endpoint, n); err != nil {
		t.Fatal(err)
	}
	if want := "/KEY/t%2F1/x%26y%3D%7Btitle%7D%3F"; got.URL.EscapedPath() != want {
		t.Errorf("path = %s, want %s", got.URL.EscapedPath(), want)
	}
	if q := got.URL.Query(); q.Get("group") != "A B" || q.Get("url") != "https://app.example.com/console/workbench?q=1" {
		t.Errorf("query = %v", q)
	}

	status = http.StatusBadRequest
	if _, err := c.deliver(context.Background(), endpoint, n); err == nil || strings.Contains(err.Error(), "KEY") {
		t.Errorf("error = %v", err)
	}

	for _, bad := range []string{"", "ftp://x/y", "https://{title}/a", "{url}", "https://x/{nope}"} {
		if validURLEndpoint(marshal(urlEndpoint{bad})) == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if masked := maskURL("https://api.day.app/SECRET/{title}"); strings.Contains(masked, "SECRET") {
		t.Errorf("not masked: %s", masked)
	}
}
