package platform

import (
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"sync"
	"time"

	"moengine/core/internal/access"
	"moengine/core/internal/auth"
	"moengine/core/internal/identity"
	"moengine/core/internal/relay"
)

// Only the process that registered a node can redeem a browser ticket.
// Neither the browser session secret nor the CLI token is forwarded.
type localNode struct {
	link   *tunnel
	owner  int64
	device [32]byte
	until  time.Time
	leases map[string]string // opaque lease -> Core session hash
}
type localTicket struct {
	remote        bool
	node, session string
	until         time.Time
}

func (h *Handler) workbenchRoutes() {
	if h.opts.DB == nil {
		return
	}
	var mu sync.Mutex
	nodes := map[string]*localNode{}
	h.tunnelRoutes(&mu, nodes)
	tickets := map[string]localTicket{}
	clean := func() {
		now := time.Now()
		for k, n := range nodes {
			if !now.Before(n.until) {
				if n.link != nil {
					go n.link.session.Close()
				}
				delete(nodes, k)
			}
		}
		for k, t := range tickets {
			if !now.Before(t.until) || nodes[t.node] == nil {
				delete(tickets, k)
			}
		}
	}
	const base = "/api/v1/workbench/"
	eventID := regexp.MustCompile(`^[A-Z2-7]{26}$`)
	h.mux.HandleFunc("POST "+base+"notify", h.cliUser(func(w http.ResponseWriter, r *http.Request, u *auth.User) {
		var q struct{ Node, ID, Title, Status string }
		if !readJSON(w, r, &q) {
			return
		}
		key := r.Header.Get(relay.Proof)
		if !hasToken(r) || len(key) != 26 || q.Node != relay.ID(u.ID, key) {
			http.Error(w, "device required", 403)
			return
		}
		if !eventID.MatchString(q.ID) || (q.Status != "任务已完成" && q.Status != "任务失败" && q.Status != "额度受限" && q.Status != "任务失败，队列已暂停") {
			http.Error(w, "invalid event", 400)
			return
		}
		if h.opts.Notify == nil {
			http.Error(w, "notifications unavailable", 503)
			return
		}
		target := h.opts.Identity.PublicOrigin.JoinPath("console/workbench").String() + "?node=" + q.Node + "&notice=" + q.ID
		if err := h.opts.Notify.SendChat(r.Context(), u.ID, q.ID, q.Title, q.Status, target); err != nil {
			h.fail(w, err)
			return
		}
		writeJSON(w, 200, struct{}{})
	}))
	h.mux.HandleFunc("POST "+base+"node", h.cliUser(func(w http.ResponseWriter, r *http.Request, u *auth.User) {
		if !hasToken(r) {
			http.Error(w, "device token required", 403)
			return
		}
		var q struct {
			Node, Ticket string
			Remote       bool
			Leases       []string
		}
		if !readJSON(w, r, &q) {
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if q.Node == "" {
			writeJSON(w, 200, map[string]any{"user": u})
			return
		}
		key := r.Header.Get(relay.Proof)
		if len(key) != 26 || q.Node != relay.ID(u.ID, key) || len(q.Leases) > 128 {
			http.Error(w, "invalid node", 400)
			return
		}
		device := sha256.Sum256([]byte(bearerToken(r)))
		mu.Lock()
		defer mu.Unlock()
		clean()
		n := nodes[q.Node]
		if (n == nil || n.device != device) && q.Ticket == "" {
			if n != nil && n.link != nil {
				go n.link.session.Close()
			}
			n = &localNode{owner: u.ID, device: device, leases: map[string]string{}}
			nodes[q.Node] = n
		}
		if n == nil || n.owner != u.ID || n.device != device {
			http.Error(w, "wrong device", 403)
			return
		}
		n.until = time.Now().Add(35 * time.Second)
		alive := func(hash string) bool {
			var found int
			return hash != "" && h.opts.DB.DB().QueryRowContext(r.Context(), `SELECT 1 FROM sessions WHERE token_hash=? AND user_id=? AND app_id='' AND expires_at>?`, hash, u.ID, time.Now().Unix()).Scan(&found) == nil
		}
		if q.Ticket != "" {
			t, ok := tickets[q.Ticket]
			if !ok || t.remote != q.Remote || t.node != q.Node || !alive(t.session) {
				http.Error(w, "invalid ticket", 403)
				return
			}
			delete(tickets, q.Ticket)
			for lease, hash := range n.leases {
				if hash == t.session {
					writeJSON(w, 200, map[string]string{"lease": lease})
					return
				}
			}
			if len(n.leases) >= 128 {
				http.Error(w, "too many sessions", 429)
				return
			}
			lease := rand.Text()
			n.leases[lease] = t.session
			writeJSON(w, 200, map[string]string{"lease": lease})
			return
		}
		valid := []string{}
		for k, hash := range n.leases {
			if !alive(hash) {
				delete(n.leases, k)
			}
		}
		for _, k := range q.Leases {
			if n.leases[k] != "" {
				valid = append(valid, k)
			}
		}
		writeJSON(w, 200, map[string]any{"user": u, "valid": valid})
	}))
	h.mux.HandleFunc("POST "+base+"ticket", h.user(func(w http.ResponseWriter, r *http.Request, u *auth.User) {
		var q struct {
			Node   string
			Remote bool
		}
		if !readJSON(w, r, &q) {
			return
		}
		cookie, err := r.Cookie(identity.CookieName)
		if err != nil {
			http.Error(w, "login required", 401)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		clean()
		if n := nodes[q.Node]; n == nil || n.owner != u.ID {
			http.Error(w, "not your node", 403)
			return
		}
		ticket := rand.Text()
		tickets[ticket] = localTicket{q.Remote, q.Node, fmt.Sprintf("%x", sha256.Sum256([]byte(cookie.Value))), time.Now().Add(20 * time.Second)}
		writeJSON(w, 200, map[string]string{"ticket": ticket})
	}))
	h.mux.HandleFunc("GET "+base+"status", h.user(func(w http.ResponseWriter, r *http.Request, u *auth.User) {
		mu.Lock()
		defer mu.Unlock()
		clean()
		list := []relay.Node{}
		for id, n := range nodes {
			if n.owner != u.ID {
				continue
			}
			entry := relay.Node{ID: id}
			if n.link != nil {
				entry.Directory = n.link.directory
				entry.Origin = relay.Origin(h.opts.Identity.PublicOrigin, id)
			}
			list = append(list, entry)
		}
		sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
		writeJSON(w, 200, map[string]any{"online": len(list) > 0, "nodes": list})
	}))
	h.mux.HandleFunc("GET "+base+"apps", h.user(h.launcher))
	h.mux.HandleFunc("PUT "+base+"apps/{id}", h.user(h.launcher))
}

func (h *Handler) launcher(w http.ResponseWriter, r *http.Request, u *auth.User) {
	ctx := r.Context()
	db := h.opts.DB.DB()
	pins := map[string]bool{}
	rows, err := db.QueryContext(ctx, `SELECT app_id FROM workbench_pins WHERE user_id=?`, u.ID)
	if err != nil {
		h.fail(w, err)
		return
	}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			h.fail(w, err)
			return
		}
		pins[id] = true
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		h.fail(w, err)
		return
	}
	items := []map[string]any{}
	for _, app := range h.opts.Apps.List() {
		if app.Manifest == nil || !h.opts.Apps.Enabled(app.ID) {
			continue
		}
		mode, _, err := h.opts.Access.Effective(ctx, app.ID, app.Manifest)
		if err != nil {
			h.fail(w, err)
			return
		}
		role, err := h.opts.Access.RoleOf(ctx, app.ID, u)
		if err != nil {
			h.fail(w, err)
			return
		}
		if access.Check(mode, role) != access.Allow {
			continue
		}
		if r.Method == "PUT" && app.ID == r.PathValue("id") {
			var q struct{ Favorite bool }
			if !readJSON(w, r, &q) {
				return
			}
			statement := `DELETE FROM workbench_pins WHERE user_id=? AND app_id=?`
			if q.Favorite {
				statement = `INSERT OR IGNORE INTO workbench_pins VALUES(?,?)`
			}
			if _, err = db.ExecContext(ctx, statement, u.ID, app.ID); err != nil {
				h.fail(w, err)
				return
			}
			w.WriteHeader(204)
			return
		}
		items = append(items, map[string]any{"id": app.ID, "title": app.Manifest.DisplayName(), "url": h.opts.Apps.AppURL(app), "favorite": pins[app.ID]})
	}
	if r.Method == "PUT" {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, 200, items)
}
