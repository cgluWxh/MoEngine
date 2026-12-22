package lite

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"moengine/core/internal/cli"
	"moengine/core/internal/relay"
)

func TestRemoteDeviceBoundary(t *testing.T) {
	home := t.TempDir()
	db, err := openDB(filepath.Join(home, "lite.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	core, _ := url.Parse("https://app.example.org")
	b := &hosted{core: core, node: relay.ID(1, rand.Text()), config: cli.Config{Server: core.String()}, store: metadata{db, home}, pending: map[string]*pairRequest{}, sessions: map[string]*hostedSession{}}
	h := &hosts{bridge: b}
	site := relay.Host(core, "w", b.node)
	request := func(host, path string, data any, cookie *http.Cookie, want int) *httptest.ResponseRecorder {
		t.Helper()
		body, _ := json.Marshal(data)
		method := "POST"
		if data == nil {
			method = "GET"
		}
		r := httptest.NewRequest(method, path, bytes.NewReader(body))
		r.Host = host
		r.Header.Set("Origin", "https://"+host)
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h.serveRemote(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: got %d, want %d", host, path, w.Code, want)
		}
		return w
	}
	request("127.0.0.1:4533", "/api/lite/hosts", nil, nil, 404)
	request(hostedHost, "/connect", nil, nil, 404)
	request(site, "/api/v1/console", nil, nil, 401)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := key.PublicKey.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	verify := func() *httptest.ResponseRecorder {
		challenge := rand.Text()
		b.pending[challenge] = &pairRequest{lease: rand.Text(), until: time.Now().Add(time.Minute)}
		hash := sha256.Sum256([]byte(challenge))
		r, s, err := ecdsa.Sign(rand.Reader, key, hash[:])
		if err != nil {
			t.Fatal(err)
		}
		sig := make([]byte, 64)
		r.FillBytes(sig[:32])
		s.FillBytes(sig[32:])
		q := map[string]any{"challenge": challenge, "pub": pub, "signature": sig}
		w := request(site, "/connect/verify", q, nil, 200)
		request(site, "/connect/verify", q, nil, 403)
		return w
	}
	first := verify()
	var pair struct{ ID, Code string }
	if json.Unmarshal(first.Body.Bytes(), &pair) != nil || len(pair.Code) != 6 || len(first.Result().Cookies()) != 0 {
		t.Fatal("first connection must require pairing")
	}
	poll := map[string]string{"id": pair.ID}
	if len(request(site, "/connect/poll", poll, nil, 200).Result().Cookies()) != 0 {
		t.Fatal("cookie before approval")
	}
	b.confirm(pair.Code)
	session := request(site, "/connect/poll", poll, nil, 200).Result().Cookies()[0]
	request(site, "/api/v1/console", nil, session, 200)
	// A paired remote browser can seek without receiving the whole media file.
	dir := canonicalTempDir(t)
	if err := os.WriteFile(filepath.Join(dir, "take.wav"), []byte("0123456789"), 0600); err != nil {
		t.Fatal(err)
	}
	b.next = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { serveLocal(w, r, dir, "take.wav", false) })
	seek := httptest.NewRequest("GET", "/api/lite/document/test", nil)
	seek.Host = site
	seek.AddCookie(session)
	seek.Header.Set("Range", "bytes=6-8")
	part := httptest.NewRecorder()
	h.serveRemote(part, seek)
	if part.Code != 206 || part.Body.String() != "678" || part.Header().Get("Content-Range") != "bytes 6-8/10" || part.Header().Get("Content-Type") != "audio/wav" {
		t.Fatal(part)
	}
	if len(verify().Result().Cookies()) != 1 {
		t.Fatal("paired key not remembered")
	}
	if _, err = db.Exec(`DELETE FROM metadata WHERE key LIKE 'remote-device:%'`); err != nil {
		t.Fatal(err)
	}
	request(site, "/api/v1/console", nil, session, 401)
}
