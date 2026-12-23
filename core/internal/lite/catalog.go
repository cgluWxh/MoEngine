package lite

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
)

const catalogSchema = `
CREATE TABLE IF NOT EXISTS maintenance(project TEXT NOT NULL,dir TEXT NOT NULL,scope TEXT PRIMARY KEY REFERENCES workspaces(id) ON DELETE CASCADE);
CREATE INDEX IF NOT EXISTS maintenance_project ON maintenance(project,dir);
CREATE TABLE IF NOT EXISTS message_resources(session TEXT NOT NULL,cid TEXT NOT NULL,resource_id TEXT NOT NULL,usage TEXT NOT NULL,facts TEXT NOT NULL,PRIMARY KEY(session,cid,resource_id,usage));
CREATE TABLE IF NOT EXISTS node_resources(id TEXT PRIMARY KEY,kind TEXT NOT NULL,locator TEXT NOT NULL,description TEXT NOT NULL DEFAULT '',revision INTEGER NOT NULL DEFAULT 0, UNIQUE(kind,locator));
CREATE TABLE IF NOT EXISTS resource_links(usage TEXT PRIMARY KEY, resource_id TEXT NOT NULL REFERENCES node_resources(id));
CREATE INDEX IF NOT EXISTS resource_links_by_id ON resource_links(resource_id);`

func catalogEntry(tx *sql.Tx, kind, key string) (string, error) {
	candidate := "res_" + rand.Text()
	if kind == "app" {
		candidate = "res_" + key
	}
	if _, err := tx.Exec(`INSERT INTO node_resources(id,kind,locator) VALUES(?,?,?) ON CONFLICT(kind,locator) DO NOTHING`, candidate, kind, key); err != nil {
		return "", err
	}
	var id string
	err := tx.QueryRow(`SELECT id FROM node_resources WHERE kind=? AND locator=?`, kind, key).Scan(&id)
	return id, err
}

// Derive identity from the stored grant, never a replacement opener or a new request's root.
func linkUsage(tx *sql.Tx, usage string) error {
	var root, name, key string
	var file bool
	if err := tx.QueryRow(`SELECT root,name,project,markdown FROM workspace_resources WHERE id=?`, usage).Scan(&root, &name, &key, &file); err != nil {
		return err
	}
	kind := "app"
	if file {
		if !filepath.IsAbs(root) || !filepath.IsLocal(name) {
			return nil
		}
		kind, key = "file", filepath.Join(root, name)
	}
	if key == "" {
		return nil
	}
	id, err := catalogEntry(tx, kind, key)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO resource_links(usage,resource_id) VALUES(?,?) ON CONFLICT(usage) DO NOTHING`, usage, id)
	return err
}

func indexProjects(tx *sql.Tx, raw []byte) error {
	var projects map[string]project
	if err := json.Unmarshal(raw, &projects); err != nil {
		return err
	}
	for _, p := range projects {
		if _, err := catalogEntry(tx, "app", p.id()); err != nil {
			return err
		}
	}
	return nil
}

func backfillCatalog(tx *sql.Tx) error {
	var raw string
	err := tx.QueryRow(`SELECT value FROM metadata WHERE owner=1 AND key='projects'`).Scan(&raw)
	if err == nil {
		if err = indexProjects(tx, []byte(raw)); err != nil {
			return err
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	rows, err := tx.Query(`SELECT id FROM workspace_resources WHERE NOT EXISTS(SELECT 1 FROM resource_links WHERE usage=id)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		if err = linkUsage(tx, id); err != nil {
			return err
		}
	}
	return nil
}
