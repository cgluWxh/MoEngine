package lite

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The first session UUID is also the stable view key before promotion. It is
// not an authority: membership, not the continued existence of that session,
// determines access. Documents can use their source UUID without a workspace.
const relationsSchema = catalogSchema + `
CREATE TABLE IF NOT EXISTS text_intents(id TEXT PRIMARY KEY);
CREATE TABLE IF NOT EXISTS pending_forks(session TEXT PRIMARY KEY,parent TEXT NOT NULL,boundary TEXT NOT NULL,history_end INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS workspaces(id TEXT PRIMARY KEY,origin TEXT NOT NULL,title TEXT NOT NULL,cwd TEXT NOT NULL,promoted INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS workspace_sessions(session TEXT PRIMARY KEY,workspace TEXT NOT NULL,kind TEXT NOT NULL,cwd TEXT NOT NULL,title TEXT NOT NULL,created INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS members ON workspace_sessions(workspace);
CREATE TABLE IF NOT EXISTS reuse_refs(scope TEXT NOT NULL,project TEXT NOT NULL,data_id TEXT NOT NULL,PRIMARY KEY(scope,project));
CREATE TABLE IF NOT EXISTS workspace_resources(id TEXT PRIMARY KEY,scope TEXT NOT NULL,asset TEXT NOT NULL,project TEXT NOT NULL,data_id TEXT NOT NULL,root TEXT NOT NULL,name TEXT NOT NULL,title TEXT NOT NULL,markdown INTEGER NOT NULL,source TEXT NOT NULL,legacy_closed INTEGER NOT NULL DEFAULT 0, UNIQUE(scope,asset));
CREATE TABLE IF NOT EXISTS presentation_intents(seq INTEGER PRIMARY KEY AUTOINCREMENT,id TEXT UNIQUE NOT NULL,resource TEXT NOT NULL,source TEXT NOT NULL,origin TEXT NOT NULL,refresh INTEGER NOT NULL,created INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS invites ON presentation_intents(resource,seq);
CREATE TABLE IF NOT EXISTS topic_bindings(resource TEXT NOT NULL,topic TEXT NOT NULL,session TEXT NOT NULL,PRIMARY KEY(resource,topic));
CREATE TABLE IF NOT EXISTS chat_attachments(cid TEXT PRIMARY KEY,session TEXT NOT NULL,path TEXT NOT NULL,size INTEGER NOT NULL,created INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS ask_receipts(cid TEXT PRIMARY KEY,session TEXT NOT NULL,created INTEGER NOT NULL);`

type queryer interface{ QueryRow(string, ...any) *sql.Row }

func scopeFor(q queryer, id string) string {
	var scope string
	if q.QueryRow(`SELECT workspace FROM workspace_sessions WHERE session=?`, id).Scan(&scope) == nil {
		return scope
	}
	return id
}
func ensureScope(tx *sql.Tx, session, title, cwd string) (string, error) {
	scope := scopeFor(tx, session)
	if _, err := tx.Exec(`INSERT OR IGNORE INTO workspaces(id,origin,title,cwd) VALUES(?,?,?,?)`, scope, session, title, cwd); err != nil {
		return "", err
	}
	_, err := tx.Exec(`INSERT OR IGNORE INTO workspace_sessions VALUES(?,?,?,?,?,?)`, session, scope, "general", cwd, "", time.Now().UnixMilli())
	return scope, err
}
func addMember(tx *sql.Tx, scope, id, kind, cwd, title string) error {
	if _, err := tx.Exec(`INSERT INTO workspace_sessions VALUES(?,?,?,?,?,?)`, id, scope, kind, cwd, title, time.Now().UnixMilli()); err != nil {
		return err
	}
	_, err := tx.Exec(`UPDATE workspaces SET promoted=1 WHERE id=?`, scope)
	return err
}

func recordShow(tx *sql.Tx, session, projectID string, t presentation, refresh bool) error {
	scope := scopeFor(tx, session)
	if !t.Markdown && t.Handler == "" {
		var err error
		scope, err = ensureScope(tx, session, t.Title, t.Root)
		if err != nil {
			return err
		}
	}
	// Picker and conversation roots can differ. Reuse the exact path either
	// way without changing the original file grant or crossing scopes.
	if t.Handler != "" {
		rows, e := tx.Query(`SELECT asset,root,name FROM workspace_resources WHERE scope=? AND markdown=1`, scope)
		if e != nil {
			return e
		}
		path := filepath.Join(t.Root, t.Name)
		for rows.Next() {
			var asset, root, name string
			if e = rows.Scan(&asset, &root, &name); e != nil {
				rows.Close()
				return e
			}
			if filepath.Join(root, name) == path {
				t.AppID = asset
				break
			}
		}
		rows.Close()
		if e = rows.Err(); e != nil {
			return e
		}
	}
	var resource, origin string
	err := tx.QueryRow(`SELECT r.id,i.origin FROM workspace_resources r JOIN presentation_intents i ON i.resource=r.id WHERE r.scope=? AND r.asset=? ORDER BY i.seq DESC LIMIT 1`, scope, t.AppID).Scan(&resource, &origin)
	if errors.Is(err, sql.ErrNoRows) {
		if refresh {
			return errors.New("请先展示应用")
		}
		resource = rand.Text()
		if t.dataID == "" {
			t.dataID = projectID
		}
		_, err = tx.Exec(`INSERT INTO workspace_resources VALUES(?,?,?,?,?,?,?,?,?,?,?)`, resource, scope, t.AppID, projectID, t.dataID, t.Root, t.Name, t.Title, t.Markdown || t.Handler != "", session, t.Closed)
	} else if err == nil {
		_, err = tx.Exec(`UPDATE workspace_resources SET legacy_closed=?,title=? WHERE id=?`, t.Closed, t.Title, resource)
	}
	if err != nil {
		return err
	}
	if err = linkUsage(tx, resource); err != nil {
		return err
	}
	if !refresh {
		origin = session
	}
	_, err = tx.Exec(`INSERT INTO presentation_intents(id,resource,source,origin,refresh,created) VALUES(?,?,?,?,?,?)`, t.ID, resource, session, origin, refresh, time.Now().UnixMilli())
	if err == nil && t.Handler == textEditor {
		_, err = tx.Exec(`INSERT INTO text_intents VALUES(?)`, t.ID)
	}
	return err
}

// Preserve the old JSON, including closed associations. Only mark migration
// complete in the same transaction as all recovered references.
func migrateRelations(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(relationsSchema); err != nil {
		return err
	}
	if err = backfillCatalog(tx); err != nil {
		return err
	}
	var marker int
	if err = tx.QueryRow(`SELECT 1 FROM metadata WHERE owner=1 AND key='relations-v1'`).Scan(&marker); err == nil {
		return tx.Commit()
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	read := func(key string, out any) error {
		var raw string
		err := tx.QueryRow(`SELECT value FROM metadata WHERE owner=1 AND key=?`, key).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return json.Unmarshal([]byte(raw), out)
	}
	var tabs map[string][]presentation
	var projects map[string]project
	if err = read("projects", &projects); err != nil {
		return err
	}
	if err = read("tabs", &tabs); err != nil {
		return err
	}
	if tabs == nil {
		var old map[string]presentation
		if err = read("panels", &old); err != nil {
			return err
		}
		tabs = map[string][]presentation{}
		for id, p := range old {
			tabs[id] = []presentation{p}
		}
	}
	for id, entries := range tabs {
		for _, t := range entries {
			projectID := ""
			if !t.Markdown {
				if p, ok := projects[t.Name]; ok && siteID(p, t.Root) == t.AppID {
					projectID = p.id()
				}
			}
			if err = recordShow(tx, id, projectID, t, false); err != nil {
				return err
			}
		}
	}
	if _, err = tx.Exec(`INSERT INTO metadata VALUES(1,'relations-v1','true')`); err != nil {
		return err
	}
	return tx.Commit()
}

const resourceSQL = `SELECT COALESCE((SELECT resource_id FROM resource_links WHERE usage=r.id),''),i.id,r.asset,r.name,r.title,r.markdown,r.root,r.id,i.seq,i.refresh,r.legacy_closed,r.project,r.scope,i.origin,i.created,r.data_id,EXISTS(SELECT 1 FROM text_intents te WHERE te.id=i.id) FROM workspace_resources r JOIN presentation_intents i ON i.resource=r.id `

type scanner interface{ Scan(...any) error }

func scanResource(row scanner) (presentation, error) {
	var t presentation
	var text bool
	err := row.Scan(&t.ResourceID, &t.ID, &t.AppID, &t.Name, &t.Title, &t.Markdown, &t.Root, &t.Resource, &t.Seq, &t.Refresh, &t.Closed, &t.project, &t.Scope, &t.Origin, &t.LastShown, &t.dataID, &text)
	// Resolve the default on reopen; the resource identity belongs to the file.
	if t.Markdown {
		t.Handler = fileHandler(t.Name)
		if text {
			t.Handler = textEditor
		}
		t.FileKey = fileKey(t.Root, t.Name)
		t.Markdown = t.Handler == markdownEditor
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
	if !ok || t.project != "" && t.project != p.id() {
		return false
	}
	return dataSite(p, t.Root, t.dataID) == t.AppID
}
func (h *hosts) findTab(id string) (presentation, bool) {
	t, err := scanResource(h.store.db.QueryRow(resourceSQL+`WHERE i.id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		// A device may reopen a migrated reference without changing other views.
		t, err = scanResource(h.store.db.QueryRow(resourceSQL+`WHERE r.id=? ORDER BY i.seq DESC LIMIT 1`, id))
		return t, err == nil && h.matches(t)
	}
	return t, err == nil && !t.Closed && h.matches(t)
}

// The console may list associations, but opening a frame still requires an
// explicit grant for its original project and directory.
func (h *hosts) library(w http.ResponseWriter, _ *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	items, err := h.resources("")
	if err != nil {
		commandError(w, err.Error(), 500)
		return
	}
	for i, t := range items {
		items[i].Directed = h.directed[t.Resource] == t.ID
		if t.Closed {
			items[i].ID = t.Resource
		}
	}
	for _, p := range h.projects {
		key := "app:" + p.id()
		global := "res_" + p.id()
		var source string
		if p.File != "" {
			if root, name, ok := h.nodePath(p.File); ok {
				source = fileKey(root, name)
			}
		}
		items = append(items, presentation{ReferenceVersion: referenceVersion(p, presentation{}), ResourceID: global, SourceKey: source, ID: key, Resource: key, Name: p.Name, Title: p.Title, AppID: p.id(), ProjectID: p.id(), Standalone: true})
	}
	var favorites map[string]bool
	h.store.get("favoriteApps", &favorites)
	latest := map[string]int64{}
	for i, t := range items {
		items[i].Favorite = favorites[t.ProjectID]
		if t.ProjectID != "" {
			latest[t.ProjectID] = max(latest[t.ProjectID], t.LastShown)
			if p, ok := h.projects[t.Name]; ok && !t.Unavailable {
				items[i].Title = p.Title
				items[i].Single = p.File != ""
			}
		}
	}
	discussions := map[string][]string{}
	rows, err := h.store.db.Query(`SELECT DISTINCT resource_id,session FROM message_resources`)
	if err != nil {
		commandError(w, err.Error(), 500)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id, session string
		if err = rows.Scan(&id, &session); err != nil {
			commandError(w, err.Error(), 500)
			return
		}
		discussions[id] = append(discussions[id], session)
	}
	if err = rows.Err(); err != nil {
		commandError(w, err.Error(), 500)
		return
	}
	for i, t := range items {
		if t.Standalone {
			items[i].LastShown = latest[t.ProjectID]
		}
	}
	type libraryItem struct {
		presentation
		Discussions []string         `json:"discussions,omitempty"`
		Tool        *maintenanceInfo `json:"tool,omitempty"`
	}
	out := make([]libraryItem, 0, len(items))
	tools := map[string]maintenanceInfo{}
	uses := map[string]map[string]bool{}
	for _, t := range items {
		if t.Standalone || t.Unavailable {
			continue
		}
		name := t.Name
		if t.Handler != "" {
			name = t.Editor
		}
		if name == "" {
			continue
		}
		if uses[name] == nil {
			uses[name] = map[string]bool{}
		}
		uses[name][t.Scope] = true
	}
	for _, t := range items {
		row := libraryItem{presentation: t, Discussions: discussions[t.ResourceID]}
		if p, ok := h.tool(t); ok {
			info, found := tools[p.Name]
			if !found {
				info, err = h.maintenanceInfo(p)
				if err != nil {
					commandError(w, err.Error(), 500)
					return
				}
				info.Shared = len(uses[p.Name]) > 1
				tools[p.Name] = info
			}
			info.Intent = t.ID
			row.Tool = &info
		}
		out = append(out, row)
	}
	respond(w, out)
}
func (h *hosts) resources(session string) ([]presentation, error) {
	items, err := h.localResources(session)
	for i := range items {
		if items[i].Handler != "" && items[i].Origin == "" && !items[i].Unavailable {
			items[i].DiscussionDir = h.discussionDir(items[i].Root)
		}
		items[i].Root = ""
	}
	return items, err
}

// Local CLI only. Browser catalogs must never expose task roots.
func (h *hosts) localResources(session string) ([]presentation, error) {
	scope := scopeFor(h.store.db, session)
	rows, err := h.store.db.Query(resourceSQL+`WHERE (?='' OR r.scope=?) AND i.seq=(SELECT max(seq) FROM presentation_intents WHERE resource=r.id) ORDER BY i.seq`, scope, scope)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []presentation{}
	for rows.Next() {
		t, err := scanResource(rows)
		if err != nil {
			return nil, err
		}
		t.Unavailable = !h.matches(t)
		if t.Handler == "" && !t.Unavailable {
			t.ReferenceVersion = referenceVersion(h.projects[t.Name], t)
			t.ProjectID = h.projects[t.Name].id()
			t.DefaultData = t.dataID == "" || t.dataID == t.ProjectID
		}
		t.project = ""
		out = append(out, t)
	}
	return out, rows.Err()
}
func (h *hosts) snapshot(session string) (presentation, []presentation, uint64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	tabs, _ := h.resources(session)
	var latest presentation
	for _, t := range tabs {
		if !t.Closed && !t.Unavailable {
			latest = t
		}
	}
	return latest, tabs, h.revision
}
func (h *hosts) version() uint64 {
	if h == nil {
		return 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.revision
}
func (h *hosts) workbench(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	id := r.PathValue("session")
	scope := scopeFor(h.store.db, id)
	tabs, err := h.resources(id)
	if err != nil {
		commandError(w, err.Error(), 500)
		return
	}
	var title, cwd string
	var promoted bool
	err = h.store.db.QueryRow(`SELECT title,cwd,promoted FROM workspaces WHERE id=?`, scope).Scan(&title, &cwd, &promoted)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		commandError(w, err.Error(), 500)
		return
	}
	for i, t := range tabs {
		if t.Closed {
			tabs[i].ID = t.Resource
		}
	}
	respond(w, map[string]any{"scope": scope, "title": title, "cwd": cwd, "promoted": promoted, "resources": tabs, "revision": h.revision})
}
func (h *hosts) member(w http.ResponseWriter, r *http.Request) {
	var q struct {
		ID, Title, Resource, Kind, Cwd string
		Selection                      *struct {
			Text   string `json:"text"`
			Source string `json:"source"`
			Reply  string `json:"reply,omitempty"`
		}
	}
	if !decode(w, r, &q) {
		return
	}
	session := r.PathValue("session")
	var taskDir string
	if session != "" {
		if !validID.MatchString(session) {
			commandError(w, "无效会话", 400)
			return
		}
		if h.workspace != nil && r.Method == "POST" && q.Resource == "" {
			taskDir = h.workspace(session)
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	db := h.store.db
	scope := scopeFor(db, session)
	var cwd, group, document string
	standalone := r.PathValue("name") != ""
	promote, picked := false, false
	if !standalone {
		err := db.QueryRow(`SELECT cwd,title FROM workspaces WHERE id=?`, scope).Scan(&cwd, &group)
		if err == sql.ErrNoRows && r.Method == "POST" && q.Kind == "discussion" {
			promote, cwd = true, taskDir
		} else if err != nil {
			commandError(w, "工作区不可用", 409)
			return
		}
	}
	if r.Method == "PATCH" {
		title := strings.TrimSpace(q.Title)
		if title == "" || len(title) > 256 {
			commandError(w, "请输入工作区名称", 400)
			return
		}
		if _, err := db.Exec(`UPDATE workspaces SET title=? WHERE id=?`, title, scope); err != nil {
			commandError(w, err.Error(), 500)
			return
		}
		h.revision++
		w.WriteHeader(204)
		return
	}
	if !validID.MatchString(q.ID) || q.ID == session || !(q.Kind == "discussion" || q.Kind == "reuse") {
		commandError(w, "无效的新会话", 400)
		return
	}
	var app project
	var reuse presentation
	var sourceData string
	if standalone {
		p, ok := h.projects[r.PathValue("name")]
		if !ok || q.Resource != "app:"+p.id() {
			commandError(w, "应用登记已变化", 409)
			return
		}
		app = p
		sourceData = p.id()
		cwd = p.Dir
		if q.Kind == "reuse" {
			cwd = q.Cwd
		}
		var err error
		reuse, err = h.presentation(cwd, p.Name)
		if err != nil {
			commandError(w, err.Error(), 400)
			return
		}
	} else if q.Resource != "" || q.Kind != "discussion" {
		t, err := scanResource(db.QueryRow(resourceSQL+`WHERE r.scope=? AND r.id=? ORDER BY seq DESC LIMIT 1`, scope, q.Resource))
		if err != nil || !h.matches(t) || (t.Handler != "" && q.Kind != "discussion") {
			commandError(w, "资源不可用或不支持该操作", 409)
			return
		}
		if t.Handler != "" {
			f, e := openLocal(t.Root, t.Name)
			if e != nil {
				commandError(w, "文档不可用", 409)
				return
			}
			f.Close()
			document = filepath.Join(t.Root, t.Name)
			picked = t.Origin == ""
		} else {
			app = h.projects[t.Name]
		}
		sourceData = t.dataID
		if q.Kind == "reuse" {
			cwd = q.Cwd
			if !h.readableRoot(cwd) || cwd == "" {
				commandError(w, "无效的工作目录", 400)
				return
			}

		} else if picked {
			cwd = h.discussionDir(t.Root)
			if q.Cwd != "" {
				cwd = q.Cwd
			}
		} else if t.Root != "" {
			cwd = t.Root
		}
	}
	if _, err := h.store.directory(cwd); err != nil {
		commandError(w, "工作目录不可用", 409)
		return
	}
	tx, err := db.Begin()
	if err == nil {
		defer tx.Rollback()
		if standalone || q.Kind == "reuse" {
			var count int
			err = tx.QueryRow(`SELECT count(*) FROM workspace_sessions WHERE session=?`, q.ID).Scan(&count)
			if err == nil && count != 0 {
				err = errors.New("目标已存在")
			}
			if err == nil && q.Kind == "reuse" {
				if sourceData == "" {
					sourceData = app.id()
				}
				if _, err = ensureScope(tx, q.ID, app.Title, cwd); err == nil {
					_, err = tx.Exec(`INSERT INTO reuse_refs VALUES(?,?,?)`, q.ID, app.id(), sourceData)
				}
			} else if err == nil {
				err = recordShow(tx, q.ID, reuse.project, reuse, false)
			}
			if err == nil && q.Kind != "reuse" {
				_, err = tx.Exec(`UPDATE workspace_sessions SET kind=?,title=? WHERE session=?`, q.Kind, q.Title, q.ID)
			}
		} else {
			if promote {
				group = filepath.Base(cwd)
				if picked {
					_, err = tx.Exec(`INSERT INTO workspaces(id,origin,title,cwd) VALUES(?,?,?,?)`, scope, q.ID, group, cwd)
				} else {
					scope, err = ensureScope(tx, session, group, cwd)
				}
			}
			if err == nil {
				err = addMember(tx, scope, q.ID, q.Kind, cwd, q.Title)
			}
		}
		if err == nil {
			switch {
			case app.Name != "":
				err = h.seedDraft(tx, app, q.ID, q.Kind, cwd)
			case document != "":
				d := draft{Cwd: cwd}
				if q.Selection != nil {
					raw, _ := json.Marshal(map[string]any{"quotes": []any{q.Selection}})
					d.Quote = string(raw)
				}
				err = saveDraftCard(tx, q.ID, d, "文档 · "+filepath.Base(document), "Document: "+document)
			default:
				err = saveDraftCard(tx, q.ID, draft{Cwd: cwd}, "工作区 · "+group, `Working directory: `+cwd+`. Use "$MOE_CLI" context to inspect workspace resources and live state.`)
			}
		}
		if err == nil {
			err = tx.Commit()
		}
	}
	if err != nil {
		commandError(w, err.Error(), 409)
		return
	}
	h.revision++
	w.WriteHeader(204)
}

// Compatibility for old console builds only. New clients never POST a view
// change: each device remembers its own hidden tabs.
func (h *hosts) legacyTab(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	db := h.store.db
	if r.Method == "DELETE" {
		res, err := db.Exec(`UPDATE workspace_resources SET legacy_closed=1 WHERE id=(SELECT resource FROM presentation_intents WHERE id=?)`, r.PathValue("id"))
		if err != nil {
			commandError(w, err.Error(), 500)
			return
		}
		if n, _ := res.RowsAffected(); n == 0 {
			http.NotFound(w, r)
			return
		}
	} else {
		session := r.PathValue("session")
		t, err := scanResource(db.QueryRow(resourceSQL+`WHERE scope=? AND asset=? ORDER BY seq DESC LIMIT 1`, scopeFor(db, session), r.PathValue("asset")))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if !h.matches(t) {
			commandError(w, "原应用不可用", 409)
			return
		}
		if t.Handler != "" {
			f, e := openLocal(t.Root, t.Name)
			if e != nil {
				commandError(w, "文档不可用", 409)
				return
			}
			f.Close()
		} else if _, e := os.Stat(h.projects[t.Name].Dir); e != nil {
			commandError(w, "应用不可用", 409)
			return
		}
		t.ID = rand.Text()
		t.Closed = false
		tx, e := db.Begin()
		if e == nil {
			defer tx.Rollback()
			e = recordShow(tx, session, t.project, t, true)
			if e == nil {
				e = tx.Commit()
			}
		}
		if e != nil {
			commandError(w, fmt.Sprint(e), 500)
			return
		}
	}
	h.revision++
	w.WriteHeader(204)
}
