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
	tabs, err := h.localResources(ref.session)
	if err != nil {
		return false
	}
	for _, t := range tabs {
		if !t.Unavailable && (t.Resource == ref.resource || t.DefaultData && "app:"+t.ProjectID == ref.resource) {
			return true
		}
	}
	return false
}

type testInvitation struct {
	Tool  maintenanceTarget
	Token string
	State stateSnapshot
}

// Runtime permission is attached only to a validated, explicit test card.
// A normal state snapshot cannot populate instanceRef.invitation.
func (h *hosts) invite(session, page string, card *testInvitation, creating *maintenanceTarget, repair bool) (stateSnapshot, error) {
	a := card.State
	invalid := errors.New("测试现场已失效或不属于此维护对话，请移除后重新邀请")
	if !validID.MatchString(card.Token) || a.Page != page || !validID.MatchString(a.Instance) || !validID.MatchString(a.Document) || a.Resource == "" {
		return a, invalid
	}
	p, err := h.resolveTool(card.Tool)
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
	if strings.HasPrefix(card.Tool.Intent, "app:") {
		if a.Resource != card.Tool.Intent {
			return a, invalid
		}
	} else {
		t, ok := h.findTab(card.Tool.Intent)
		if !ok || t.Resource != a.Resource {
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
