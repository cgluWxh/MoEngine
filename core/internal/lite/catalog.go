package lite

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// A single HTML file is the same resource whether it is edited or run. A
// multi-file project is identified by its registration; files inside it remain
// themselves. Names, equal directories and content never establish identity.
func (p project) locator() (kind, key string) {
	if p.File != "" {
		return "file", p.File
	}
	return "app", p.id()
}

func catalogEntry(tx *sql.Tx, kind, key string) (string, error) {
	if kind == "file" && !filepath.IsAbs(key) {
		return "", errors.New("资源缺少可信的文件位置")
	}
	if _, err := tx.Exec(`INSERT INTO node_resources(id,kind,locator) VALUES(?,?,?) ON CONFLICT(kind,locator) DO NOTHING`, "res_"+rand.Text(), kind, key); err != nil {
		return "", err
	}
	return resourceID(tx, kind, key)
}
func resourceID(q queryer, kind, key string) (string, error) {
	var id string
	err := q.QueryRow(`SELECT id FROM node_resources WHERE kind=? AND locator=?`, kind, key).Scan(&id)
	return id, err
}
func (h *hosts) projectResource(p project) (string, error) {
	kind, key := p.locator()
	return resourceID(h.store.db, kind, key)
}

// Reverse of locator. Several registrations never share one resource:
// bySource and Stable IDs already reject duplicates.
func (h *hosts) resourceProject(kind, key string) (project, bool) {
	for _, p := range h.projects {
		if k, v := p.locator(); k == kind && v == key {
			return p, true
		}
	}
	return project{}, false
}

func indexProjects(tx *sql.Tx, raw []byte) error {
	var projects map[string]project
	if err := json.Unmarshal(raw, &projects); err != nil {
		return err
	}
	for _, p := range projects {
		kind, key := p.locator()
		if _, err := catalogEntry(tx, kind, key); err != nil {
			return err
		}
	}
	return nil
}

// A moved registration keeps its description when the original source is gone.
// If both sources still exist they are two different things.
func moveResource(tx *sql.Tx, old, next project) (string, error) {
	oldKind, oldKey := old.locator()
	kind, key := next.locator()
	if oldKind != kind || oldKey != key {
		if _, err := os.Stat(old.source()); errors.Is(err, os.ErrNotExist) {
			if _, err = resourceID(tx, kind, key); errors.Is(err, sql.ErrNoRows) {
				_, err = tx.Exec(`UPDATE node_resources SET kind=?,locator=? WHERE kind=? AND locator=?`, kind, key, oldKind, oldKey)
				if err != nil {
					return "", err
				}
			} else if err != nil {
				return "", err
			}
		}
	}
	return catalogEntry(tx, kind, key)
}
