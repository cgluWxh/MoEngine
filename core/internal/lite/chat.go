package lite

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"moengine/core/internal/lite/agent"
)

type chat struct {
	states *stateRouter
	metadata
	notices     *notices
	hosts       *hosts
	ctx         context.Context
	index       *agents
	mu          sync.Mutex
	sessions    map[string]*run
	seen        map[string]time.Time
	listVersion uint64
	renaming    map[string]bool
	wg          sync.WaitGroup
}
type run struct {
	Session  agent.Session  `json:"session"`
	ID       string         `json:"id"`
	Cut      int64          `json:"cut"`
	Live     agent.Progress `json:"live"`
	Queue    []agent.Prompt `json:"queue"` // Accepted, but not read by the agent yet.
	Error    string         `json:"error"`
	Stopping bool           `json:"stopping"`
	input    agent.Job
	cancel   context.CancelFunc
	seq      uint64
	page     string // Where the current or last turn was sent from, and its ID.
	turn     string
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
		cwd = c.plannedDir(id)
	}
	return cwd
}

// The fixed directory of a conversation that has no transcript yet.
func (c *chat) plannedDir(id string) string {
	var cwd string
	_ = c.db.QueryRow(`SELECT cwd FROM workspace_sessions WHERE session=?`, id).Scan(&cwd)
	if cwd == "" {
		if point, err := c.pendingFork(id); err == nil && point != nil {
			cwd = c.index.Find(point.Parent).Cwd
		}
	}
	return cwd
}

func routes(ctx context.Context, mux *http.ServeMux, db *sql.DB, home string, gateway *hosts) func() {
	m := metadata{db, home}
	m.routes(mux, gateway.fileInstance)
	c := &chat{metadata: m, hosts: gateway, ctx: ctx, index: newAgents(m), sessions: map[string]*run{}, seen: map[string]time.Time{}}
	c.reconcileForks()
	c.states = newStateRouter()
	mux.HandleFunc("POST /api/chat/state/{id}", c.states.reply)
	mux.HandleFunc("POST /api/chat/revoke-invitation", c.states.revokeInvitation)
	c.notices = &notices{store: m, states: c.states}
	c.notices.routes(mux)
	gateway.states = c.states
	c.notices.bridge = gateway.bridge
	gateway.turn = c.currentTurn
	gateway.conversations = c.contextConversations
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
	mux.HandleFunc("GET /api/chat/sessions", c.list)
	mux.HandleFunc("PUT /api/chat/defaults", c.saveDefaults)
	mux.HandleFunc("GET /api/chat/history/{id}", c.history)
	mux.HandleFunc("GET /api/chat/tool/{id}/{call}", c.tool)
	mux.HandleFunc("GET /api/chat/download/{id}", c.download)
	mux.HandleFunc("GET /api/chat/events/{id}", c.events)
	mux.HandleFunc("POST /api/chat/upload/{id}", m.upload)
	mux.HandleFunc("GET /api/chat/download/attachment", m.attachment)
	mux.HandleFunc("POST /api/chat/send/{id}", c.send)
	mux.HandleFunc("POST /api/chat/fork/{id}", c.fork)
	mux.HandleFunc("PATCH /api/chat/title/{id}", c.rename)
	mux.HandleFunc("POST /api/chat/control/{id}", c.control)
	return func() {
		c.wg.Wait()
		c.index.close()
	}
}

type summary struct {
	agent.Session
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
	// Where an unsent draft will go. Not a membership.
	DiscussionOf string `json:"discussionOf,omitempty"`
	About        string `json:"about,omitempty"`
}

type inference struct {
	Model  string `json:"model"`
	Effort string `json:"effort"`
}

type machineDefaults struct {
	inference
	Agent       string `json:"agent,omitempty"` // For new conversations. Empty is Claude Code.
	AutoCompact int    `json:"autoCompact"`     // Zero inherits Claude Code's settings.
	EnterSends  bool   `json:"enterSends,omitempty"`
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
	if d.Agent != "" && !c.index.known(d.Agent) || !validInference(d.Model, d.Effort) || !slices.Contains([]int{0, 200_000, 400_000, 600_000, 1_000_000}, d.AutoCompact) {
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
			title := agent.Title(d.Text)
			if title == "" {
				title = "引用草稿"
			}
			s.Session = agent.Session{ID: id, Agent: d.Agent, Cwd: d.Cwd, Title: title}
		}
		s.Draft = true
		s.DiscussionOf, s.About = d.DiscussionOf, d.About
		byID[id] = s
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	// A lone conversation without resources needs no group heading.
	rows, err = c.db.Query(`SELECT s.session,s.workspace,s.kind,s.cwd,s.title,s.created,CASE WHEN m.n>1 OR a.names IS NOT NULL THEN w.title ELSE '' END,coalesce(a.names,'') FROM workspace_sessions s JOIN workspaces w ON s.workspace=w.id JOIN (SELECT workspace,count(*) n FROM workspace_sessions GROUP BY workspace) m ON m.workspace=w.id LEFT JOIN (SELECT scope,group_concat(title || ' ' || name,' ') names FROM workspace_resources GROUP BY scope) a ON a.scope=w.id`)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	for rows.Next() {
		var id, scope, kind, cwd, title, group, names string
		var created int64
		if err = rows.Scan(&id, &scope, &kind, &cwd, &title, &created, &group, &names); err != nil {
			rows.Close()
			http.Error(w, err.Error(), 500)
			return
		}
		s := byID[id]
		s.Scope = scope
		s.Group = group
		s.Kind = kind
		s.Resources = names
		if s.ID == "" {
			s.Session = agent.Session{ID: id, Agent: c.index.Find(id).Agent, Cwd: cwd, At: created, Title: title}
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
	rows, err = c.db.Query(`SELECT session,parent,created FROM pending_forks`)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	type pending struct {
		parent  string
		created int64
	}
	forks := map[string]pending{}
	for rows.Next() {
		var id string
		var p pending
		if err = rows.Scan(&id, &p.parent, &p.created); err != nil {
			break
		}
		forks[id] = p
	}
	rows.Close()
	if err = errors.Join(err, rows.Err()); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	for id, p := range forks {
		s := byID[id]
		s.PendingFork = true
		if s.ID == "" {
			s.Session = agent.Session{ID: id, Cwd: c.plannedDir(id)}
		}
		s.Agent = c.index.Find(p.parent).Agent
		s.At = p.created
		if s.Title == "" || s.Title == "引用草稿" {
			s.Title = "新分支"
		}
		byID[id] = s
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
	var quota agent.Windows
	c.get("quota", &quota)
	var dirs directoryHistory
	c.get("recentDirs", &dirs)
	quotas := map[string]agent.Windows{}
	options := c.index.options(c.ctx, &c.wg, func() {
		c.mu.Lock()
		c.listVersion++
		c.mu.Unlock()
	})
	for _, o := range options {
		var q agent.Windows
		if c.get("quota:"+o.ID, &q); q.At > 0 {
			quotas[o.ID] = q
		}
	}
	defaults := c.defaults()
	respond(w, map[string]any{"viewer": c.viewer(), "defaults": defaults, "items": items, "directory": c.defaultDir(), "home": c.home, "quota": quota, "quotas": quotas, "agents": options, "dirs": dirs})
}

// Isolates browser-side layout by node and signed-in user. Not a credential.
func (c *chat) viewer() string {
	var node string
	if c.get("node", &node); node == "" {
		node = rand.Text()
		_ = c.put("node", node)
	}
	sum := sha256.Sum256([]byte(node + "\x00" + c.hosts.username))
	return fmt.Sprintf("%x", sum[:9])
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
	detail, err := c.index.of(s).Tool(r.Context(), s, call, image || r.URL.Query().Get("full") == "1", end)
	if err != nil {
		http.Error(w, "暂无工具记录，请稍后重试", 404)
		return
	}
	if image {
		if !detail.Image {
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
		s.Cwd = c.plannedDir(id)
	}
	p := agent.Page{Items: []agent.Block{}}
	from := s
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
		from, s.Agent = source, source.Agent
		if end < 0 || end > point.End {
			end = point.End
		}
	}
	if from.Path != "" && end != 0 {
		p, err = c.index.of(from).Read(from, end)
		if err != nil {
			http.Error(w, err.Error(), 409)
			return
		}
	}
	var win int
	if c.get("window:"+p.Model, &win); p.Window > 0 {
		win = p.Window
	}
	var last *inference
	c.get("inference:"+id, &last)
	respond(w, map[string]any{"last": last, "page": p, "window": win, "session": s, "pendingFork": point != nil})
}
func (c *chat) send(w http.ResponseWriter, req *http.Request) {
	id := req.PathValue("id")
	var q struct {
		agent.Prompt
		Agent                string // Only a conversation without history can choose.
		States               []stateSnapshot
		References           []resourceTarget
		ReferenceInvitations []testInvitation
		HasAttachments       bool
		DiscussionOf         string // Existing conversation whose work this joins.
		About                string // Resource this discussion was opened from.
		Maintenance          *maintenanceTarget
		Invitation           *testInvitation
		Page, Cwd            string
	}
	if !decode(w, req, &q) {
		return
	}
	q.Prompt.Page = q.Page
	c.hosts.mu.Lock()
	defer c.hosts.mu.Unlock()
	join := joinRequest{}
	if q.Maintenance != nil {
		tool, err := c.hosts.resolveTool(*q.Maintenance)
		if err != nil || q.DiscussionOf != "" || q.About != "" {
			commandError(w, "维护目标已变化，请重新选择", 409)
			return
		}
		resource, err := c.hosts.projectResource(tool)
		if err != nil {
			commandError(w, err.Error(), 500)
			return
		}
		join.Tool = &tool
		q.Cwd = tool.Dir
		q.References = append(q.References, resourceTarget{ResourceID: resource, Version: q.Maintenance.Version})
	} else if err := c.discussion(id, q.DiscussionOf, q.About, q.Cwd, &join); err != nil {
		commandError(w, err.Error(), 409)
		return
	}
	body := q.Text
	if body == "" && len(q.References) > 0 {
		q.Text = "Resources"
	}
	c.enqueue(w, id, q.Cwd, q.Agent, q.Prompt, func(p *agent.Prompt, s agent.Session) error {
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
		q.States, err = c.hosts.inviteReferences(q.Page, refs, q.ReferenceInvitations, q.States)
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
		return c.states.admit(id, q.States, p, func(p *agent.Prompt) error {
			return c.accept(id, p.CID, body, s, join, refs)
		})
	})
}

// Validate a prepared discussion against current facts, never against what the
// draft was called when it was created.
func (c *chat) discussion(id, parent, about, cwd string, join *joinRequest) error {
	if about != "" {
		t, origin, err := c.hosts.discussionTarget(about)
		if err != nil {
			return err
		}
		if origin != parent {
			return errors.New("原工作已变化，请重新打开讨论")
		}
		join.Title = t.Title
		if parent == "" {
			join.Kind, join.Use = "discussion", &t
			return nil
		}
		dir := t.Root
		if dir == "" {
			dir = c.hosts.projects[t.Name].Dir
		}
		if dir != cwd {
			return errors.New("原工作目录已变化，请重新打开讨论")
		}
	}
	if parent == "" {
		return nil
	}
	if !validID.MatchString(parent) || parent == id {
		return errors.New("原对话无效")
	}
	join.ParentCwd = c.sessionDir(parent)
	if join.ParentCwd == "" || about == "" && join.ParentCwd != cwd {
		return errors.New("原工作目录已变化，请重新打开讨论")
	}
	join.Kind, join.Parent = "discussion", parent
	return nil
}

// Membership and references of one accepted message. Caller holds both locks.
func (c *chat) accept(id, cid, body string, s agent.Session, join joinRequest, refs []frozenReference) error {
	tx, err := c.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = memberScope(tx, id); errors.Is(err, errNotMember) {
		prepared := join.Parent != "" || join.Tool != nil || join.Use != nil
		if prepared && (s.Path != "" || c.sessions[id] != nil) {
			return errors.New("目标对话已存在，不能改变其工作区")
		}
		var source string
		if err = tx.QueryRow(`SELECT source FROM pending_forks WHERE session=?`, id).Scan(&source); err == nil {
			if prepared {
				return errors.New("分支沿用原对话的工作区，不能另行指定")
			}
			// A fork shares the source's directory and history up to its boundary.
			join.Kind, join.Parent, join.ParentCwd = "fork", source, s.Cwd
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	} else if err != nil {
		return err
	}
	if join.Parent != "" && join.Title == "" {
		join.Title = c.index.Find(join.Parent).Title
	}
	join.Cwd = s.Cwd
	if join.Title == "" {
		join.Title = s.Title
		if s.Path == "" {
			join.Title = workTitle(body)
		}
	}
	_, created, err := c.hosts.admitSession(tx, id, join)
	if err != nil {
		return err
	}
	if err = storeReferences(tx, id, cid, refs); err != nil {
		return err
	}
	if err = tx.Commit(); err == nil && created {
		c.hosts.revision++
	}
	return err
}
func (c *chat) enqueue(w http.ResponseWriter, id, cwd, chosen string, p agent.Prompt, commit func(*agent.Prompt, agent.Session) error) {
	if p.Page != "" && !validID.MatchString(p.Page) || !validID.MatchString(id) || !validID.MatchString(p.CID) || strings.TrimSpace(p.Text) == "" && len(p.Images) == 0 {
		http.Error(w, "请检查消息、模型和强度", 400)
		return
	}
	for _, im := range p.Images {
		kind, data, ok := strings.Cut(im, ";base64,")
		if !ok || !strings.HasPrefix(kind, "data:") || !agent.ImageType(strings.TrimPrefix(kind, "data:")) {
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
		// A member keeps its directory, and a fork the one it was cut from.
		if s.Cwd = c.plannedDir(id); s.Cwd == "" {
			s.Cwd = cwd
		}
		s.Title = agent.Title(p.Text)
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
	if c.renaming[id] {
		http.Error(w, "正在重命名，请稍后发送", 409)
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
		source, err := c.forkSource(point)
		if err != nil {
			http.Error(w, err.Error(), 409)
			return
		}
		s.Agent = source.Agent
	} else if r := c.sessions[id]; r != nil && (r.ID != "" || len(r.Queue) > 0) && r.Session.ID != "" {
		s.Agent = r.Session.Agent
	} else if s.Path == "" {
		s.Agent = cmp.Or(chosen, defaultAgent)
	}
	if chosen != "" && chosen != c.index.of(s).ID() || !c.index.known(cmp.Or(chosen, defaultAgent)) {
		http.Error(w, "此对话由 "+c.index.of(s).Name()+" 进行，不能中途更换，请刷新后重试", 409)
		return
	}
	if !validFor(s.Agent, p.Model, p.Effort) {
		http.Error(w, "请检查消息、模型和强度", 400)
		return
	}
	// Capture the user text before state and application context are prepended.
	first := p.Text
	if err := commit(&p, s); err != nil {
		commandError(w, err.Error(), 409)
		return
	}
	c.seen[key] = time.Now()
	r := c.sessions[id]
	if r == nil {
		if s.Path == "" {
			if strings.TrimSpace(first) == "" {
				first = "图片"
			}
			_ = c.put("notice-title:"+id, projectTitle(dir, agent.Title(first)))
		}
		r = &run{}
		c.sessions[id] = r
	}
	if r.ID != "" || len(r.Queue) > 0 {
		r.Queue = append(r.Queue, p)
		if r.ID != "" {
			r.input.Send(p) // If the run is closing, the next one starts with it.
		}
		r.seq++
	} else {
		r.Session = s
		c.start(r, p)
	}
	w.WriteHeader(204)
}

// start is called under mu; only the previous worker may hand off to a message it did not take.
func (c *chat) start(r *run, p agent.Prompt) {
	s := r.Session
	c.states.activate(p.Controls)
	p.AutoCompact = c.defaults().AutoCompact
	backend := c.index.of(s)
	_ = c.put("inference:"+s.ID, inference{p.Model, p.Effort})
	if backend.ID() != defaultAgent {
		_ = c.put("agent-inference:"+backend.ID(), inference{p.Model, p.Effort})
	}
	s.At = time.Now().UnixMilli()
	r.Cut = 0
	if found := c.index.Find(s.ID); found.Path != "" {
		s.Path, s.Native = found.Path, found.Native
		r.Cut = backend.Size(found)
	}
	point, forkErr := c.pendingFork(s.ID)
	if point != nil {
		p.Fork = point
		p.ForkSource = c.index.Find(point.Parent)
		r.Cut = point.End
	}
	ctx, cancel := context.WithCancel(c.ctx)
	r.cancel = cancel
	in := backend.Job(s, p)
	for _, next := range r.Queue {
		in.Send(next)
	}
	r.input = in
	r.Session = s
	r.ID = p.CID
	r.page, r.turn = p.Page, p.CID
	r.Live = p.Initial(backend.Name())
	r.Error = ""
	r.Stopping = false
	r.seq++
	c.listVersion++
	c.wg.Go(func() {
		defer cancel()
		err := forkErr
		if err == nil && s.Path == "" {
			err = c.index.bind(s.ID, link{Agent: backend.ID()})
		}
		if err == nil {
			err = in.Run(ctx, agent.Events{Progress: func(progress agent.Progress) {
				c.mu.Lock()
				asked := slices.ContainsFunc(progress.Asks, func(q agent.Ask) bool {
					return !slices.ContainsFunc(r.Live.Asks, func(old agent.Ask) bool { return old.ID == q.ID })
				})
				r.Live = progress
				r.Queue = slices.DeleteFunc(r.Queue, func(p agent.Prompt) bool {
					read := slices.ContainsFunc(progress.Items, func(b agent.Block) bool { return b.CID == p.CID })
					if read {
						c.states.activate(p.Controls)
					}
					return read
				})
				r.seq++
				c.mu.Unlock()
				if asked && c.notices != nil {
					c.notices.publish(c.ctx, s.ID, c.noticeTitle(s), "等你回答")
				}
			}, Quota: func(q agent.Windows) {
				key := "quota"
				if backend.ID() != defaultAgent {
					// Its updates may name only one of the windows.
					key += ":" + backend.ID()
					var old agent.Windows
					c.get(key, &old)
					if q.Five == nil {
						q.Five = old.Five
					}
					if q.Seven == nil {
						q.Seven = old.Seven
					}
				}
				_ = c.put(key, q)
				c.mu.Lock()
				c.listVersion++
				c.mu.Unlock()
			}, Window: func(m string, n int) { _ = c.put("window:"+m, n) }, Native: func(native string) {
				_ = c.index.bind(s.ID, link{Agent: backend.ID(), Native: native})
			}})
		}
		materialized := point != nil && c.materialized(s.ID, *point)
		c.mu.Lock()
		defer c.mu.Unlock()
		r.ID = ""
		r.cancel = nil
		r.input = nil
		r.Live.Asks = nil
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
				r.Live = agent.Progress{}
				if _, e := c.db.Exec(`DELETE FROM pending_forks WHERE session=?`, s.ID); e != nil {
					r.Error = e.Error()
				}
			} else if r.Error == "" {
				r.Error = "未确认分支历史，已暂停后续任务"
			}
		} else if f.Path != "" {
			if backend.Size(f) > r.Cut {
				r.Live = agent.Progress{}
			}
		}
		if r.Error == "" && len(r.Queue) > 0 && c.ctx.Err() == nil {
			next := r.Queue[0]
			r.Queue = slices.Delete(r.Queue, 0, 1)
			c.start(r, next)
		} else if !stopped && c.notices != nil {
			c.notices.publish(c.ctx, s.ID, c.noticeTitle(s), completionStatus(err))
		}
	})
}

func (c *chat) noticeTitle(s agent.Session) string {
	f := c.index.Find(s.ID)
	title := f.NamedTitle
	if title == "" {
		_ = c.db.QueryRow(`SELECT title FROM workspace_sessions WHERE session=?`, s.ID).Scan(&title)
	}
	if title == "" {
		c.get("notice-title:"+s.ID, &title)
	}
	if title == "" {
		title = projectTitle(s.Cwd, cmp.Or(f.FirstPrompt, s.Title))
	}
	return title
}

// currentTurn tells $MOE_CLI what an agent that outlives its turns cannot
// carry in its environment.
func (c *chat) currentTurn(id string) (page, turn string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if r := c.sessions[id]; r != nil {
		page, turn = r.page, r.turn
	}
	return page, turn
}

func (c *chat) control(w http.ResponseWriter, req *http.Request) {
	id := req.PathValue("id")
	if !validID.MatchString(id) {
		http.Error(w, "invalid id", 400)
		return
	}
	var q struct {
		Action, CID string
		Answer      agent.Answer
	}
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
	case "answer":
		i := slices.IndexFunc(r.Live.Asks, func(a agent.Ask) bool { return a.ID == q.Answer.ID })
		in, ok := r.input.(agent.Answerer)
		if i < 0 || !ok || !in.Answer(q.Answer) {
			http.Error(w, "这个问题已回答或已失效", 409)
			return
		}
		r.Live.Asks = slices.Delete(slices.Clone(r.Live.Asks), i, i+1)
	case "remove":
		r.Queue = slices.DeleteFunc(r.Queue, func(p agent.Prompt) bool { return p.CID == q.CID })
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
			snap.Live.Items = slices.Clone(snap.Live.Items)
			for i := range snap.Live.Items {
				if b := &snap.Live.Items[i]; len(b.Images) > 0 {
					b.Text = fmt.Sprintf("[%d 张图片] %s", len(b.Images), b.Text)
					b.Images = nil
				}
			}
			var win int
			if snap.Live.Model != "" {
				c.get("window:"+snap.Live.Model, &win)
			}
			// A duration, because the browser may be on a device with another clock.
			var elapsed int64
			if snap.ID != "" {
				elapsed = time.Now().UnixMilli() - snap.Session.At
			}
			data, _ := json.Marshal(map[string]any{"run": snap, "elapsed": elapsed, "seq": seq, "list": list, "window": win, "workspaceRevision": revision})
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
