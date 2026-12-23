package lite

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
)

type maintenanceTarget struct {
	Name    string `json:"name"`
	Project string `json:"project"`
	Version string `json:"version"`
	Intent  string `json:"intent"`
}
type maintenanceInfo struct {
	maintenanceTarget
	Sessions  []string `json:"sessions,omitempty"`
	Preferred string   `json:"preferred,omitempty"`
	Shared    bool     `json:"shared,omitempty"`
}

func (h *hosts) tool(t presentation) (project, bool) {
	name := t.Name
	if t.Handler != "" {
		if t.Editor == "" {
			return project{}, false
		}
		name = t.Editor
	}
	p, ok := h.projects[name]
	if !ok || t.Unavailable || t.Handler != "" && p.Open != "text" || t.ProjectID != "" && t.ProjectID != p.id() {
		return project{}, false
	}
	clean, err := filepath.EvalSymlinks(p.Dir)
	if err != nil || clean != p.Dir {
		return project{}, false
	}
	if !h.readableRoot(clean) && clean != filepath.Join(h.store.home, ".moe", "preinstalled", p.Name) {
		return project{}, false
	}
	return p, true
}
func (h *hosts) resolveTool(target maintenanceTarget) (project, error) {
	var t presentation
	if strings.HasPrefix(target.Intent, "app:") {
		for _, p := range h.projects {
			if target.Intent == "app:"+p.id() {
				t.Name = p.Name
				break
			}
		}
	} else {
		var ok bool
		t, ok = h.findTab(target.Intent)
		if !ok {
			return project{}, errors.New("原标签已失效")
		}
	}
	p, ok := h.tool(t)
	if !ok || p.id() != target.Project || referenceVersion(p, presentation{}) != target.Version {
		return project{}, errors.New("应用或打开方式已变化，请重新选择")
	}
	return p, nil
}
func (h *hosts) maintenanceInfo(p project) (maintenanceInfo, error) {
	info := maintenanceInfo{maintenanceTarget: maintenanceTarget{Name: p.Name, Project: p.id(), Version: referenceVersion(p, presentation{})}}
	flags := map[string]string{}
	h.store.get("flags", &flags)
	rows, err := h.store.db.Query(`SELECT s.session FROM maintenance m JOIN workspace_sessions s ON s.workspace=m.scope WHERE m.project=? AND m.dir=? AND s.cwd=m.dir ORDER BY m.rowid DESC,s.created DESC`, p.id(), p.Dir)
	if err != nil {
		return info, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return info, err
		}
		info.Sessions = append(info.Sessions, id)
		if info.Preferred == "" && flags[id] != "archive" {
			info.Preferred = id
		}
	}
	return info, rows.Err()
}

// hosts.mu serializes registration and first-send admission; recheck inside the write transaction.
func startMaintenance(tx *sql.Tx, p project, id string) error {
	var active bool
	err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM maintenance m JOIN workspace_sessions s ON s.workspace=m.scope WHERE m.project=? AND m.dir=? AND s.cwd=m.dir AND NOT EXISTS(SELECT 1 FROM metadata,json_each(metadata.value) f WHERE owner=1 AND metadata.key='flags' AND f.key=s.session AND f.value='archive'))`, p.id(), p.Dir).Scan(&active)
	if err != nil {
		return err
	}
	if active {
		return errors.New("已有维护对话，请重新打开修改应用入口")
	}
	if _, err = tx.Exec(`INSERT INTO workspaces(id,origin,title,cwd) VALUES(?,?,?,?)`, id, id, "修改 "+p.Name, p.Dir); err != nil {
		return err
	}
	if _, err = tx.Exec(`INSERT INTO workspace_sessions VALUES(?,?,?,?,?,unixepoch()*1000)`, id, id, "development", p.Dir, "修改 "+p.Name); err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO maintenance(project,dir,scope) VALUES(?,?,?)`, p.id(), p.Dir, id)
	return err
}
