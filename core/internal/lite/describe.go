package lite

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type resourceFact struct {
	Maintenance      string `json:"maintenanceWorkspace,omitempty"`
	Usage            string `json:"usageId,omitempty"`
	WorkingDirectory string `json:"workingDirectory,omitempty"`
	Data             string `json:"dataId,omitempty"`
	Work             string `json:"work,omitempty"`
	ID               string `json:"resourceId"`
	Kind             string `json:"kind"`
	Name             string `json:"name"`
	Path             string `json:"path,omitempty"`
	Available        bool   `json:"available"`
	Description      string `json:"description"`
	Revision         int64  `json:"revision"`
}

// Caller holds hosts.mu. The locator is a lookup key, not a file grant.
func (h *hosts) resourceFact(id string) (resourceFact, project, error) {
	f := resourceFact{ID: id}
	var key string
	err := h.store.db.QueryRow(`SELECT kind,locator,description,revision FROM node_resources WHERE id=?`, id).Scan(&f.Kind, &key, &f.Description, &f.Revision)
	if err != nil {
		return f, project{}, err
	}
	p, registered := h.resourceProject(f.Kind, key)
	if !registered && f.Kind == "file" {
		f.Name = filepath.Base(key)
		if root, name, ok := h.nodePath(key); ok {
			if file, e := openLocal(root, name); e == nil {
				file.Close()
				f.Available = true
				f.Path = key
			}
		}
	} else if registered {
		f.Kind = "app"
		f.Name = p.Name
		if p.File != "" {
			f.Name = filepath.Base(p.File)
		}
		path := p.source()
		if real, e := filepath.EvalSymlinks(path); e == nil && real == path {
			if info, e := os.Stat(path); e == nil && (p.File == "" && info.IsDir() || p.File != "" && info.Mode().IsRegular()) {
				f.Available = true
				f.Path = path
			}
		}
	}
	return f, p, nil
}

func (h *hosts) describeID(target, path string) (string, error) {
	ids := map[string]bool{}
	rows, err := h.store.db.Query(`SELECT id FROM node_resources WHERE id=? OR (kind='file' AND locator=?) OR id=(SELECT resource_id FROM workspace_resources WHERE id=?)`, target, path, target)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return "", err
		}
		ids[id] = true
	}
	if err = rows.Err(); err != nil {
		return "", err
	}
	rows.Close()
	for _, p := range h.projects {
		if p.Name == target || path != "" && (p.Dir == path && p.File == "" || p.File == path) {
			id, err := h.projectResource(p)
			if err != nil {
				return "", err
			}
			ids[id] = true
		}
	}
	var choices []string
	for id := range ids {
		choices = append(choices, id)
	}
	sort.Strings(choices)
	if len(choices) == 0 {
		return "", sql.ErrNoRows
	}
	if len(choices) > 1 {
		return "", fmt.Errorf("资源不唯一，请指定 ID: %s", strings.Join(choices, ", "))
	}
	return choices[0], nil
}

func (h *hosts) describe(w http.ResponseWriter, r *http.Request, local bool) {
	var q struct {
		Target, Path string
		Description  *string
		Revision     *int64
	}
	if !decode(w, r, &q) {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	id := q.Target
	var err error
	if local {
		id, err = h.describeID(q.Target, q.Path)
	}
	var f resourceFact
	var app project
	if err == nil {
		f, app, err = h.resourceFact(id)
	}
	if errors.Is(err, sql.ErrNoRows) {
		commandError(w, "未找到已登记资源", 404)
		return
	}
	if err != nil {
		commandError(w, err.Error(), 400)
		return
	}
	if local && f.Available {
		if f.Kind == "app" {
			info, e := h.maintenanceInfo(app)
			if e != nil {
				commandError(w, e.Error(), 500)
				return
			}
			if info.Preferred != "" {
				if f.Maintenance, e = memberScope(h.store.db, info.Preferred); e != nil {
					commandError(w, e.Error(), 500)
					return
				}
			}
		}
		t, e := h.scanResource(h.store.db.QueryRow(useSQL+`WHERE r.id=? ORDER BY i.seq DESC LIMIT 1`, q.Target))
		if e == nil {
			if t.ResourceID != id || !h.matches(t) {
				commandError(w, "来源已失效", 409)
				return
			}
			f.Usage = t.Resource
			f.WorkingDirectory = t.Root
			if t.Handler == "" {
				f.Data = t.dataID
			}
			if e = h.store.db.QueryRow(`SELECT title FROM workspaces WHERE id=?`, t.Scope).Scan(&f.Work); e != nil && !errors.Is(e, sql.ErrNoRows) {
				commandError(w, e.Error(), 500)
				return
			}
		} else if !errors.Is(e, sql.ErrNoRows) {
			commandError(w, e.Error(), 500)
			return
		}
	}
	if q.Description != nil {
		if !f.Available {
			commandError(w, "资源已失效，请重新选择", 409)
			return
		}
		if len(*q.Description) > 16384 {
			commandError(w, "说明不能超过 16384 UTF-8 字节", 400)
			return
		}
		if !local && q.Revision == nil || q.Revision != nil && *q.Revision != f.Revision {
			commandError(w, "说明已变更，请重新打开并核对后保存", 409)
			return
		}
		res, e := h.store.db.Exec(`UPDATE node_resources SET description=?,revision=revision+1 WHERE id=? AND revision=?`, *q.Description, id, f.Revision)
		if e != nil {
			commandError(w, e.Error(), 500)
			return
		}
		if n, e := res.RowsAffected(); e != nil || n != 1 {
			commandError(w, "说明已变更", 409)
			return
		}
		f.Revision++
		f.Description = *q.Description
	}
	if !local {
		f.Path = ""
	}
	respond(w, f)
}
