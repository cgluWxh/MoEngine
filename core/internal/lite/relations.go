package lite

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"
)

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// recordUse records how a resource is used. An empty scope is an independent
// file, never a shared workspace. It neither creates nor infers membership.
func (h *hosts) recordUse(tx *sql.Tx, scope, origin string, t presentation, refresh bool) (string, error) {
	kind, key := "file", filepath.Join(t.Root, t.Name)
	if t.Handler == "" {
		p, ok := h.projects[t.Name]
		if !ok || p.id() != t.project || scope == "" {
			return "", errors.New("应用未登记或缺少所属工作")
		}
		kind, key = p.locator()
		if t.dataID == "" {
			t.dataID = p.id()
		}
	}
	resource, err := catalogEntry(tx, kind, key)
	if err != nil {
		return "", err
	}
	var usage string
	if t.Handler != "" {
		// Picker and conversation roots can differ. The same file in one work is
		// one use, and keeps the directory grant it was first opened with.
		err = tx.QueryRow(`SELECT id FROM workspace_resources WHERE scope IS ? AND resource_id=? AND project=''`, nullable(scope), resource).Scan(&usage)
	} else {
		err = tx.QueryRow(`SELECT id FROM workspace_resources WHERE scope IS ? AND asset=?`, nullable(scope), t.AppID).Scan(&usage)
	}
	if errors.Is(err, sql.ErrNoRows) {
		if refresh {
			return "", errors.New("请先展示应用")
		}
		usage = rand.Text()
		_, err = tx.Exec(`INSERT INTO workspace_resources(id,resource_id,scope,asset,project,data_id,root,name,title) VALUES(?,?,?,?,?,?,?,?,?)`, usage, resource, nullable(scope), t.AppID, t.project, t.dataID, t.Root, t.Name, t.Title)
	} else if err == nil {
		if refresh {
			err = tx.QueryRow(`SELECT origin FROM presentation_intents WHERE usage=? ORDER BY seq DESC LIMIT 1`, usage).Scan(&origin)
		}
		if err == nil {
			_, err = tx.Exec(`UPDATE workspace_resources SET title=? WHERE id=?`, t.Title, usage)
		}
	}
	if err != nil {
		return "", err
	}
	_, err = tx.Exec(`INSERT INTO presentation_intents(id,usage,origin,opener,refresh,created) VALUES(?,?,?,?,?,?)`, t.ID, usage, origin, t.Editor, refresh, time.Now().UnixMilli())
	return usage, err
}

// The initiating page selects this use itself. Other devices should see the
// association, not an invitation to switch tabs.
func (h *hosts) markDirected(usage, intent string) {
	if h.directed == nil {
		h.directed = make(map[string]string)
	}
	h.directed[usage] = intent
}

const useSQL = `SELECT r.resource_id,i.id,r.asset,r.name,r.title,r.root,r.id,i.seq,i.refresh,r.project,COALESCE(r.scope,''),i.origin,i.created,r.data_id,i.opener FROM workspace_resources r JOIN presentation_intents i ON i.usage=r.id `

type scanner interface{ Scan(...any) error }

func (h *hosts) scanResource(row scanner) (presentation, error) {
	var t presentation
	err := row.Scan(&t.ResourceID, &t.ID, &t.AppID, &t.Name, &t.Title, &t.Root, &t.Resource, &t.Seq, &t.Refresh, &t.project, &t.Scope, &t.Origin, &t.LastShown, &t.dataID, &t.Editor)
	if err == nil && t.project == "" {
		// Resolve the default on reopen; the identity belongs to the file.
		t.Handler = fileHandler(t.Name)
		if t.Editor == "" {
			t.Editor = t.Handler
		} else if t.Handler != markdownEditor && !binaryViewer(t.Handler) || t.Handler == markdownEditor && t.Editor != markdownEditor && openKinds[h.projects[t.Editor].Open] != markdownEditor {
			t.Handler = textEditor // Markdown can also be opened as plain text.
		}
		t.FileKey = fileKey(t.Root, t.Name)
	}
	return t, err
}
func (h *hosts) matches(t presentation) bool {
	if t.Root != "" {
		root, err := filepath.EvalSymlinks(t.Root)
		if err != nil || root != t.Root || !h.readableRoot(root) {
			return false
		}
	}
	if t.Handler != "" {
		return true
	}
	p, ok := h.projects[t.Name]
	return ok && t.project == p.id() && dataSite(p, t.Root, t.dataID) == t.AppID
}

// A tab is addressed by a presentation or by the use it belongs to.
func (h *hosts) findTab(id string) (presentation, bool) {
	t, err := h.scanResource(h.store.db.QueryRow(useSQL+`WHERE i.id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		t, err = h.scanResource(h.store.db.QueryRow(useSQL+`WHERE r.id=? ORDER BY i.seq DESC LIMIT 1`, id))
	}
	return t, err == nil && h.matches(t)
}

// Resolve what the console calls a resource: a recorded use, or "app:<id>" for
// a registered app at its default directory and data.
func (h *hosts) target(resource string) (presentation, error) {
	if !strings.HasPrefix(resource, "app:") {
		if t, ok := h.findTab(resource); ok {
			return t, nil
		}
		return presentation{}, errors.New("资源已失效，请重新选择")
	}
	for _, p := range h.projects {
		if resource == "app:"+p.id() {
			return presentation{ID: rand.Text(), Root: p.Dir, Name: p.Name, Title: p.Title, AppID: p.id(), ProjectID: p.id(), project: p.id(), Standalone: true}, nil
		}
	}
	return presentation{}, errors.New("应用登记已变化，请重新选择")
}

func (h *hosts) latestUses(where string, args ...any) ([]presentation, error) {
	rows, err := h.store.db.Query(useSQL+`WHERE i.seq=(SELECT max(seq) FROM presentation_intents WHERE usage=r.id) AND `+where+` ORDER BY i.seq`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []presentation{}
	for rows.Next() {
		t, err := h.scanResource(rows)
		if err != nil {
			return nil, err
		}
		t.Unavailable = !h.matches(t)
		if t.Handler == "" && !t.Unavailable {
			t.ReferenceVersion = referenceVersion(h.projects[t.Name], t)
			t.ProjectID = t.project
			t.DefaultData = t.dataID == t.project
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Local callers only: these rows contain task roots.
func (h *hosts) sessionUses(session string) ([]presentation, error) {
	scope, err := memberScope(h.store.db, session)
	if errors.Is(err, errNotMember) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return h.latestUses(`r.scope=?`, scope)
}

// Tabs that can show the same thing: the use itself, or the app opened from
// the library at the default data this use is bound to.
func aliases(t presentation) []string {
	keys := []string{t.Resource}
	if t.DefaultData {
		keys = append(keys, "app:"+t.ProjectID)
	}
	return keys
}

// Everything a conversation may observe or operate without an invitation.
func (h *hosts) sessionAccess(session string) (map[string]presentation, error) {
	uses, err := h.sessionUses(session)
	if err != nil {
		return nil, err
	}
	out := map[string]presentation{}
	for _, t := range uses {
		if t.Unavailable {
			continue
		}
		for _, key := range aliases(t) {
			out[key] = t
		}
	}
	return out, nil
}

type libraryItem struct {
	presentation
	Path string             `json:"path,omitempty"`
	Tool *maintenanceTarget `json:"tool,omitempty"`
}

// The list answers "what is here". Related conversations, maintenance history
// and descriptions are read per resource when someone opens them.
func (h *hosts) library(w http.ResponseWriter, _ *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	items, err := h.latestUses(`1`)
	if err != nil {
		commandError(w, err.Error(), 500)
		return
	}
	pins := h.pins()
	latest := map[string]int64{}
	for i, t := range items {
		items[i].Directed = h.directed[t.Resource] == t.ID
		items[i].Favorite = pins[t.ResourceID]
		if t.ProjectID != "" {
			latest[t.ProjectID] = max(latest[t.ProjectID], t.LastShown)
			items[i].Title = h.projects[t.Name].Title
			items[i].Single = h.projects[t.Name].File != ""
		}
	}
	for _, p := range h.projects {
		id, err := h.projectResource(p)
		if err != nil {
			commandError(w, err.Error(), 500)
			return
		}
		key := "app:" + p.id()
		items = append(items, presentation{ReferenceVersion: referenceVersion(p, presentation{}), ResourceID: id, ID: key, Resource: key, Name: p.Name, Title: p.Title, AppID: p.id(), ProjectID: p.id(), Standalone: true, Open: p.Open, Single: p.File != "", Favorite: pins[id], LastShown: latest[p.id()]})
	}
	tools := map[string]*maintenanceTarget{}
	out := make([]libraryItem, 0, len(items))
	for _, t := range items {
		// The app's working directory may differ from its source location.
		var path string
		if !t.Unavailable {
			if t.Handler != "" {
				path = filepath.Join(t.Root, t.Name)
			} else {
				path = h.projects[t.Name].source()
			}
		}
		t.Root = ""
		row := libraryItem{presentation: t, Path: path}
		if name := toolName(t); name != "" {
			target, seen := tools[name]
			if !seen {
				if p, ok := h.tool(t); ok {
					target = &maintenanceTarget{Name: p.label(), Project: p.id(), Version: referenceVersion(p, presentation{})}
				}
				tools[name] = target
			}
			if target != nil && !t.Unavailable {
				tool := *target
				tool.Intent = t.ID
				row.Tool = &tool
			}
		}
		out = append(out, row)
	}
	respond(w, out)
}

// Details for the one resource a person is looking at.
func (h *hosts) resourceDetails(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	t, err := h.target(r.PathValue("id"))
	if err != nil {
		commandError(w, err.Error(), 409)
		return
	}
	query, args := `SELECT scope FROM workspace_resources WHERE resource_id=?`, []any{t.ResourceID}
	switch {
	case t.Standalone:
		if t.ResourceID, err = h.projectResource(h.projects[t.Name]); err != nil {
			commandError(w, err.Error(), 500)
			return
		}
		query, args = `SELECT scope FROM workspace_resources WHERE project=? AND data_id=?`, []any{t.project, t.project}
	case t.Handler == "":
		query, args = `SELECT ?`, []any{t.Scope}
	}
	rows, err := h.store.db.Query(`SELECT session FROM workspace_sessions WHERE workspace IN (`+query+`) UNION SELECT session FROM message_resources WHERE resource_id=?`, append(args, t.ResourceID)...)
	if err != nil {
		commandError(w, err.Error(), 500)
		return
	}
	defer rows.Close()
	var out struct {
		Related       []string         `json:"related"`
		DiscussionDir string           `json:"discussionDir,omitempty"`
		Tool          *maintenanceInfo `json:"tool,omitempty"`
	}
	out.Related = []string{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			commandError(w, err.Error(), 500)
			return
		}
		out.Related = append(out.Related, id)
	}
	if err = rows.Err(); err != nil {
		commandError(w, err.Error(), 500)
		return
	}
	rows.Close()
	if t.Handler != "" && t.Scope == "" {
		out.DiscussionDir = h.discussionDir(t.Root)
	}
	if p, ok := h.tool(t); ok {
		info, err := h.maintenanceInfo(p)
		if err == nil {
			err = h.store.db.QueryRow(`SELECT count(DISTINCT COALESCE(scope,id))>1 FROM workspace_resources r WHERE project=? OR EXISTS(SELECT 1 FROM presentation_intents WHERE usage=r.id AND opener=?)`, p.id(), p.Name).Scan(&info.Shared)
		}
		if err != nil {
			commandError(w, err.Error(), 500)
			return
		}
		info.Intent = t.ID
		if t.Standalone {
			info.Intent = r.PathValue("id")
		}
		out.Tool = &info
	}
	respond(w, out)
}

func (h *hosts) version() uint64 {
	if h == nil {
		return 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.revision
}

func (h *hosts) workspaceInfo(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	scope := r.PathValue("scope")
	if r.Method == "PATCH" {
		var q struct{ Title string }
		if !decode(w, r, &q) {
			return
		}
		title := strings.TrimSpace(q.Title)
		if title == "" || len(title) > 256 {
			commandError(w, "请输入工作区名称", 400)
			return
		}
		res, err := h.store.db.Exec(`UPDATE workspaces SET title=? WHERE id=?`, title, scope)
		if err != nil {
			commandError(w, err.Error(), 500)
			return
		}
		if n, _ := res.RowsAffected(); n == 0 {
			commandError(w, "工作区不可用", 404)
			return
		}
		h.revision++
		w.WriteHeader(204)
		return
	}
	var title, cwd string
	err := h.store.db.QueryRow(`SELECT title,cwd FROM workspaces WHERE id=?`, scope).Scan(&title, &cwd)
	if errors.Is(err, sql.ErrNoRows) {
		commandError(w, "工作区不可用", 404)
		return
	}
	if err != nil {
		commandError(w, err.Error(), 500)
		return
	}
	respond(w, map[string]string{"scope": scope, "title": title, "cwd": cwd})
}

// Prepare a discussion about a resource. This only writes a draft: the work,
// membership and use are recorded when its first message is accepted.
func (h *hosts) discussionDraft(w http.ResponseWriter, r *http.Request) {
	var q struct {
		ID, Resource, Cwd string
		Selection         *struct {
			Text   string `json:"text"`
			Source string `json:"source"`
			Reply  string `json:"reply,omitempty"`
		}
	}
	if !decode(w, r, &q) {
		return
	}
	if !validID.MatchString(q.ID) {
		commandError(w, "无效的新会话", 400)
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	t, parent, err := h.discussionTarget(q.Resource)
	if err != nil {
		commandError(w, err.Error(), 409)
		return
	}
	d := draft{About: q.Resource, DiscussionOf: parent, Cwd: t.Root}
	if t.Handler == "" && d.Cwd == "" {
		d.Cwd = h.projects[t.Name].Dir
	}
	if t.Handler != "" && t.Scope == "" {
		d.Cwd = h.discussionDir(t.Root)
		if q.Cwd != "" {
			d.Cwd = q.Cwd
		}
	}
	if _, err = h.store.directory(d.Cwd); err != nil {
		commandError(w, "工作目录不可用", 409)
		return
	}
	source, text := "文档 · "+filepath.Base(t.Name), "Document: "+filepath.Join(t.Root, t.Name)
	if t.Handler == "" {
		p := h.projects[t.Name]
		source = "App context: " + p.Title
		if text, err = h.handoff(p, "discussion", d.Cwd); err != nil {
			commandError(w, err.Error(), 500)
			return
		}
	}
	if q.Selection != nil {
		raw, _ := json.Marshal(map[string]any{"quotes": []any{q.Selection}})
		d.Quote = string(raw)
	}
	tx, err := h.store.db.Begin()
	if err == nil {
		defer tx.Rollback()
		if err = saveDraftCard(tx, q.ID, d, source, text); err == nil {
			err = tx.Commit()
		}
	}
	if err != nil {
		commandError(w, err.Error(), 409)
		return
	}
	w.WriteHeader(204)
}

// Shared by the draft and its first send. A use inside a work continues beside
// that work's first conversation; an independent resource starts new work.
func (h *hosts) discussionTarget(resource string) (t presentation, parent string, err error) {
	if t, err = h.target(resource); err != nil {
		return
	}
	if t.Handler != "" {
		f, e := openLocal(t.Root, t.Name)
		if e != nil {
			return t, "", errors.New("文档不可用")
		}
		f.Close()
	} else if !h.matches(t) {
		return t, "", errors.New("该应用没有可用于讨论的工作目录")
	}
	if t.Scope != "" {
		err = h.store.db.QueryRow(`SELECT session FROM workspace_sessions WHERE workspace=? ORDER BY created,rowid LIMIT 1`, t.Scope).Scan(&parent)
		if err != nil {
			err = fmt.Errorf("原工作不可用: %w", err)
		}
	}
	return
}
