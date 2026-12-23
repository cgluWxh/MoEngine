package lite

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"moengine/core/internal/lite/claude"
)

type chat struct {
	states *stateRouter
	metadata
	notices     *notices
	hosts       *hosts
	ctx         context.Context
	index       *claude.Index
	mu          sync.Mutex
	sessions    map[string]*run
	seen        map[string]time.Time
	listVersion uint64
	wg          sync.WaitGroup
}
type run struct {
	Session  claude.Session  `json:"session"`
	ID       string          `json:"id"`
	Cut      int64           `json:"cut"`
	Live     claude.Progress `json:"live"`
	Queue    []claude.Prompt `json:"queue"`
	Error    string          `json:"error"`
	Stopping bool            `json:"stopping"`
	cancel   context.CancelFunc
	seq      uint64
}

func (c *chat) sessionDir(id string) string {
	c.mu.Lock()
	var cwd string
	if r := c.sessions[id]; r != nil {
		cwd = r.Session.Cwd
	}
	c.mu.Unlock()
	if cwd == "" {
		cwd = c.index.Find(id).Cwd
	}
	if cwd == "" {
		_ = c.db.QueryRow(`SELECT cwd FROM workspace_sessions WHERE session=?`, id).Scan(&cwd)
	}
	return cwd
}

func routes(ctx context.Context, mux *http.ServeMux, db *sql.DB, home string, gateway *hosts) func() {
	m := metadata{db, home}
	var instance string
	if gateway != nil {
		instance = gateway.fileInstance
	}
	m.routes(mux, instance)
	c := &chat{metadata: m, hosts: gateway, ctx: ctx, index: claude.NewIndex(m.home), sessions: map[string]*run{}, seen: map[string]time.Time{}}
	c.reconcileForks()
	c.states = newStateRouter()
	mux.HandleFunc("POST /api/chat/state/{id}", c.states.reply)
	mux.HandleFunc("POST /api/chat/revoke-invitation", c.states.revokeInvitation)
	c.notices = &notices{store: m, states: c.states}
	c.notices.routes(mux)
	if gateway != nil {
		gateway.states = c.states
		c.notices.bridge = gateway.bridge
		gateway.workspace = func(id string) string {
			if cwd := c.sessionDir(id); cwd != "" {
				return cwd
			}
			var raw string
			var d draft
			if c.db.QueryRow(`SELECT body FROM drafts WHERE owner=1 AND id=?`, id).Scan(&raw) == nil && json.Unmarshal([]byte(raw), &d) == nil && d.Cwd != "" {
				return d.Cwd
			}
			return m.defaultDir()
		}
		mux.HandleFunc("POST /api/lite/ask/{action}", c.ask)
		mux.HandleFunc("POST /api/chat/files/link", c.openLink)
	}
	mux.HandleFunc("GET /api/chat/sessions", c.list)
	mux.HandleFunc("PUT /api/chat/defaults", c.saveDefaults)
	mux.HandleFunc("GET /api/chat/history/{id}", c.history)
	mux.HandleFunc("GET /api/chat/tool/{id}/{call}", c.tool)
	mux.HandleFunc("GET /api/chat/download/{id}", c.download)
	mux.HandleFunc("GET /api/chat/events/{id}", c.events)
	mux.HandleFunc("POST /api/chat/upload/{id}", m.upload)
	mux.HandleFunc("POST /api/chat/send/{id}", c.send)
	mux.HandleFunc("POST /api/chat/fork/{id}", c.fork)
	mux.HandleFunc("PATCH /api/chat/title/{id}", c.rename)
	mux.HandleFunc("POST /api/chat/control/{id}", c.control)
	return c.wg.Wait
}

type summary struct {
	claude.Session
	Running     bool   `json:"running"`
	Failed      bool   `json:"failed"`
	Draft       bool   `json:"draft"`
	CanRename   bool   `json:"canRename,omitempty"`
	PendingFork bool   `json:"pendingFork,omitempty"`
	Pinned      bool   `json:"pinned"`
	Archived    bool   `json:"archived"`
	Scope       string `json:"scope,omitempty"`
	Group       string `json:"group,omitempty"`
	Kind        string `json:"kind,omitempty"`
	Resources   string `json:"resources,omitempty"`
}

type inference struct {
	Model  string `json:"model"`
	Effort string `json:"effort"`
}

type machineDefaults struct {
	inference
	AutoCompact int  `json:"autoCompact"` // Zero inherits Claude Code's settings.
	EnterSends  bool `json:"enterSends,omitempty"`
}

func (c *chat) defaults() machineDefaults {
	d := machineDefaults{inference: inference{"sonnet", "medium"}, AutoCompact: 400_000}
	c.get("inference", &d)
	return d
}

func validInference(model, effort string) bool {
	return slices.Contains([]string{"opus", "sonnet", "haiku"}, model) && slices.Contains([]string{"low", "medium", "high", "xhigh", "max"}, effort)
}

func (c *chat) saveDefaults(w http.ResponseWriter, r *http.Request) {
	d := c.defaults()
	if !decode(w, r, &d) {
		return
	}
	if !validInference(d.Model, d.Effort) || !slices.Contains([]int{0, 200_000, 400_000, 600_000, 1_000_000}, d.AutoCompact) {
		http.Error(w, "无效的模型、推理强度或压缩窗口", 400)
		return
	}
	if err := c.put("inference", d); err != nil {
		http.Error(w, "无法保存默认设置", 500)
		return
	}
	w.WriteHeader(204)
}

func (c *chat) list(w http.ResponseWriter, _ *http.Request) {
	byID := map[string]summary{}
	for _, s := range c.index.List() {
		if validID.MatchString(s.ID) {
			byID[s.ID] = summary{Session: s}
		}
	}
	c.mu.Lock()
	for id, r := range c.sessions {
		s := byID[id]
		if s.ID == "" {
			s.Session = r.Session
		}
		s.Running = r.ID != ""
		s.Failed = r.Error != ""
		s.At = max(s.At, r.Session.At)
		byID[id] = s
	}
	c.mu.Unlock()
	rows, err := c.db.Query(`SELECT id,body FROM drafts WHERE owner=1`)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	for rows.Next() {
		var id, raw string
		var d draft
		if rows.Scan(&id, &raw) != nil || json.Unmarshal([]byte(raw), &d) != nil || d.Text == "" && d.Quote == "" {
			continue
		}
		s := byID[id]
		if s.ID == "" {
			title := claude.Short(d.Text, 90)
			if title == "" {
				title = "引用草稿"
			}
			s.Session = claude.Session{ID: id, Cwd: d.Cwd, Title: title}
		}
		s.Draft = true
		byID[id] = s
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	rows, err = c.db.Query(`SELECT s.session,s.workspace,s.kind,s.cwd,s.title,s.created,EXISTS(SELECT 1 FROM pending_forks f WHERE f.session=s.session),CASE WHEN w.promoted THEN w.title ELSE '' END,coalesce(a.names,'') FROM workspace_sessions s JOIN workspaces w ON s.workspace=w.id LEFT JOIN (SELECT scope,group_concat(title || ' ' || name,' ') names FROM workspace_resources GROUP BY scope) a ON a.scope=w.id`)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	for rows.Next() {
		var id, scope, kind, cwd, title, group, names string
		var created int64
		var pending bool
		if err = rows.Scan(&id, &scope, &kind, &cwd, &title, &created, &pending, &group, &names); err != nil {
			rows.Close()
			http.Error(w, err.Error(), 500)
			return
		}
		s := byID[id]
		s.PendingFork = pending
		if pending {
			s.At = created
			if s.Title == "" || s.Title == "引用草稿" {
				s.Title = "新分支"
			}
		}
		s.Scope = scope
		s.Group = group
		s.Kind = kind
		s.Resources = names
		if s.ID == "" {
			s.Session = claude.Session{ID: id, Cwd: cwd, At: created, Title: title}
		}
		if title != "" && s.CustomTitle == "" {
			s.Title = title
		}
		byID[id] = s
	}
	rows.Close()
	if rows.Err() != nil {
		http.Error(w, rows.Err().Error(), 500)
		return
	}
	flags := map[string]string{}
	c.get("flags", &flags)
	items := []summary{}
	for id, s := range byID {
		s.CanRename = s.HasHistory && !s.Forked && !s.Running && !s.PendingFork && s.Kind != "fork"
		s.Pinned = flags[id] == "pin"
		s.Archived = flags[id] == "archive"
		items = append(items, s)
	}
	slices.SortFunc(items, func(a, b summary) int {
		if a.PendingFork != b.PendingFork {
			if a.PendingFork {
				return -1
			}
			return 1
		}
		if a.Pinned != b.Pinned {
			if a.Pinned {
				return -1
			}
			return 1
		}
		if a.At > b.At {
			return -1
		}
		if a.At < b.At {
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	var quota claude.Windows
	c.get("quota", &quota)
	var dirs directoryHistory
	c.get("recentDirs", &dirs)
	defaults := c.defaults()
	respond(w, map[string]any{"defaults": defaults, "items": items, "directory": c.defaultDir(), "home": c.home, "quota": quota, "dirs": dirs})
}
func (c *chat) tool(w http.ResponseWriter, r *http.Request) {
	id, call := r.PathValue("id"), r.PathValue("call")
	if !validID.MatchString(id) || len(call) > 256 {
		http.NotFound(w, r)
		return
	}
	s := c.index.Find(id)
	image := r.URL.Query().Has("image")
	end := int64(-1)
	if point, err := c.pendingFork(id); err != nil {
		http.NotFound(w, r)
		return
	} else if point != nil {
		s, err = c.forkSource(point)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		end = point.End
	}
	detail, err := claude.ReadToolAt(r.Context(), s.Path, call, image || r.URL.Query().Get("full") == "1", end)
	if err != nil {
		http.Error(w, "暂无工具记录，请稍后重试", 404)
		return
	}
	if image {
		if !detail.Image || c.hosts == nil {
			http.NotFound(w, r)
			return
		}
		c.hosts.serveReadImage(w, r, s.Cwd, detail.Path)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	respond(w, detail)
}

func (c *chat) history(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validID.MatchString(id) {
		http.Error(w, "invalid id", 400)
		return
	}
	end := int64(-1)
	if v := r.URL.Query().Get("before"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			http.Error(w, "invalid cursor", 400)
			return
		}
		end = n
	}
	c.mu.Lock()
	if run := c.sessions[id]; run != nil && run.ID != "" && (end < 0 || end > run.Cut) {
		end = run.Cut
	}
	c.mu.Unlock()
	s := c.index.Find(id)
	if s.Path == "" {
		_ = c.db.QueryRow(`SELECT cwd FROM workspace_sessions WHERE session=?`, id).Scan(&s.Cwd)
	}
	p := claude.Page{Items: []claude.Block{}}
	path := s.Path
	point, err := c.pendingFork(id)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	if point != nil {
		source, err := c.forkSource(point)
		if err != nil {
			http.Error(w, err.Error(), 409)
			return
		}
		path = source.Path
		if end < 0 || end > point.End {
			end = point.End
		}
	}
	if path != "" && end != 0 {
		p, err = claude.Read(path, end)
		if err != nil {
			http.Error(w, err.Error(), 409)
			return
		}
	}
	var win int
	c.get("window:"+p.Model, &win)
	var last *inference
	c.get("inference:"+id, &last)
	respond(w, map[string]any{"last": last, "page": p, "window": win, "session": s, "pendingFork": point != nil})
}
func (c *chat) send(w http.ResponseWriter, req *http.Request) {
	id := req.PathValue("id")
	var q struct {
		claude.Prompt
		States         []stateSnapshot
		References     []resourceTarget
		HasAttachments bool
		DiscussionOf   string
		Maintenance    *maintenanceTarget
		Invitation     *testInvitation
		Page, Cwd      string
	}
	if !decode(w, req, &q) {
		return
	}
	q.Prompt.Page = q.Page
	if len(q.References) == 0 && q.DiscussionOf == "" && q.Maintenance == nil && q.Invitation == nil {
		c.enqueue(w, id, q.Cwd, q.Prompt, func(p *claude.Prompt) error { return c.states.admit(id, q.States, p, nil) })
		return
	}
	if c.hosts == nil {
		commandError(w, "工作台不可用", 409)
		return
	}
	c.hosts.mu.Lock()
	defer c.hosts.mu.Unlock()
	var tool project
	if q.Maintenance != nil {
		var err error
		tool, err = c.hosts.resolveTool(*q.Maintenance)
		if err != nil || q.DiscussionOf != "" {
			commandError(w, "维护目标已变化，请重新选择", 409)
			return
		}
		q.Cwd = tool.Dir
		q.References = append(q.References, resourceTarget{ResourceID: "res_" + tool.id(), Version: q.Maintenance.Version})
	}
	if parent := q.DiscussionOf; parent != "" {
		if !validID.MatchString(parent) || parent == id {
			commandError(w, "原对话无效", 409)
			return
		}
		dir := c.sessionDir(parent)
		if dir == "" || dir != q.Cwd {
			commandError(w, "原工作目录已变化，请重新打开讨论", 409)
			return
		}
	}
	body := q.Text
	if body == "" && len(q.References) > 0 {
		q.Text = "Resources"
	}
	c.enqueue(w, id, q.Cwd, q.Prompt, func(p *claude.Prompt) error {
		if q.Invitation != nil {
			a, err := c.hosts.invite(id, q.Page, q.Invitation, q.Maintenance, false)
			if err != nil {
				return err
			}
			q.States = append(q.States, a)
		}
		refs, err := c.hosts.freezeReferences(q.References)
		if err != nil {
			return err
		}
		if len(refs) > 0 {
			p.Text = referenceBlocks(refs)
			if !q.HasAttachments {
				p.Text += "\n\n---"
			}
			if body != "" {
				p.Text += "\n\n" + body
			}
		}
		return c.states.admit(id, q.States, p, func(_ *claude.Prompt) error {
			tx, err := c.db.Begin()
			if err != nil {
				return err
			}
			defer tx.Rollback()
			if parent := q.DiscussionOf; parent != "" {
				if c.index.Find(id).Path != "" || c.sessions[id] != nil {
					return errors.New("目标对话已存在，不能合并工作区")
				}
				scope, e := ensureScope(tx, parent, filepath.Base(q.Cwd), q.Cwd)
				if e != nil {
					return e
				}
				if e = addMember(tx, scope, id, "discussion", q.Cwd, ""); e != nil {
					return e
				}
			}
			if q.Maintenance != nil {
				if c.index.Find(id).Path != "" || c.sessions[id] != nil {
					return errors.New("目标对话已存在")
				}
				if err = startMaintenance(tx, tool, id); err != nil {
					return err
				}
			}
			if err = storeReferences(tx, id, p.CID, refs); err != nil {
				return err
			}
			if err = tx.Commit(); err == nil && (q.DiscussionOf != "" || q.Maintenance != nil) {
				c.hosts.revision++
			}
			return err
		})
	})
}
func (c *chat) enqueue(w http.ResponseWriter, id, cwd string, p claude.Prompt, commit func(*claude.Prompt) error) {
	if p.Page != "" && !validID.MatchString(p.Page) || !validID.MatchString(id) || !validID.MatchString(p.CID) || strings.TrimSpace(p.Text) == "" && len(p.Images) == 0 || !validInference(p.Model, p.Effort) {
		http.Error(w, "请检查消息、模型和强度", 400)
		return
	}
	for _, im := range p.Images {
		kind, data, ok := strings.Cut(im, ";base64,")
		if !ok || !strings.HasPrefix(kind, "data:") || !claude.ImageType(strings.TrimPrefix(kind, "data:")) {
			http.Error(w, "不支持的图片", 400)
			return
		}
		if _, err := base64.StdEncoding.DecodeString(data); err != nil {
			http.Error(w, "图片无效", 400)
			return
		}
	}
	s := c.index.Find(id)
	if s.Path == "" {
		s.Cwd = cwd
		var memberDir string
		if c.db.QueryRow(`SELECT cwd FROM workspace_sessions WHERE session=?`, id).Scan(&memberDir) == nil && memberDir != "" {
			s.Cwd = memberDir
		}
		s.Title = claude.Short(p.Text, 110)
		if s.Title == "" {
			s.Title = "图片"
		}
	}
	dir, err := c.directory(s.Cwd)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	s.Cwd = dir
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ctx.Err() != nil {
		http.Error(w, "正在退出", 503)
		return
	}
	key := id + ":" + p.CID
	if _, ok := c.seen[key]; ok {
		w.WriteHeader(204)
		return
	}
	for k, t := range c.seen {
		if time.Since(t) > 24*time.Hour {
			delete(c.seen, k)
		}
	}
	if point, err := c.pendingFork(id); err != nil {
		http.Error(w, err.Error(), 500)
		return
	} else if point != nil {
		if _, err = c.forkSource(point); err != nil {
			http.Error(w, err.Error(), 409)
			return
		}
	}
	// Capture the user text before state and application context are prepended.
	first := p.Text
	if commit != nil {
		if err := commit(&p); err != nil {
			commandError(w, err.Error(), 409)
			return
		}
	}
	c.seen[key] = time.Now()
	r := c.sessions[id]
	if r == nil {
		if s.Path == "" {
			if strings.TrimSpace(first) == "" {
				first = "图片"
			}
			_ = c.put("notice-title:"+id, projectTitle(dir, first))
		}
		r = &run{}
		c.sessions[id] = r
	}
	if r.ID != "" || len(r.Queue) > 0 {
		r.Queue = append(r.Queue, p)
		r.seq++
	} else {
		r.Session = s
		c.start(r, p)
	}
	w.WriteHeader(204)
}

// start is called under mu; only the previous worker may hand off to a queued turn.
func (c *chat) start(r *run, p claude.Prompt) {
	s := r.Session
	c.states.activate(p.Controls)
	p.AutoCompact = c.defaults().AutoCompact
	_ = c.put("inference:"+s.ID, inference{p.Model, p.Effort})
	s.At = time.Now().UnixMilli()
	r.Cut = 0
	if found := c.index.Find(s.ID); found.Path != "" {
		s.Path = found.Path
		if st, err := os.Stat(s.Path); err == nil {
			r.Cut = st.Size()
		}
	}
	point, forkErr := c.pendingFork(s.ID)
	if point != nil {
		p.Fork = point
		r.Cut = point.End
	}
	ctx, cancel := context.WithCancel(c.ctx)
	r.cancel = cancel
	r.Session = s
	r.ID = p.CID
	r.Live = p.Initial()
	r.Error = ""
	r.Stopping = false
	r.seq++
	c.listVersion++
	c.wg.Go(func() {
		defer cancel()
		err := forkErr
		if err == nil {
			err = claude.Run(ctx, s, p, func(progress claude.Progress) {
				c.mu.Lock()
				r.Live = progress
				r.seq++
				c.mu.Unlock()
			}, func(q claude.Windows) {
				_ = c.put("quota", q)
				c.mu.Lock()
				c.listVersion++
				c.mu.Unlock()
			}, func(m string, n int) { _ = c.put("window:"+m, n) })
		}
		materialized := point != nil && point.Materialized(c.index.Find(s.ID).Path)
		c.mu.Lock()
		defer c.mu.Unlock()
		r.ID = ""
		r.cancel = nil
		r.seq++
		c.listVersion++
		if r.Stopping {
			r.Error = "已停止"
		} else if err != nil {
			r.Error = err.Error()
		}
		stopped := r.Stopping || ctx.Err() != nil
		r.Stopping = false
		// Keep in-memory output if the CLI failed before writing any transcript.
		f := c.index.Find(s.ID)
		if point != nil {
			if materialized {
				r.Live = claude.Progress{}
				if _, e := c.db.Exec(`DELETE FROM pending_forks WHERE session=?`, s.ID); e != nil {
					r.Error = e.Error()
				}
			} else if r.Error == "" {
				r.Error = "未确认分支历史，已暂停后续任务"
			}
		} else if f.Path != "" {
			if st, e := os.Stat(f.Path); e == nil && st.Size() > r.Cut {
				r.Live = claude.Progress{}
			}
		}
		if r.Error == "" && len(r.Queue) > 0 && c.ctx.Err() == nil {
			next := r.Queue[0]
			r.Queue = slices.Delete(r.Queue, 0, 1)
			c.start(r, next)
		} else if !stopped && c.notices != nil {
			title := f.NamedTitle
			if title == "" {
				_ = c.db.QueryRow(`SELECT title FROM workspace_sessions WHERE session=?`, s.ID).Scan(&title)
			}
			if title == "" {
				c.get("notice-title:"+s.ID, &title)
			}
			if title == "" {
				first := f.FirstPrompt
				if first == "" {
					first = s.Title
				}
				title = projectTitle(s.Cwd, first)
			}
			c.notices.publish(c.ctx, s.ID, title, completionStatus(err, len(r.Queue) > 0))
		}
	})
}

func (c *chat) control(w http.ResponseWriter, req *http.Request) {
	id := req.PathValue("id")
	if !validID.MatchString(id) {
		http.Error(w, "invalid id", 400)
		return
	}
	var q struct{ Action, CID string }
	if !decode(w, req, &q) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if slices.Contains([]string{"pin", "archive", "clear"}, q.Action) {
		flags := map[string]string{}
		c.get("flags", &flags)
		if q.Action == "clear" {
			delete(flags, id)
		} else {
			flags[id] = q.Action
		}
		if err := c.put("flags", flags); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		c.listVersion++
		w.WriteHeader(204)
		return
	}
	r := c.sessions[id]
	if r == nil {
		http.Error(w, "会话已结束", 409)
		return
	}
	switch q.Action {
	case "stop":
		if r.cancel != nil && q.CID == r.ID {
			r.Stopping = true
			r.cancel()
		}
	case "remove":
		r.Queue = slices.DeleteFunc(r.Queue, func(p claude.Prompt) bool { return p.CID == q.CID })
	case "resume":
		if r.ID == "" && len(r.Queue) > 0 && c.ctx.Err() == nil {
			p := r.Queue[0]
			r.Queue = slices.Delete(r.Queue, 0, 1)
			c.start(r, p)
		}
	default:
		http.Error(w, "unknown action", 400)
		return
	}
	r.seq++
	w.WriteHeader(204)
}

// Coalesce deltas into replaceable snapshots. Slow/closed subscribers never block Claude.
func (c *chat) events(w http.ResponseWriter, req *http.Request) {
	id := req.PathValue("id")
	if !validID.MatchString(id) {
		http.Error(w, "invalid id", 400)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	rc := http.NewResponseController(w)
	tick := time.NewTicker(90 * time.Millisecond)
	defer tick.Stop()
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	var seq, list uint64
	var previousPanel uint64
	first := true
	for {
		revision := c.hosts.version()
		c.mu.Lock()
		r := c.sessions[id]
		if r == nil {
			r = &run{}
		}
		changed := first || seq != r.seq || list != c.listVersion || previousPanel != revision
		previousPanel = revision
		var snap run
		if changed {
			snap = *r
			snap.Queue = slices.Clone(r.Queue)
			seq = r.seq
			list = c.listVersion
		}
		c.mu.Unlock()
		if changed {
			first = false
			// The transcript supplies full images after the turn. Never resend base64 on each token.
			for i, p := range snap.Queue {
				if len(p.Images) > 0 {
					snap.Queue[i].Text = fmt.Sprintf("[%d 张图片] %s", len(p.Images), p.Text)
					snap.Queue[i].Images = nil
				}
			}
			if len(snap.Live.Items) > 0 && len(snap.Live.Items[0].Images) > 0 {
				snap.Live.Items = slices.Clone(snap.Live.Items)
				b := &snap.Live.Items[0]
				b.Text = fmt.Sprintf("[%d 张图片] %s", len(b.Images), b.Text)
				b.Images = nil
			}
			var win int
			if snap.Live.Model != "" {
				c.get("window:"+snap.Live.Model, &win)
			}
			data, _ := json.Marshal(map[string]any{"run": snap, "seq": seq, "list": list, "window": win, "workspaceRevision": revision})
			if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil || rc.Flush() != nil {
				return
			}
		}
		select {
		case <-req.Context().Done():
			return
		case <-c.ctx.Done():
			return
		case <-tick.C:
		case <-heartbeat.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil || rc.Flush() != nil {
				return
			}
		}
	}
}
