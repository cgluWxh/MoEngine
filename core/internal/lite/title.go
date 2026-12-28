package lite

import (
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"
)

func (c *chat) rename(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var q struct{ Title string }
	if !decode(w, r, &q) {
		return
	}
	title := strings.TrimSpace(q.Title)
	if !validID.MatchString(id) || title == "" || utf8.RuneCountInString(title) > 200 || strings.IndexFunc(title, unicode.IsControl) >= 0 {
		http.Error(w, "请输入 1–200 个字符的单行标题", 400)
		return
	}
	// Some agents rename through a process of their own. Reserve the conversation
	// against turn startup without holding up every other one meanwhile.
	c.mu.Lock()
	if run := c.sessions[id]; run != nil && run.ID != "" || c.renaming[id] {
		c.mu.Unlock()
		http.Error(w, "生成中的对话不能重命名", 409)
		return
	}
	if c.renaming == nil {
		c.renaming = map[string]bool{}
	}
	c.renaming[id] = true
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.renaming, id)
		c.listVersion++
		c.mu.Unlock()
	}()
	var fork bool
	if err := c.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM pending_forks WHERE session=?) OR EXISTS(SELECT 1 FROM workspace_sessions WHERE session=? AND kind='fork')`, id, id).Scan(&fork); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	s := c.index.Find(id)
	if fork || s.Forked || !s.HasHistory || s.ID != id {
		http.Error(w, "分支或尚无历史的对话不能重命名", 409)
		return
	}
	if err := c.index.of(s).Rename(r.Context(), s, title); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
