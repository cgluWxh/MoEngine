package lite

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"moengine/core/internal/lite/agent"
)

// A shutdown between CLI persistence and cleanup must not replay --fork-session.
func (c *chat) reconcileForks() {
	rows, err := c.db.Query(`SELECT session,boundary FROM pending_forks`)
	if err != nil {
		return
	}
	var completed []string
	for rows.Next() {
		var id string
		var p agent.ForkPoint
		if rows.Scan(&id, &p.Boundary) == nil && c.materialized(id, p) {
			completed = append(completed, id)
		}
	}
	rows.Close()
	for _, id := range completed {
		_, _ = c.db.Exec(`DELETE FROM pending_forks WHERE session=?`, id)
	}
}

func (c *chat) materialized(id string, p agent.ForkPoint) bool {
	s := c.index.Find(id)
	return s.Path != "" && c.index.of(s).Materialized(s, p)
}

func (c *chat) pendingFork(id string) (*agent.ForkPoint, error) {
	var p agent.ForkPoint
	err := c.db.QueryRow(`SELECT parent,boundary,history_end FROM pending_forks WHERE session=?`, id).Scan(&p.Parent, &p.Boundary, &p.End)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (c *chat) forkSource(p *agent.ForkPoint) (agent.Session, error) {
	s := c.index.Find(p.Parent)
	point, err := c.index.of(s).LastTurn(s, p.End)
	if err != nil || point != *p {
		return s, errors.New("原始分叉点已不可用，不能改为继承最新历史")
	}
	return s, nil
}

func (c *chat) fork(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var q struct {
		Child string
		Rev   int
	}
	if !decode(w, r, &q) {
		return
	}
	if !validID.MatchString(id) || !validID.MatchString(q.Child) || id == q.Child || c.index.Find(q.Child).Path != "" {
		http.Error(w, "无效的分支会话", 400)
		return
	}
	// Snapshot the cut under the run lock. Never wait for an active turn or
	// copy its partial record, even if it finishes while scanning the file.
	c.mu.Lock()
	end := int64(-1)
	if run := c.sessions[id]; run != nil && run.ID != "" {
		end = run.Cut
	}
	point, err := c.pendingFork(id)
	s := c.index.Find(id)
	if err == nil && point == nil && end < 0 && s.Path != "" {
		end = c.index.of(s).Size(s)
	}
	c.mu.Unlock()
	if err == nil && point != nil {
		s, err = c.forkSource(point)
	} else if err == nil {
		if s.Path == "" {
			err = errors.New("还没有已完成的对话轮次，暂时不能分叉")
		} else {
			var p agent.ForkPoint
			p, err = c.index.of(s).LastTurn(s, end)
			point = &p
		}
	}
	if err != nil {
		http.Error(w, err.Error(), 409)
		return
	}
	if _, err = c.directory(s.Cwd); err != nil {
		http.Error(w, "工作目录不可用", 409)
		return
	}
	if err = c.createFork(id, q.Child, q.Rev, s.Cwd, *point); err != nil {
		http.Error(w, err.Error(), 409)
		return
	}
	c.mu.Lock()
	c.listVersion++
	c.mu.Unlock()
	c.hosts.mu.Lock()
	c.hosts.revision++
	c.hosts.mu.Unlock()
	w.WriteHeader(204)
}

func (c *chat) createFork(id, child string, rev int, cwd string, p agent.ForkPoint) error {
	tx, err := c.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// A fork of an unsent fork joins the same work as the conversation it came
	// from. Nothing joins until the first message is accepted.
	source := id
	if err = tx.QueryRow(`SELECT source FROM pending_forks WHERE session=?`, id).Scan(&source); err != nil && err != sql.ErrNoRows {
		return err
	}
	if _, err = tx.Exec(`INSERT INTO pending_forks(session,source,parent,boundary,history_end,created) VALUES(?,?,?,?,?,?)`, child, source, p.Parent, p.Boundary, p.End, time.Now().UnixMilli()); err != nil {
		return err
	}
	var d draft
	var raw string
	err = tx.QueryRow(`SELECT body FROM drafts WHERE owner=1 AND id=?`, id).Scan(&raw)
	if err == nil {
		err = json.Unmarshal([]byte(raw), &d)
	}
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	if d.Rev != rev {
		return errors.New("另一页面已更新草稿，请刷新后再分叉")
	}
	if strings.TrimSpace(d.Text) == "/fork" {
		d.Text = ""
	}
	d.Cwd = cwd
	if err = saveDraftCard(tx, id, d, "工作区 · 已创建分支", "A conversation was forked from here. Files and open resources are shared; subsequent messages are independent."); err != nil {
		return err
	}
	if err = saveDraftCard(tx, child, draft{Cwd: cwd}, "工作区 · 来自分支", `This is a fork. Files and open resources are shared, not subsequent messages. Use "$MOE_CLI" context for current state.`); err != nil {
		return err
	}
	return tx.Commit()
}

func saveDraftCard(tx *sql.Tx, id string, d draft, source, text string) error {
	var parts struct {
		Quotes []json.RawMessage `json:"quotes"`
	}
	if d.Quote != "" {
		if err := json.Unmarshal([]byte(d.Quote), &parts); err != nil {
			return err
		}
	}
	card, _ := json.Marshal(map[string]string{"source": source, "text": text})
	parts.Quotes = append(parts.Quotes, card)
	quote, _ := json.Marshal(parts)
	d.Quote = string(quote)
	d.Rev++
	body, _ := json.Marshal(d)
	if d.Rev == 1 {
		_, err := tx.Exec(`INSERT INTO drafts VALUES(1,?,1,?)`, id, string(body))
		return err
	}
	_, err := tx.Exec(`UPDATE drafts SET rev=?,body=? WHERE owner=1 AND id=?`, d.Rev, string(body), id)
	return err
}
