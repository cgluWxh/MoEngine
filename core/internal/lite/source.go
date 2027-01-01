package lite

import (
	"cmp"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

func (p project) source() string {
	if p.File != "" {
		return p.File
	}
	return p.Dir
}
func (h *hosts) bySource(path string) (project, bool) {
	if real, e := filepath.EvalSymlinks(path); e == nil {
		path = real
	}
	for _, p := range h.projects {
		if p.source() == path {
			return p, true
		}
	}
	return project{}, false
}

var titleRE = regexp.MustCompile(`(?is)<title(?:\s[^>]*)?>(.*?)</title\s*>`)

func single(path string) (project, error) {
	var p project
	real, e := filepath.EvalSymlinks(path)
	if e != nil {
		return p, e
	}
	if !filepath.IsAbs(real) || !strings.EqualFold(filepath.Ext(real), ".html") {
		return p, errors.New("需要 HTML 文件")
	}
	st, e := os.Stat(real)
	if e != nil || !st.Mode().IsRegular() {
		return p, errors.New("HTML 不可用")
	}
	f, e := os.Open(real)
	if e != nil {
		return p, e
	}
	defer f.Close()
	head, e := io.ReadAll(io.LimitReader(f, 128<<10))
	if e != nil {
		return p, e
	}
	p, e = newSingle(real)
	p.Title = cmp.Or(pageTitle(head), filepath.Base(real))
	return p, e
}

// An empty title means the page has none worth showing.
func pageTitle(head []byte) string {
	m := titleRE.FindSubmatch(head)
	if m == nil {
		return ""
	}
	title := strings.Join(strings.Fields(html.UnescapeString(string(m[1]))), " ")
	if len(title) > 512 {
		return ""
	}
	return title
}

func newSingle(path string) (project, error) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return project{}, err
	}
	var id [12]byte
	rand.Read(id[:])
	key := fmt.Sprintf("m-%x", id)
	return project{Name: key, Stable: key, Dir: filepath.Dir(real), File: real}, nil
}

//go:embed diagnostics.js
var frameDiagnosticsJS []byte

//go:embed shared.js
var frameSharedJS []byte

// Keep the doctype and line numbers intact. Direct visits, downloads and
// fetches must still return the original file, not the instrumented page.
var htmlPreamble = regexp.MustCompile(`(?is)^(?:\x{FEFF})?\s*(?:(?:<!--.*?-->|<!doctype[^>]*>|<html(?:\s[^>]*)?>|<head(?:\s[^>]*)?>)\s*)*`)

func serveInstrumentedHTML(w http.ResponseWriter, r *http.Request, path, ancestors string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	if r.Method != "GET" || r.Header.Get("Sec-Fetch-Dest") != "iframe" || (ext != ".html" && ext != ".htm") {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		http.NotFound(w, r)
		return true
	}
	defer f.Close()
	prefix, err := io.ReadAll(io.LimitReader(f, 32<<10))
	if err != nil {
		http.NotFound(w, r)
		return true
	}
	parent, _, _ := strings.Cut(ancestors, " ")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.Copy(w, instrument(prefix, f, parent))
	return true
}

func serveSingle(w http.ResponseWriter, r *http.Request, p project) {
	if (r.Method != "GET" && r.Method != "HEAD") || (r.URL.Path != "/" && r.URL.Path != "/index.html") {
		http.NotFound(w, r)
		return
	}
	real, e := filepath.EvalSymlinks(p.File)
	if e != nil || real != p.File {
		http.NotFound(w, r)
		return
	}
	if serveInstrumentedHTML(w, r, p.File, strings.TrimPrefix(w.Header().Get("Content-Security-Policy"), "frame-ancestors ")) {
		return
	}
	f, e := os.Open(p.File)
	if e != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	http.ServeContent(w, r, p.File, st.ModTime(), f)
}

// Caller holds h.mu. Only show implicitly registers a file.
func (h *hosts) showSource(path string) (string, error) {
	old, ok := h.bySource(path)
	if ok && old.File == "" {
		return old.Name, nil
	}
	if st, e := os.Stat(path); e == nil && st.IsDir() {
		return "", errors.New("This folder is not a registered app. Show a file in it, or register a folder that has moe.yaml with moe host.")
	}
	p, e := single(path)
	if e != nil {
		return "", e
	}
	if ok {
		p.Name = old.Name
		p.Stable = old.id()
		if p == old {
			return old.Name, nil
		}
	}
	next := maps.Clone(h.projects)
	next[p.Name] = p
	if e = h.store.put("projects", next); e != nil {
		return "", e
	}
	h.projects = next
	return p.Name, nil
}
func (h *hosts) sourceCommand(w http.ResponseWriter, r *http.Request) {
	var q struct{ Source, Destination string }
	if !decode(w, r, &q) {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	old, ok := h.bySource(q.Source)
	if !ok {
		commandError(w, "源应用未登记", 404)
		return
	}
	if r.URL.Path == "/api/lite/resolve" {
		respond(w, map[string]string{"name": old.Name})
		return
	}
	if err := h.migrateSource(old, q.Destination); err != nil {
		commandError(w, err.Error(), 409)
		return
	}
	respond(w, map[string]string{"message": fmt.Sprintf(`Moved: %s -> %s | Identity and data kept | Open: "$MOE_CLI" show %s`, q.Source, q.Destination, shellPath(q.Destination)+old.portFlag())})
}
func (h *hosts) migrateSource(old project, dst string) error {
	if _, ok := h.bySource(dst); ok {
		return errors.New("目标已登记")
	}
	var p project
	var err error
	if old.service() {
		p, err = serviceProject(dst, old.Port, strings.TrimSuffix(old.Title, fmt.Sprintf(" :%d", old.Port)))
	} else if strings.EqualFold(filepath.Ext(dst), ".html") {
		p, err = single(dst)
	} else {
		p, err = h.register(dst)
	}
	if err != nil {
		return err
	}
	if _, ok := h.projects[p.Name]; ok && old.Name != p.Name {
		return errors.New("目标名称已占用")
	}
	p.Stable = old.id()
	next := maps.Clone(h.projects)
	delete(next, old.Name)
	next[p.Name] = p
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	tx, err := h.store.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`INSERT OR REPLACE INTO metadata VALUES(1,'projects',?)`, string(raw)); err != nil {
		return err
	}
	resource, err := moveResource(tx, old, p)
	if err != nil {
		return err
	}
	rows, err := tx.Query(`SELECT id,root,data_id FROM workspace_resources WHERE project=?`, p.id())
	if err != nil {
		return err
	}
	sites := map[string]string{}
	for rows.Next() {
		var id, root, data string
		if err = rows.Scan(&id, &root, &data); err != nil {
			rows.Close()
			return err
		}
		sites[id] = dataSite(p, root, data)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	for id, site := range sites {
		if _, err = tx.Exec(`UPDATE workspace_resources SET resource_id=?,name=?,title=?,asset=? WHERE id=?`, resource, p.Name, p.Title, site, id); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	h.projects = next
	h.revision++
	for k, g := range h.grants {
		if g.name == old.Name {
			g.cancel()
			delete(h.grants, k)
		}
	}
	return nil
}
