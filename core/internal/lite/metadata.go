package lite

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
)

var validID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

type metadata struct {
	db   *sql.DB
	home string
}

func (m metadata) get(key string, dest any) {
	var raw string
	if m.db.QueryRow(`SELECT value FROM metadata WHERE owner=1 AND key=?`, key).Scan(&raw) == nil {
		_ = json.Unmarshal([]byte(raw), dest)
	}
}
func (m metadata) put(key string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if key == "projects" {
		tx, err := m.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err = indexProjects(tx, raw); err != nil {
			return err
		}
		if _, err = tx.Exec(`INSERT OR REPLACE INTO metadata VALUES(1,?,?)`, key, string(raw)); err != nil {
			return err
		}
		return tx.Commit()
	}
	_, err = m.db.Exec(`INSERT OR REPLACE INTO metadata VALUES(1,?,?)`, key, string(raw))
	return err
}
func (m metadata) directory(path string) (string, error) {
	if path == "~" || (len(path) > 1 && path[0] == '~' && os.IsPathSeparator(path[1])) {
		path = filepath.Join(m.home, strings.TrimPrefix(path, "~"))
	}
	if filepath.IsAbs(path) {
		if st, err := os.Stat(path); err == nil && st.IsDir() {
			return filepath.Clean(path), nil
		}
	}
	return "", errors.New("工作目录不存在，请选择已有目录")
}
func (m metadata) defaultDir() string {
	path := filepath.Join(m.home, ".moe", "scratch")
	m.get("directory", &path)
	return path
}
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 24<<20)).Decode(v) != nil {
		http.Error(w, "请求格式错误或超过 24 MiB", 400)
		return false
	}
	return true
}

type draft struct {
	// Intentions only. They take effect when the first message is accepted.
	Maintenance  *maintenanceTarget `json:"maintenance,omitempty"`
	About        string             `json:"about,omitempty"`
	DiscussionOf string             `json:"discussionOf,omitempty"`
	Rev          int                `json:"rev"`
	Text         string             `json:"text"`
	Quote        string             `json:"quote"`
	Cwd          string             `json:"cwd"`
	Agent        string             `json:"agent,omitempty"`
}

type directoryHistory struct {
	Recent []string `json:"recent"`
	Hidden []string `json:"hidden"`
}

func (m metadata) routes(mux *http.ServeMux, instance string) {
	var dirsMu sync.Mutex
	mux.HandleFunc("PUT /api/chat/recent-directory", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Path   string
			Remove bool
		}
		if !decode(w, r, &req) {
			return
		}
		path := req.Path
		if !req.Remove {
			var err error
			path, err = m.directory(path)
			if err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
		} else if !filepath.IsAbs(path) {
			http.Error(w, "无效目录", 400)
			return
		}
		dirsMu.Lock()
		defer dirsMu.Unlock()
		var h directoryHistory
		m.get("recentDirs", &h)
		match := func(p string) bool { return p == path }
		h.Recent = slices.DeleteFunc(h.Recent, match)
		h.Hidden = slices.DeleteFunc(h.Hidden, match)
		if req.Remove {
			h.Hidden = append([]string{path}, h.Hidden[:min(30, len(h.Hidden))]...)
		} else {
			h.Recent = append([]string{path}, h.Recent[:min(11, len(h.Recent))]...)
		}
		if err := m.put("recentDirs", h); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		respond(w, path)
	})
	mux.HandleFunc("GET /api/chat/paths", m.paths)
	mux.HandleFunc("GET /api/chat/dirs", func(w http.ResponseWriter, r *http.Request) {
		path, err := m.directory(r.URL.Query().Get("path"))
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		list, err := os.ReadDir(path)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		dirs := []string{}
		for _, d := range list {
			if d.IsDir() && !strings.HasPrefix(d.Name(), ".") {
				dirs = append(dirs, filepath.Join(path, d.Name()))
			}
		}
		// The browser may run on a different OS from Lite.
		result := map[string]any{"path": path, "parent": filepath.Dir(path), "dirs": dirs, "instance": instance}
		w.Header().Set("Cache-Control", "no-store")
		if drives := driveRoots(); len(drives) > 0 {
			result["drives"] = drives
		}
		respond(w, result)
	})
	mux.HandleFunc("POST /api/chat/dirs", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Path, Name, Instance string }
		if !decode(w, r, &req) {
			return
		}
		if instance == "" || req.Instance != instance {
			http.Error(w, "节点已切换，请重新选择目录", 409)
			return
		}
		if !filepath.IsAbs(req.Path) || !validNodeName(req.Name) {
			http.Error(w, "请输入单个文件夹名称", 400)
			return
		}
		real, err := filepath.EvalSymlinks(req.Path)
		if err != nil || real != req.Path {
			http.Error(w, "目录已变化或为符号链接，请使用实际路径", 409)
			return
		}
		root, err := os.OpenRoot(req.Path)
		if err != nil {
			http.Error(w, "无法打开当前目录", 403)
			return
		}
		defer root.Close()
		if err := root.Mkdir(req.Name, 0700); errors.Is(err, os.ErrExist) {
			http.Error(w, "已存在同名文件或文件夹", 409)
			return
		} else if err != nil {
			http.Error(w, "无法创建文件夹："+err.Error(), 403)
			return
		}
		respond(w, filepath.Join(req.Path, req.Name))
	})
	mux.HandleFunc("PUT /api/chat/directory", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Path string }
		if !decode(w, r, &req) {
			return
		}
		path, err := m.directory(req.Path)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		if err = m.put("directory", path); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		respond(w, path)
	})
	mux.HandleFunc("GET /api/chat/draft/{id}", func(w http.ResponseWriter, r *http.Request) {
		var d draft
		var raw string
		err := m.db.QueryRow(`SELECT rev,body FROM drafts WHERE owner=1 AND id=?`, r.PathValue("id")).Scan(&d.Rev, &raw)
		if err == nil {
			err = json.Unmarshal([]byte(raw), &d)
		}
		if err != nil && err != sql.ErrNoRows {
			http.Error(w, err.Error(), 500)
			return
		}
		respond(w, d)
	})
	mux.HandleFunc("PUT /api/chat/draft/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !validID.MatchString(id) {
			http.Error(w, "invalid id", 400)
			return
		}
		var d draft
		if !decode(w, r, &d) {
			return
		}
		prev := d.Rev
		d.Rev++
		raw, _ := json.Marshal(d)
		res, err := m.db.Exec(`INSERT INTO drafts VALUES(1,?,?,?) ON CONFLICT(owner,id) DO UPDATE SET rev=excluded.rev,body=excluded.body WHERE drafts.rev=?`, id, d.Rev, string(raw), prev)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		if n, _ := res.RowsAffected(); n == 0 {
			http.Error(w, "另一页面已更新草稿，请选择保留哪个版本。", 409)
			return
		}
		respond(w, d)
	})
}
