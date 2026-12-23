package lite

import (
	"moengine/core/internal/lite/claude"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestInvitationIsExactAndRevocable(t *testing.T) {
	home := canonicalTempDir(t)
	db, err := openDB(home + "/lite.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	p := project{Name: "quiz", Dir: home}
	s := newStateRouter()
	h := &hosts{store: metadata{db, home}, projects: map[string]project{p.Name: p}, states: s}
	const other = "c3c9eb8e-6f5e-4985-a483-121a9d281199"
	target := maintenanceTarget{Project: p.id(), Version: referenceVersion(p, presentation{}), Intent: "app:" + p.id()}
	card := testInvitation{Tool: target, Token: other, State: stateSnapshot{Page: testID, Instance: testID, Document: other, Resource: target.Intent, JSON: `{"x":1}`, Writable: true}}
	if _, err = h.invite(testID, other, &card, &target, false); err == nil {
		t.Fatal("accepted another page")
	}
	if _, err = h.invite(testID, testID, &card, nil, false); err == nil {
		t.Fatal("accepted unrelated chat")
	}
	a, err := h.invite(testID, testID, &card, &target, false)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.admit(testID, []stateSnapshot{a}, &claude.Prompt{}, nil); err != nil {
		t.Fatal(err)
	}
	var ref instanceRef
	for _, r := range s.refs {
		ref = r
	}
	if !h.canScript(ref) || !h.workspaceAccess(ref) || h.invitationContext(testID, testID) == "" {
		t.Fatal("missing grant")
	}
	for _, mutate := range []func(*instanceRef){func(r *instanceRef) { r.session = other }, func(r *instanceRef) { r.page = other }, func(r *instanceRef) { r.instance = other }, func(r *instanceRef) { r.document = testID }, func(r *instanceRef) { r.resource = "other" }, func(r *instanceRef) { r.invitation = "" }} {
		bad := ref
		mutate(&bad)
		if h.canScript(bad) || h.workspaceAccess(bad) {
			t.Fatal("grant escaped target")
		}
	}
	w := httptest.NewRecorder()
	s.revokeInvitation(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"page":"`+testID+`","token":"`+other+`"}`)))
	if w.Code != 204 || h.canScript(ref) || h.workspaceAccess(ref) || h.invitationContext(testID, testID) != "" {
		t.Fatal("revoked grant remained active")
	}
}
