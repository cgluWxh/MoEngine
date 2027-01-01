package lite

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"moengine/core/internal/access"
	"moengine/core/internal/appctx"
	"moengine/core/internal/auth"
	"moengine/core/internal/identity"
	"moengine/core/internal/manifest"
	"moengine/core/internal/moeapi"
	"moengine/core/internal/relay"
	"moengine/core/internal/static"
)

// Registered projects are explicit. Never scan the user's work tree or execute build/run.
type project struct {
	Registration string `json:"registration,omitempty"`
	Open         string `json:"open,omitempty"`
	Name         string `json:"name"`
	Dir          string `json:"dir"`
	Title        string `json:"title"`
	Static       string `json:"static"`
	SPA          bool   `json:"spa"`
	File         string `json:"file,omitempty"`
	Stable       string `json:"stable,omitempty"`
	Port         int    `json:"port,omitempty"`
}

func (p project) id() string {
	if p.Stable != "" {
		return p.Stable
	}
	sum := sha256.Sum256([]byte(p.Name + "\x00" + p.Dir))
	return fmt.Sprintf("m-%x", sum[:12])
}

// A single-file app is registered under an ID, so people see its title instead.
func (p project) label() string {
	if p.File != "" && p.Title != "" {
		return p.Title
	}
	return p.Name
}

// Separate origins, same site: Strict app cookies work inside the console iframe.
func (p project) host() string { return p.id() + "." + host }
func (p project) root() (string, error) {
	root, err := filepath.EvalSymlinks(filepath.Join(p.Dir, p.Static))
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(p.Dir, root)
	if err != nil || !filepath.IsLocal(rel) {
		return "", errors.New("static directory escapes project")
	}
	return root, nil
}
func (p project) call(internal bool) *appctx.Call {
	return &appctx.Call{
		App:  appctx.App{ID: p.id(), Manifest: &manifest.Manifest{Name: p.Name, Static: p.Static, SPA: p.SPA}},
		Role: access.RoleOwner, Internal: internal,
		Identity: identity.Identity{User: &auth.User{ID: 1, Username: "local"}, Source: identity.Cookie},
	}
}

type presentation struct {
	Editor           string `json:"editor,omitempty"`
	Open             string `json:"open,omitempty"`
	ID               string `json:"id"`
	Name             string `json:"name"`
	Title            string `json:"title"`
	AppID            string `json:"appId"`
	Handler          string `json:"handler,omitempty"`
	FileKey          string `json:"fileKey,omitempty"`
	Single           bool   `json:"single,omitempty"`
	Directed         bool   `json:"directed,omitempty"`
	Root             string `json:"root,omitempty"`
	Resource         string `json:"resource"`
	ResourceID       string `json:"resourceId,omitempty"`
	ReferenceVersion string `json:"referenceVersion,omitempty"`
	Seq              int64  `json:"seq"`
	Refresh          bool   `json:"refresh,omitempty"`
	Unavailable      bool   `json:"unavailable,omitempty"`
	Scope            string `json:"scope,omitempty"`
	Origin           string `json:"origin,omitempty"`
	ProjectID        string `json:"projectId,omitempty"`
	Standalone       bool   `json:"standalone,omitempty"`
	Favorite         bool   `json:"favorite,omitempty"`
	LastShown        int64  `json:"lastShown,omitempty"`
	project          string
	dataID           string
	DefaultData      bool `json:"defaultData,omitempty"`
}

type grant struct {
	document           *presentation
	name, root, dataID string
	cookie             string
	tickets            map[string]time.Time
	ctx                context.Context
	cancel             context.CancelFunc
}
type hosts struct {
	watches       documentWatches
	states        *stateRouter
	directed      map[string]string // resource -> latest directed invitation, no browser identity
	bridge        *hosted
	username      string
	store         metadata
	stores        *moeapi.Stores
	api           *moeapi.Handler
	console       *loginGate
	fileInstance  string
	secret        string
	mu            sync.Mutex
	projects      map[string]project
	grants        map[string]*grant
	workspace     func(string) string
	conversations func(string, string) (string, error)
	turn          func(string) (page, turn string)
	revision      uint64
}

func newHosts(m metadata, gate *loginGate, mux *http.ServeMux, stores *moeapi.Stores) *hosts {
	h := &hosts{store: m, stores: stores, console: gate, secret: rand.Text(), projects: map[string]project{}, grants: map[string]*grant{}, api: &moeapi.Handler{KV: moeapi.NewKV(stores), Files: moeapi.NewFiles(stores, 200<<20), Logger: slog.Default()}}
	m.get("projects", &h.projects)
	h.nameMaintenance()
	h.convertPins()
	h.fileInstance = rand.Text()
	mux.HandleFunc("GET /api/chat/files", h.nodeFiles)
	mux.HandleFunc("POST /api/chat/files/probe", h.probeText)
	mux.HandleFunc("POST /api/chat/files/open", h.openNode)
	mux.HandleFunc("POST /api/chat/files/upload", h.nodeUpload)
	mux.HandleFunc("GET /api/chat/download", h.nodeDownload)
	mux.HandleFunc("GET /api/lite/workspaces/{scope}", h.workspaceInfo)
	mux.HandleFunc("PATCH /api/lite/workspaces/{scope}", h.workspaceInfo)
	mux.HandleFunc("POST /api/lite/discussions", h.discussionDraft)
	mux.HandleFunc("GET /api/lite/resources/{id}", h.resourceDetails)
	mux.HandleFunc("GET /api/lite/apps", h.list)
	mux.HandleFunc("GET /api/lite/library", h.library)
	mux.HandleFunc("PUT /api/lite/resources/{id}/pin", h.pinResource)
	mux.HandleFunc("POST /api/lite/resource-description", func(w http.ResponseWriter, r *http.Request) { h.describe(w, r, false) })
	mux.HandleFunc("POST /api/lite/apps/{name}/open", h.launch)
	return h
}

// Only the CLI can introduce a new association. The console can reopen existing ones.
func (h *hosts) show(session, name string) error { return h.present(session, name, false) }
func (h *hosts) present(session, name string, refresh bool) error {
	return h.presentWith(session, name, refresh, "")
}
func (h *hosts) presentWith(session, name string, refresh bool, handler string) error {
	return h.presentRequest(session, name, refresh, handler, nil)
}
func (h *hosts) presentRequest(session, name string, refresh bool, handler string, target *showTarget) error {
	if name == textEditor || name == markdownEditor || binaryViewer(name) {
		return errors.New("请指定要打开的文件")
	}
	if !validID.MatchString(session) {
		return errors.New("请指定有效的 --session UUID，或在 Lite 对话中执行")
	}
	var root string
	if h.workspace != nil {
		root = h.workspace(session)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	db := h.store.db
	scope, err := memberScope(db, session)
	if err != nil {
		return err
	}
	if _, app := h.projects[name]; !app && target != nil && target.path != "" {
		name = target.path
	}
	if target != nil && target.port != 0 {
		if handler != "" {
			return errors.New("--port shows the file's service and --with opens the file. Use one.")
		}
		if name, err = h.showService(root, target.path, target.port, target.title); err != nil {
			return err
		}
	}
	handler, editor := h.opener(handler)
	if handler == textEditor && binaryViewer(fileHandler(name)) || handler != "" && handler != textEditor && handler != fileHandler(name) {
		return errors.New("所选打开方式不可用或不支持此文件")
	}
	if filepath.IsAbs(name) && handler == "" && appSource(name) {
		var err error
		name, err = h.showSource(name)
		if err != nil {
			return err
		}
	}
	var data string
	if p, ok := h.projects[name]; ok && handler == "" {
		route, e := h.route(session, p)
		if e != nil {
			return e
		}
		if route.bound {
			root = route.root
		}
		data = route.data
	}
	tab, err := h.presentationWith(root, name, handler)
	if editor != "" {
		tab.Editor = editor
	}
	if err == nil && data != "" {
		tab.dataID = data
		tab.AppID = dataSite(h.projects[name], tab.Root, data)
	}
	if err != nil {
		return err
	}
	if target != nil {
		target.tab = tab
		if target.hasState {
			switch tab.Handler {
			case imageViewer:
				return errors.New("Image Viewer has no writable state. Omit --state.")
			case markdownEditor, pdfReader, textEditor, mediaPlayer:
				refresh = false // Navigate the live document, not a replacement app.
			default:
				if refresh && target.stream == nil {
					return errOfflineRefresh
				}
			}
		}
	}
	// A document refresh can fill existing notes, but never creates a presentation.
	documentRefresh := refresh && tab.Handler != ""
	if documentRefresh && (target == nil || target.description == "") {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if !documentRefresh {
		if tab.Resource, err = h.recordUse(tx, scope, session, tab, refresh); err != nil {
			return err
		}
	}
	if target != nil {
		target.tab = tab
		if target.description != "" {
			if err := target.describe(tx); err != nil {
				return err
			}
		}
	}
	if err = tx.Commit(); err == nil {
		if target != nil && target.stream != nil && !documentRefresh {
			h.markDirected(tab.Resource, tab.ID)
		}
		h.revision++
	}
	return err
}
func (h *hosts) list(w http.ResponseWriter, _ *http.Request) {
	h.mu.Lock()
	items := make([]project, 0, len(h.projects))
	for _, p := range h.projects {
		items = append(items, p)
	}
	h.mu.Unlock()
	slices.SortFunc(items, func(a, b project) int { return strings.Compare(a.Name, b.Name) })
	respond(w, items)
}
func (h *hosts) register(dir string) (project, error) {
	var p project
	if !filepath.IsAbs(dir) {
		return p, errors.New("expected absolute project directory")
	}
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return p, err
	}
	mf, err := manifest.Load(dir, "")
	if err != nil {
		return p, err
	}
	if mf.HasBackend() || mf.Static == "" {
		return p, errors.New("目前只支持有 static 且没有 run 的应用，请先自行构建静态资源")
	}
	p = project{Name: mf.Name, Dir: dir, Title: mf.DisplayName(), Static: mf.Static, SPA: mf.SPA, Open: mf.Open}
	root, err := p.root()
	if err != nil {
		return p, err
	}
	if rel, e := filepath.Rel(root, filepath.Join(h.store.home, ".moe")); e == nil && filepath.IsLocal(rel) {
		return p, errors.New("static root must not expose ~/.moe")
	}
	if st, e := os.Stat(root); e != nil || !st.IsDir() {
		return p, errors.New("static directory missing")
	}
	return p, nil
}
func (h *hosts) update(p project, remove bool) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	old, exists := h.projects[p.Name]
	if remove && !exists {
		return errors.New("应用未登记")
	}
	if !remove && exists && (old.Dir != p.Dir || old.File != p.File) {
		return errors.New("同名应用已登记，请先 moe unhost")
	}
	next := make(map[string]project, len(h.projects))
	for k, v := range h.projects {
		next[k] = v
	}
	if remove {
		delete(next, p.Name)
	} else {
		if exists {
			p.Stable = old.Stable
			p.Registration = old.Registration
		} else {
			p.Registration = rand.Text()
		}
		next[p.Name] = p
	}
	if err := h.store.put("projects", next); err != nil {
		return err
	}
	h.projects = next
	if remove {
		for key, g := range h.grants {
			if g.name == p.Name {
				g.cancel()
				delete(h.grants, key)
			}
		}
	}
	h.revision++
	return nil
}
func (h *hosts) launch(w http.ResponseWriter, r *http.Request) {
	h.console.mu.Lock()
	login := h.console.login
	h.console.mu.Unlock()
	h.mu.Lock()
	defer h.mu.Unlock()
	p, ok := h.projects[r.PathValue("name")]
	root, site, dataID := p.Dir, p.host(), p.id()
	asset := p.id()
	var doc *presentation
	if id := r.URL.Query().Get("tab"); id != "" {
		t, found := h.findTab(id)
		if found && t.Handler != "" && t.Editor == p.Name && openKinds[p.Open] == t.Handler {
			doc = &t
		} else if !found || t.Handler != "" || t.Name != p.Name {
			http.NotFound(w, r)
			return
		}
		if t.Root != "" {
			root = t.Root
		}
		asset = t.AppID
		site = asset + "." + host
		if doc != nil {
			// Keep each app and document root bound to its original grant.
			sum := sha256.Sum256([]byte(p.id() + "\x00document\x00" + root + "\x00" + t.Name))
			site = fmt.Sprintf("m-%x.%s", sum[:12], host)
		} else if t.dataID != "" {
			dataID = t.dataID
		}
	}
	if !ok || (r.URL.Query().Has("appId") && r.URL.Query().Get("appId") != asset) {
		http.NotFound(w, r)
		return
	}
	scheme := "http"
	if s, ok := r.Context().Value(sessionKey{}).(*hostedSession); ok {
		login = s.ctx
		if s.device != "" {
			scheme = h.bridge.core.Scheme
			sum := sha256.Sum256([]byte(site + ":" + s.cookie))
			site = relay.Host(h.bridge.core, fmt.Sprintf("a-%x", sum[:12]), h.bridge.node)
		} else {
			site = strings.TrimSuffix(site, host) + strings.ToLower(s.lease) + "." + hostedHost
		}
	}
	g := h.grants[site]
	if g == nil || g.ctx.Err() != nil {
		ctx, cancel := context.WithCancel(login)
		g = &grant{name: p.Name, root: root, dataID: dataID, ctx: ctx, cancel: cancel, tickets: make(map[string]time.Time), document: doc}
		h.grants[site] = g
	}
	for key, until := range g.tickets {
		if time.Now().After(until) {
			delete(g.tickets, key)
		}
	}
	ticket := rand.Text()
	g.tickets[ticket] = time.Now().Add(30 * time.Second)
	link := scheme + "://" + site + "/_moe/launch?ticket=" + ticket
	if r.URL.Query().Has("appId") || r.URL.Query().Has("embed") {
		respond(w, map[string]string{"url": link})
		return
	}
	http.Redirect(w, r, link, http.StatusSeeOther)
}
func (h *hosts) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Host == hostedHost && h.bridge != nil {
		h.bridge.ServeHTTP(w, r)
		return
	}
	if r.Host == host {
		h.console.ServeHTTP(w, r)
		return
	}
	if r.Host == "127.0.0.1:4533" {
		h.command(w, r)
		return
	}
	if !strings.HasSuffix(r.Host, "."+host) && !strings.HasSuffix(r.Host, "."+hostedHost) {
		http.NotFound(w, r)
		return
	}
	h.serveApp(w, r, false)
}
func (h *hosts) serveApp(w http.ResponseWriter, r *http.Request, tunneled bool) {
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	h.mu.Lock()
	g := h.grants[r.Host]
	var p project
	if g != nil {
		p = h.projects[g.name]
	} else {
		for _, candidate := range h.projects {
			if candidate.host() == r.Host {
				p = candidate
				break
			}
		}
	}
	if p.Name == "" {
		h.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	if g == nil || g.ctx.Err() != nil {
		h.mu.Unlock()
		http.Error(w, "请从 MoEngine Lite 应用页打开", 401)
		return
	}
	remote := h.bridge != nil && strings.HasSuffix(r.Host, "."+hostedHost)
	ancestors := origin
	scheme, cookieName := "http", "moe_local_app"
	if tunneled {
		scheme, cookieName = h.bridge.core.Scheme, "__Host-moe-app"
		ancestors = relay.Origin(h.bridge.core, h.bridge.node) + " " + h.bridge.config.Server
	} else if remote {
		ancestors = hostedOrigin + " " + h.bridge.config.Server
	}
	w.Header().Set("Content-Security-Policy", "frame-ancestors "+ancestors)
	ticket := r.URL.Query().Get("ticket")
	if r.Method == "GET" && r.URL.Path == "/_moe/launch" && time.Now().Before(g.tickets[ticket]) {
		delete(g.tickets, ticket)
		if g.cookie == "" {
			g.cookie = rand.Text()
		}
		cookie := g.cookie
		h.mu.Unlock()
		if remote || tunneled {
			http.SetCookie(w, partitionCookie(cookieName, cookie))
		} else {
			http.SetCookie(w, &http.Cookie{Name: "moe_local_app", Value: cookie, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		// Only a workbench frame with pending initial state uses the handshake.
		// window.name crosses this same-origin redirect, then shared.js clears it.
		if r.URL.Query().Get("init") == "1" && r.Header.Get("Sec-Fetch-Dest") == "iframe" {
			fmt.Fprintf(w, `<!doctype html><script>const host=%q;addEventListener('message',e=>{if(e.origin===host&&e.source===parent&&e.data?.type==='moe.init'){window.name='moe:'+JSON.stringify(e.data.initial);location.replace('/')}});parent.postMessage({type:'moe.init'},host)</script>`, strings.Fields(ancestors)[0])
		} else {
			fmt.Fprint(w, `<!doctype html><script>location.replace('/')</script><a href="/">打开应用</a>`)
		}
		return
	}
	cookie, err := r.Cookie(cookieName)
	ok := err == nil && g.cookie != "" && cookie.Value == g.cookie
	h.mu.Unlock()
	if !ok {
		http.Error(w, "请从 MoEngine Lite 应用页打开", 401)
		return
	}
	if origin := r.Header.Get("Origin"); (origin != "" || r.Method != "GET" && r.Method != "HEAD") && origin != scheme+"://"+r.Host {
		http.Error(w, "forbidden", 403)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(g.ctx, cancel)
	defer stop()
	r = r.WithContext(ctx)
	switch {
	case strings.HasPrefix(r.URL.Path, "/_moe/localfiles/"):
		if !h.readableRoot(g.root) {
			http.NotFound(w, r)
			return
		}
		serveLocal(w, r, g.root, strings.TrimPrefix(r.URL.Path, "/_moe/localfiles/"))
	case r.URL.Path == "/_moe/document" && g.document != nil:
		if r.Method != "GET" && r.Method != "HEAD" && r.Method != "PUT" {
			http.Error(w, "method not allowed", 405)
			return
		}
		serveDocument(w, r, *g.document)
	case r.URL.Path == "/_moe/diagnostics.js":
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		if d := g.document; d != nil {
			info, _ := json.Marshal(map[string]any{"path": filepath.Join(d.Root, d.Name), "cwd": d.Root, "name": d.Name, "url": "/_moe/document", "writable": !binaryViewer(d.Handler)})
			fmt.Fprintf(w, "window[Symbol.for('moe.document.v1')]=%s;\n", info)
		}
		if p.service() {
			_, _ = io.WriteString(w, InjectedScript())
			return
		}
		_, _ = w.Write(frameDiagnosticsJS)
		_, _ = w.Write(frameSharedJS)
	case moeapi.IsClientPath(r.URL.Path):
		moeapi.ServeClient(w, r)
	case r.URL.Path == "/_moe/auth/me":
		user := p.call(false).Identity.User
		if h.username != "" {
			user.Username = h.username
		}
		respond(w, map[string]any{"user": user, "role": "owner"})
	case strings.HasPrefix(r.URL.Path, "/_moe/v1/"):
		call := p.call(false)
		call.App.ID = g.dataID
		if d := g.document; d != nil && r.URL.Path == "/_moe/v1/events" && r.Method == "GET" {
			events, stop := h.watches.subscribe(filepath.Join(d.Root, d.Name))
			defer stop()
			call.DocumentEvents = events
		}
		h.api.ServeMoe(w, r, call)
	case strings.HasPrefix(r.URL.Path, "/_moe/"):
		http.NotFound(w, r)
	case p.service():
		parent, _, _ := strings.Cut(ancestors, " ")
		serveService(w, r, p, parent)
	default:
		if p.File != "" {
			serveSingle(w, r, p)
			return
		}
		root, err := p.root()
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if file, ok := static.Lookup(root, r.URL.Path, p.SPA); ok {
			if !serveInstrumentedHTML(w, r, file, ancestors) {
				static.ServeFile(w, r, file)
			}
		} else {
			http.NotFound(w, r)
		}
	}
}

func commandError(w http.ResponseWriter, msg string, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	respond(w, map[string]string{"error": msg})
}

// Loopback CLI requests enter the very same service as the browser, so a
// successful KV commit reaches live subscribers without a cross-process bus.
func (h *hosts) command(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Origin") != "" || r.Header.Get("Authorization") != "Bearer "+h.secret {
		http.Error(w, "forbidden", 403)
		return
	}
	if r.Method == "POST" && r.URL.Path == "/api/lite/js" && h.states != nil {
		h.javascript(w, r)
		return
	}
	if r.Method == "POST" && r.URL.Path == "/api/lite/state/get" && h.states != nil {
		h.getState(w, r)
		return
	}
	if r.Method == "POST" && r.URL.Path == "/api/lite/state" && h.states != nil {
		h.setState(w, r)
		return
	}
	if r.Method == "POST" && r.URL.Path == "/api/lite/use" {
		h.useCommand(w, r)
		return
	}
	if r.Method == "POST" && r.URL.Path == "/api/lite/describe" {
		h.describe(w, r, true)
		return
	}
	if id, ok := strings.CutPrefix(r.URL.Path, "/api/lite/turn/"); ok && r.Method == "POST" && h.turn != nil {
		page, turn := h.turn(id)
		respond(w, map[string]string{"page": page, "turn": turn})
		return
	}
	if r.Method == "POST" && r.URL.Path == "/api/lite/context" {
		h.contextCommand(w, r)
		return
	}
	if r.Method == "POST" && (r.URL.Path == "/api/lite/resolve" || r.URL.Path == "/api/lite/migrate") {
		h.sourceCommand(w, r)
		return
	}
	if r.URL.Path == "/api/lite/show" && r.Method == "POST" {
		h.showCommand(w, r)
		return
	}
	if r.URL.Path == "/api/lite/hosts" && (r.Method == "POST" || r.Method == "DELETE") {
		var p project
		if !decode(w, r, &p) {
			return
		}
		remove := r.Method == "DELETE"
		if !remove {
			var err error
			p, err = h.register(p.Dir)
			if err != nil {
				commandError(w, err.Error(), 400)
				return
			}
		}
		var reused bool
		if !remove {
			h.mu.Lock()
			_, active := h.projects[p.Name]
			if !active {
				_, err := h.projectResource(p)
				reused = err == nil
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					h.mu.Unlock()
					commandError(w, err.Error(), 500)
					return
				}
			}
			h.mu.Unlock()
		}
		if err := h.update(p, remove); err != nil {
			commandError(w, err.Error(), 409)
			return
		}
		respond(w, struct {
			project
			Reused bool `json:"reused,omitempty"`
		}{p, reused})
		return
	}
	rest, ok := strings.CutPrefix(r.URL.EscapedPath(), "/api/v1/apps/")
	name, path, found := strings.Cut(rest, "/moe/")
	h.mu.Lock()
	p, exists := h.projects[name]
	var route dataRoute
	var routeErr error
	session, from := r.Header.Get("X-Moe-Session"), r.Header.Get("X-Moe-From")
	if exists && from != "" {
		// One explicit, read-only look at a referenced source. Never a binding.
		if r.Method != "GET" && r.Method != "HEAD" {
			routeErr = errors.New("--from 只能读取引用来源。需要写入时先用 moe use 选择数据空间")
		} else {
			route.data, routeErr = h.referencedData(session, p, from)
		}
	} else if exists {
		route, routeErr = h.route(session, p)
	}
	h.mu.Unlock()
	if routeErr != nil {
		commandError(w, routeErr.Error(), 400)
		return
	}
	if !ok || !found || !exists {
		commandError(w, "应用未登记，请先 moe host", 404)
		return
	}
	q := r.URL.Query()
	owner := fmt.Sprint(p.call(true).Identity.User.ID)
	if q.Get("user") == "@current" && !q.Has("user_id") {
		q.Del("user")
		q.Set("user_id", owner)
		r.URL.RawQuery = q.Encode()
	}
	if q.Has("user") || q.Has("user_id") && q.Get("user_id") != owner {
		http.Error(w, "Lite 仅支持用户 1", 400)
		return
	}
	plain, err := url.PathUnescape(path)
	if err != nil {
		http.Error(w, "invalid path", 400)
		return
	}
	r.URL.Path = "/_moe/v1/" + plain
	r.URL.RawPath = "/_moe/v1/" + path
	call := p.call(true)
	call.App.ID = route.data
	h.api.ServeMoe(w, r, call)
}
