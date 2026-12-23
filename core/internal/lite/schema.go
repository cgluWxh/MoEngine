package lite

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
)

// lite.db is versioned with PRAGMA user_version. Databases from before the
// version was introduced report 0 but are not empty; they need an explicit
// offline conversion and are never upgraded, cleared or backfilled here.
const schemaVersion = 1

// Identities, each with a single owner:
//   - node_resources: a file or multi-file app on this node, and its description.
//   - workspace_resources: one use of a resource. Empty project = viewing the
//     file itself; NULL scope = opened independently of any conversation.
//   - presentation_intents: one presentation of a use, and which opener it chose.
//   - workspace_sessions: conversations accepted by the workbench. Drafts, pending
//     forks and merely discovered Claude history are not members.
const schema = `
CREATE TABLE metadata(owner INTEGER NOT NULL,key TEXT NOT NULL,value TEXT NOT NULL,PRIMARY KEY(owner,key));
CREATE TABLE drafts(owner INTEGER NOT NULL,id TEXT NOT NULL,rev INTEGER NOT NULL,body TEXT NOT NULL,PRIMARY KEY(owner,id));
CREATE TABLE node_resources(id TEXT PRIMARY KEY,kind TEXT NOT NULL CHECK(kind IN ('file','app')),locator TEXT NOT NULL CHECK(locator<>''),description TEXT NOT NULL DEFAULT '',revision INTEGER NOT NULL DEFAULT 0,UNIQUE(kind,locator));
CREATE TABLE workspaces(id TEXT PRIMARY KEY,title TEXT NOT NULL,cwd TEXT NOT NULL,created INTEGER NOT NULL);
CREATE TABLE workspace_sessions(session TEXT PRIMARY KEY,workspace TEXT NOT NULL REFERENCES workspaces(id),kind TEXT NOT NULL,cwd TEXT NOT NULL,title TEXT NOT NULL,created INTEGER NOT NULL);
CREATE INDEX members ON workspace_sessions(workspace);
CREATE TABLE maintenance(scope TEXT PRIMARY KEY REFERENCES workspaces(id),project TEXT NOT NULL,dir TEXT NOT NULL);
CREATE INDEX maintenance_project ON maintenance(project,dir);
CREATE TABLE workspace_resources(id TEXT PRIMARY KEY,resource_id TEXT NOT NULL REFERENCES node_resources(id),scope TEXT REFERENCES workspaces(id),asset TEXT NOT NULL,project TEXT NOT NULL,data_id TEXT NOT NULL,root TEXT NOT NULL,name TEXT NOT NULL,title TEXT NOT NULL,UNIQUE(scope,asset));
CREATE UNIQUE INDEX independent_uses ON workspace_resources(asset) WHERE scope IS NULL;
CREATE INDEX resource_uses ON workspace_resources(resource_id);
CREATE TABLE presentation_intents(seq INTEGER PRIMARY KEY AUTOINCREMENT,id TEXT UNIQUE NOT NULL,usage TEXT NOT NULL REFERENCES workspace_resources(id),origin TEXT NOT NULL,opener TEXT NOT NULL,refresh INTEGER NOT NULL,created INTEGER NOT NULL);
CREATE INDEX invites ON presentation_intents(usage,seq);
CREATE TABLE message_resources(session TEXT NOT NULL,cid TEXT NOT NULL,resource_id TEXT NOT NULL REFERENCES node_resources(id),usage TEXT NOT NULL,facts TEXT NOT NULL,PRIMARY KEY(session,cid,resource_id,usage));
CREATE INDEX resource_mentions ON message_resources(resource_id);
CREATE TABLE pending_forks(session TEXT PRIMARY KEY,source TEXT NOT NULL,parent TEXT NOT NULL,boundary TEXT NOT NULL,history_end INTEGER NOT NULL,created INTEGER NOT NULL);
CREATE TABLE topic_bindings(usage TEXT NOT NULL REFERENCES workspace_resources(id),topic TEXT NOT NULL,session TEXT NOT NULL,PRIMARY KEY(usage,topic));
CREATE TABLE chat_attachments(cid TEXT PRIMARY KEY,session TEXT NOT NULL,path TEXT NOT NULL,size INTEGER NOT NULL,created INTEGER NOT NULL);
CREATE TABLE ask_receipts(cid TEXT PRIMARY KEY,session TEXT NOT NULL,created INTEGER NOT NULL);`

func databaseURL(path, query string) string {
	return "file:" + (&url.URL{Path: filepath.ToSlash(path)}).EscapedPath() + "?" + query
}

// Decide what a file is before anything can write to it.
func databaseState(path string) (fresh bool, err error) {
	st, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) || err == nil && st.Size() == 0 {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	db, err := sql.Open("sqlite", databaseURL(path, "mode=ro"))
	if err != nil {
		return false, err
	}
	defer db.Close()
	var version, objects int
	if err = db.QueryRow(`PRAGMA user_version`).Scan(&version); err == nil {
		err = db.QueryRow(`SELECT count(*) FROM sqlite_master`).Scan(&objects)
	}
	if err != nil {
		return false, fmt.Errorf("无法读取工作台数据库 %s: %w", path, err)
	}
	if version == 0 && objects == 0 {
		return true, nil
	}
	if version != schemaVersion {
		return false, fmt.Errorf("工作台数据库 %s 的版本是 %d，此程序只支持版本 %d。文件未做任何修改。请继续使用原来的程序，或先另行转换后再启动", path, version, schemaVersion)
	}
	return false, nil
}

func openDB(path string) (*sql.DB, error) {
	fresh, err := databaseState(path)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	_ = f.Close()
	db, err := sql.Open("sqlite", databaseURL(path, "_pragma=foreign_keys(1)"))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if fresh {
		err = createSchema(db)
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func createSchema(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(schema); err != nil {
		return err
	}
	if _, err = tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, schemaVersion)); err != nil {
		return err
	}
	return tx.Commit()
}
