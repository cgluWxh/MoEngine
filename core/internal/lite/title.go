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
	// Serialize the eligibility check and metadata append with turn startup.
	c.mu.Lock()
	defer c.mu.Unlock()
	if run := c.sessions[id]; run != nil && run.ID != "" {
		http.Error(w, "生成中的对话不能重命名", 409)
		return
	}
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
	if err := s.Rename(title); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	c.listVersion++
	w.WriteHeader(http.StatusNoContent)
}
