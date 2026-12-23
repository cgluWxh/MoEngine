package lite

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"strings"
	"time"

	"moengine/core/internal/lite/claude"
)

type queryer interface{ QueryRow(string, ...any) *sql.Row }

var errNotMember = errors.New("此对话还没有纳入工作台，请先在工作台中向它发送一条消息")

// A draft, a pending fork or a discovered Claude session has no workspace.
// Callers must decide what that means; the session ID is never a substitute.
func memberScope(q queryer, session string) (string, error) {
	var scope string
	err := q.QueryRow(`SELECT workspace FROM workspace_sessions WHERE session=?`, session).Scan(&scope)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errNotMember
	}
	return scope, err
}

// How an accepted first message enters the workbench. The caller has already
// validated the directory, target and references under hosts.mu.
type joinRequest struct {
	Cwd, Title, Kind string
	Name             string        // Display name of this conversation, if any.
	Parent           string        // Existing conversation whose work this joins.
	ParentCwd        string        // Only used if the parent was not a member yet.
	Tool             *project      // Start this project's maintenance work.
	Use              *presentation // Independently opened resource being discussed.
}

func createWork(tx *sql.Tx, session, title, cwd, kind, name string) error {
	now := time.Now().UnixMilli()
	if _, err := tx.Exec(`INSERT INTO workspaces(id,title,cwd,created) VALUES(?,?,?,?)`, session, title, cwd, now); err != nil {
		return err
	}
	return addMember(tx, session, session, kind, cwd, name)
}
func addMember(tx *sql.Tx, scope, session, kind, cwd, name string) error {
	_, err := tx.Exec(`INSERT INTO workspace_sessions(session,workspace,kind,cwd,title,created) VALUES(?,?,?,?,?,?)`, session, scope, kind, cwd, name, time.Now().UnixMilli())
	return err
}

// The only place that turns a conversation into a formal member. It runs in the
// transaction that accepts the message, so a rejected send leaves nothing and a
// repeated one finds the existing membership. A crash after commit can lose the
// in-memory queue entry, but resending does not duplicate the relations.
func (h *hosts) admitSession(tx *sql.Tx, session string, j joinRequest) (scope string, created bool, err error) {
	scope, err = memberScope(tx, session)
	if err == nil {
		if j.Tool != nil {
			var same bool
			if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM maintenance WHERE scope=? AND project=? AND dir=?)`, scope, j.Tool.id(), j.Tool.Dir).Scan(&same); err != nil || !same {
				return "", false, errors.Join(errors.New("目标对话已存在"), err)
			}
		}
		if j.Parent != "" {
			if parent, e := memberScope(tx, j.Parent); e != nil || parent != scope {
				return "", false, errors.New("目标对话已存在，不能合并工作区")
			}
		}
		return scope, false, nil
	}
	if !errors.Is(err, errNotMember) {
		return "", false, err
	}
	if j.Tool != nil {
		return session, true, startMaintenance(tx, *j.Tool, session)
	}
	if j.Kind == "" {
		j.Kind = "general"
	}
	if j.Parent == "" {
		if err = createWork(tx, session, j.Title, j.Cwd, j.Kind, j.Name); err != nil {
			return "", false, err
		}
		scope = session
	} else {
		scope, err = memberScope(tx, j.Parent)
		if errors.Is(err, errNotMember) {
			// Continuing beside external history explicitly includes that history.
			scope, err = j.Parent, createWork(tx, j.Parent, j.Title, j.ParentCwd, "general", "")
		}
		if err == nil {
			err = addMember(tx, scope, session, j.Kind, j.Cwd, j.Name)
		}
		if err != nil {
			return "", false, err
		}
	}
	if j.Use != nil && j.Use.Handler != "" {
		// The file was already open independently. It now belongs to this work,
		// under the same use, so its open tab stays the same tab.
		res, err := tx.Exec(`UPDATE workspace_resources SET scope=? WHERE id=? AND scope IS NULL`, scope, j.Use.Resource)
		if err == nil {
			_, err = tx.Exec(`UPDATE presentation_intents SET origin=? WHERE usage=? AND origin=''`, session, j.Use.Resource)
		}
		if err != nil {
			return "", false, err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return "", false, errors.New("该文件已属于其他工作，请重新打开讨论")
		}
	} else if j.Use != nil {
		// The app at its default data becomes a recorded use of this work.
		j.Use.ID = rand.Text()
		if j.Use.Resource, err = h.recordUse(tx, scope, session, *j.Use, false); err != nil {
			return "", false, err
		}
		h.markDirected(j.Use.Resource, j.Use.ID)
	}
	return scope, true, nil
}

// Serialized cards precede the message body. Name new work after the body.
func workTitle(text string) string {
	if i := strings.LastIndex(text, "\n\n---\n\n"); i >= 0 {
		text = text[i+7:]
	}
	if title := claude.Short(strings.Join(strings.Fields(text), " "), 60); title != "" {
		return title
	}
	return "新工作"
}
