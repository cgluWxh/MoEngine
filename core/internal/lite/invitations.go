package lite

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Ordinary writable snapshots must still belong to the same workspace.
func (h *hosts) workspaceAccess(ref instanceRef) bool {
	if ref.invitation != "" {
		return h.validInvitation(ref)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	allowed, err := h.sessionAccess(ref.session)
	_, ok := allowed[ref.resource]
	return err == nil && ok
}

type testInvitation struct {
	Tool  maintenanceTarget
	Token string
	State stateSnapshot
}

// Normal snapshots cannot populate instanceRef.invitation. Both test cards and
// explicit live references must identify exactly the page and opener selected.
func (h *hosts) checkPage(page string, card *testInvitation) (project, presentation, error) {
	a := card.State
	invalid := errors.New("页面已变化，请重新选择")
	if !validID.MatchString(card.Token) || !validID.MatchString(page) || a.Page != page || !validID.MatchString(a.Instance) || !validID.MatchString(a.Document) || a.Resource == "" {
		return project{}, presentation{}, invalid
	}
	p, err := h.resolveTool(card.Tool)
	if err != nil {
		return project{}, presentation{}, err
	}
	t, err := h.target(card.Tool.Intent)
	if err != nil || (t.Standalone && a.Resource != card.Tool.Intent) || (!t.Standalone && a.Resource != t.Resource) {
		return project{}, presentation{}, invalid
	}
	return p, t, nil
}

// Reference invitations are ephemeral: only the reference facts go into SQLite.
func (h *hosts) inviteReferences(page string, refs []frozenReference, cards []testInvitation, states []stateSnapshot) ([]stateSnapshot, error) {
	if len(cards) == 0 {
		return states, nil
	}
	invalid := errors.New("邀请页面与引用不匹配，请重新选择资源")
	if len(cards) > len(refs) {
		return nil, invalid
	}
	remaining := make(map[[2]string]bool, len(refs))
	for _, ref := range refs {
		remaining[[2]string{ref.ID, ref.Usage}] = true
	}
	for i := range cards {
		card := &cards[i]
		p, t, err := h.checkPage(page, card)
		if err != nil {
			return nil, err
		}
		id, usage := t.ResourceID, t.Resource
		if t.Standalone {
			id, err = h.projectResource(p)
			if err != nil {
				return nil, err
			}
		} else if t.Handler != "" {
			usage = ""
		}
		key := [2]string{id, usage}
		if !remaining[key] {
			return nil, invalid
		}
		delete(remaining, key)
		a := card.State
		a.invitation, a.tool = card.Token, card.Tool
		a.Title = "Invited: " + t.Title
		states = append(states, a)
	}
	return states, nil
}

func (h *hosts) invite(session, page string, card *testInvitation, creating *maintenanceTarget, repair bool) (stateSnapshot, error) {
	a := card.State
	invalid := errors.New("测试现场已失效或不属于此维护对话，请移除后重新邀请")
	p, _, err := h.checkPage(page, card)
	if err != nil {
		return a, err
	}
	if creating != nil {
		if card.Tool.Project != creating.Project || card.Tool.Version != creating.Version || card.Tool.Intent != creating.Intent {
			return a, invalid
		}
	} else if !repair {
		info, e := h.maintenanceInfo(p)
		if e != nil {
			return a, e
		}
		allowed := false
		for _, id := range info.Sessions {
			if id == session {
				allowed = true
			}
		}
		if !allowed {
			return a, invalid
		}
	}
	a.invitation = card.Token
	a.tool = card.Tool
	a.Title = "Test: " + p.Name + " · " + a.Title
	return a, nil
}
func (h *hosts) validInvitation(ref instanceRef) bool {
	if ref.invitation == "" || time.Now().After(ref.until) {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, err := h.resolveTool(ref.tool); err != nil {
		return false
	}
	h.states.mu.Lock()
	defer h.states.mu.Unlock()
	for _, r := range h.states.refs {
		if r.tool == ref.tool && r.invitation == ref.invitation && r.session == ref.session && r.page == ref.page && r.instance == ref.instance && r.resource == ref.resource && r.document == ref.document {
			return true
		}
	}
	return false
}
func (s *stateRouter) revokeInvitation(w http.ResponseWriter, r *http.Request) {
	var q struct{ Page, Token string }
	if !decode(w, r, &q) {
		return
	}
	if !validID.MatchString(q.Token) || !validID.MatchString(q.Page) {
		commandError(w, "无效邀请", 400)
		return
	}
	s.mu.Lock()
	for k, v := range s.refs {
		if v.page == q.Page && v.invitation == q.Token {
			delete(s.refs, k)
		}
	}
	s.mu.Unlock()
	w.WriteHeader(204)
}
func (h *hosts) invitationContext(session, page string) string {
	if h.states == nil || page == "" {
		return ""
	}
	refs := map[string]instanceRef{}
	h.states.mu.Lock()
	for key, r := range h.states.refs {
		if r.invitation != "" && r.session == session && r.page == page {
			refs[key] = r
		}
	}
	h.states.mu.Unlock()
	var out strings.Builder
	for key, r := range refs {
		if h.validInvitation(r) {
			fmt.Fprintf(&out, "\nInvited instance: %s | %s", r.title, r.cliActions(key, ""))
		}
	}
	return out.String()
}
