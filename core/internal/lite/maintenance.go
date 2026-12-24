package lite

import (
	"database/sql"
	"errors"
	"log/slog"
	"path/filepath"
)

type maintenanceTarget struct {
	Name    string `json:"name"` // For display only.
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

// The registered app that displays a tab: an editor for files, else the app.
func toolName(t presentation) string {
	if t.Handler != "" {
		return t.Editor
	}
	return t.Name
}
func (h *hosts) tool(t presentation) (project, bool) {
	name := toolName(t)
	p, ok := h.projects[name]
	if !ok || t.Unavailable || t.Handler != "" && openKinds[p.Open] != t.Handler || t.ProjectID != "" && t.ProjectID != p.id() {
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
	t, err := h.target(target.Intent)
	if err != nil {
		return project{}, err
	}
	p, ok := h.tool(t)
	if !ok || p.id() != target.Project || referenceVersion(p, presentation{}) != target.Version {
		return project{}, errors.New("应用或打开方式已变化，请重新选择")
	}
	return p, nil
}
func (h *hosts) maintenanceInfo(p project) (maintenanceInfo, error) {
	info := maintenanceInfo{maintenanceTarget: maintenanceTarget{Name: p.label(), Project: p.id(), Version: referenceVersion(p, presentation{})}}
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
	if err = createWork(tx, id, "修改 "+p.label(), p.Dir, "development", "修改 "+p.label()); err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO maintenance(project,dir,scope) VALUES(?,?,?)`, p.id(), p.Dir, id)
	return err
}

// Work on single-file apps used to be titled with the registration ID.
func (h *hosts) nameMaintenance() {
	for _, p := range h.projects {
		if p.label() == p.Name {
			continue
		}
		for _, table := range []string{"workspaces", "workspace_sessions"} {
			if _, err := h.store.db.Exec(`UPDATE `+table+` SET title=? WHERE title=?`, "修改 "+p.label(), "修改 "+p.Name); err != nil {
				slog.Warn("更新维护对话标题失败", "app", p.Name, "err", err)
			}
		}
	}
}
