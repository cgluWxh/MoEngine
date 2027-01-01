package lite

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"maps"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"moengine/core/internal/moeapi"
)

// A service is a file the user or an agent runs themselves. The file is its
// identity; the port is only where it was last shown. Lite never starts or
// stops it. Its page may use KV, Files and Shared State like any app.
func (p project) service() bool { return p.Port > 0 }

func (p project) serviceAddr() string { return "localhost:" + strconv.Itoa(p.Port) }

// What to add after the file in a show command.
func (p project) portFlag() string {
	if !p.service() {
		return ""
	}
	return " --port " + strconv.Itoa(p.Port)
}

// Lite's own port is never proxied. Some servers listen only on ::1, so the
// name is used instead of an address. The environment's proxy is ignored.
var serviceTransport = &http.Transport{MaxIdleConnsPerHost: 16, IdleConnTimeout: 30 * time.Second}

// probeService checks that something answers and reads the title of its page.
func probeService(ctx context.Context, port int) (string, error) {
	if port < 1 || port > 65535 || strings.HasSuffix(host, ":"+strconv.Itoa(port)) {
		return "", errors.New("--port needs the port your service listens on.")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", "http://localhost:"+strconv.Itoa(port)+"/", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "text/html")
	res, err := (&http.Client{Transport: serviceTransport}).Do(req)
	if err != nil {
		return "", fmt.Errorf("No web server answered on localhost:%d. Start the service, then show it again.", port)
	}
	defer res.Body.Close()
	head, _ := io.ReadAll(io.LimitReader(res.Body, 128<<10))
	return pageTitle(head), nil
}

func serviceProject(path string, port int, title string) (project, error) {
	p, err := newSingle(path)
	if err != nil {
		return p, err
	}
	// Many entry files share a name such as start.sh. Their folders don't.
	p.Title = fmt.Sprintf("%s :%d", cmp.Or(title, filepath.Base(p.Dir)), port)
	p.Port = port
	return p, nil
}

// Caller holds h.mu. Registers the file, or moves its service to a new port.
func (h *hosts) showService(root, path string, port int, title string) (string, error) {
	real, err := filepath.EvalSymlinks(root)
	if err != nil || !h.readableRoot(real) {
		return "", errors.New("工作目录不可用或是磁盘根目录")
	}
	if htmlSource(path) {
		return "", errors.New("HTML files open without --port. For a service, show the file that starts it.")
	}
	// As in presentationWith: resolve the folder, but not the file itself.
	if dir, e := filepath.EvalSymlinks(filepath.Dir(path)); e == nil {
		path = filepath.Join(dir, filepath.Base(path))
	}
	rel, err := filepath.Rel(real, path)
	if err != nil {
		return "", err
	}
	f, err := openLocal(real, filepath.ToSlash(rel))
	if errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("File not found: %s", path)
	}
	if err != nil {
		return "", fmt.Errorf("--port needs the file that starts the service: a regular file inside the working directory %s, not a folder, link or hidden path.", real)
	}
	f.Close()
	p, err := serviceProject(path, port, title)
	if err != nil {
		return "", err
	}
	if old, ok := h.bySource(path); ok {
		p.Name, p.Stable = old.Name, old.id()
		if p == old {
			return old.Name, nil
		}
	}
	next := maps.Clone(h.projects)
	next[p.Name] = p
	if err = h.store.put("projects", next); err != nil {
		return "", err
	}
	h.projects = next
	return p.Name, nil
}

func moeCookie(name string) bool {
	return strings.HasPrefix(name, "moe_") || strings.HasPrefix(name, "__Host-moe")
}

// serveService forwards one already authorized request. The service sees a
// plain visit to localhost, so development servers need no configuration.
func serveService(w http.ResponseWriter, r *http.Request, p project, parent string) {
	addr := p.serviceAddr()
	local := "http://" + addr
	frame := r.Method == "GET" && r.Header.Get("Sec-Fetch-Dest") == "iframe"
	// The service decides its own caching. A form post needs its real Origin,
	// which the stricter policy of other apps would turn into null.
	w.Header().Del("Cache-Control")
	w.Header().Del("X-Content-Type-Options")
	w.Header().Set("Referrer-Policy", "same-origin")
	proxy := httputil.ReverseProxy{
		Transport:     serviceTransport,
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			out := pr.Out
			out.URL.Scheme, out.URL.Host, out.Host = "http", addr, addr
			if out.Header.Get("Origin") != "" {
				out.Header.Set("Origin", local)
			}
			if ref, err := url.Parse(out.Header.Get("Referer")); err == nil && ref.Host == pr.In.Host {
				ref.Scheme, ref.Host = "http", addr
				out.Header.Set("Referer", ref.String())
			}
			out.Header.Del("Cookie")
			for _, c := range pr.In.Cookies() {
				if !moeCookie(c.Name) {
					out.AddCookie(c)
				}
			}
			if frame {
				// The page is changed on the way, so neither a compressed copy nor
				// "not modified" is useful.
				out.Header.Set("Accept-Encoding", "identity")
				out.Header.Del("If-None-Match")
				out.Header.Del("If-Modified-Since")
			}
		},
		ModifyResponse: func(res *http.Response) error {
			head := res.Header
			// Ours say who may embed the page; the service's would block that, or js.
			head.Del("X-Frame-Options")
			head.Del("Content-Security-Policy")
			head.Del("Referrer-Policy")
			cookies := head.Values("Set-Cookie")
			head.Del("Set-Cookie")
			for _, line := range cookies {
				if c, err := http.ParseSetCookie(line); err == nil && !moeCookie(c.Name) {
					head.Add("Set-Cookie", line)
				}
			}
			if to, err := url.Parse(head.Get("Location")); err == nil && to.Host != "" && to.Port() == strconv.Itoa(p.Port) && (to.Hostname() == "localhost" || to.Hostname() == "127.0.0.1" || to.Hostname() == "::1") {
				to.Scheme, to.Host = "", ""
				if to.Path == "" {
					to.Path = "/"
				}
				head.Set("Location", to.String())
			}
			if !frame || head.Get("Content-Encoding") != "" || !strings.HasPrefix(strings.ToLower(head.Get("Content-Type")), "text/html") {
				return nil
			}
			prefix, err := io.ReadAll(io.LimitReader(res.Body, 4<<10))
			if err != nil {
				return err
			}
			res.Body = struct {
				io.Reader
				io.Closer
			}{instrument(prefix, res.Body, parent), res.Body}
			res.ContentLength = -1
			head.Del("Content-Length")
			head.Del("ETag")
			head.Del("Last-Modified")
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() != nil {
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Moe-Offline", "1")
			if !frame {
				http.Error(w, addr+" 没有响应", http.StatusBadGateway)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusBadGateway)
			fmt.Fprintf(w, offlinePage, html.EscapeString(addr), html.EscapeString(p.File))
		},
	}
	proxy.ServeHTTP(w, r)
}

// Opens the page by itself once the service is back, for example after an
// agent started it.
const offlinePage = `<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>服务未启动</title><link rel="stylesheet" href="/_moe/ui.css">
<main class="page stack"><h2>服务未启动</h2><p>%s 没有响应。启动后会自动打开。</p><p class="muted" style="overflow-wrap:anywhere">%s</p></main>
<script>setInterval(async()=>{if(document.hidden)return;try{const r=await fetch(location.href,{method:'HEAD',cache:'no-store'});if(!r.headers.has('X-Moe-Offline'))location.reload()}catch{}},2000)</script>`

// InjectedScript is everything a service's page receives from the workbench.
// The page needs no import that would fail in an ordinary browser tab:
// window.moe?.sharedState(...) works in both. The script it follows has no
// final semicolon.
func InjectedScript() string {
	return string(frameDiagnosticsJS) + string(frameSharedJS) + "\n;(() => {\n" + moeapi.ClientSource() + "\nglobalThis.moe ??= Moe.createClient();\n})();\n"
}

func instrument(prefix []byte, rest io.Reader, parent string) io.Reader {
	i := len(htmlPreamble.Find(prefix))
	script := `<script src="/_moe/diagnostics.js" data-host="` + html.EscapeString(parent) + `"></script>`
	return io.MultiReader(bytes.NewReader(prefix[:i]), strings.NewReader(script), bytes.NewReader(prefix[i:]), rest)
}
