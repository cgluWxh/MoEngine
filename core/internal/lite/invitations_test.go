package lite

import (
	"moengine/core/internal/lite/agent"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReferenceInvitation(t *testing.T) {
	h, p, _ := testApp(t)
	c := pausedChat(t, h, testID)
	defer c.index.close()
	id, err := h.projectResource(p)
	if err != nil {
		t.Fatal(err)
	}
	tool := maintenanceTarget{Project: p.id(), Version: referenceVersion(p, presentation{}), Intent: "app:" + p.id()}
	card := testInvitation{Tool: tool, Token: thirdID, State: stateSnapshot{Page: secondID, Instance: testID, Document: thirdID, Resource: tool.Intent, JSON: `{"x":1}`, Writable: true}}
	body := map[string]any{"page": secondID, "referenceInvitations": []testInvitation{card}}
	c.testSend(t, testID, cidOne, body, 409)
	body["references"] = []resourceTarget{{ResourceID: id, Version: tool.Version}}
	c.testSend(t, testID, cidOne, body, 204)
	if h.invitationContext(testID, secondID) == "" || h.invitationContext(thirdID, secondID) != "" || h.invitationContext(testID, testID) != "" {
		t.Fatal("incorrect invitation scope")
	}
	count(t, h.store.db, 0, "SELECT count(*) FROM workspace_resources")
	count(t, h.store.db, 0, "SELECT count(*) FROM maintenance")
}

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
	if err = s.admit(testID, []stateSnapshot{a}, &agent.Prompt{}, nil); err != nil {
		t.Fatal(err)
	}
	var ref instanceRef
	for _, r := range s.refs {
		ref = r
	}
	if !h.workspaceAccess(ref) || h.invitationContext(testID, testID) == "" {
		t.Fatal("missing grant")
	}
	for _, mutate := range []func(*instanceRef){func(r *instanceRef) { r.session = other }, func(r *instanceRef) { r.page = other }, func(r *instanceRef) { r.instance = other }, func(r *instanceRef) { r.document = testID }, func(r *instanceRef) { r.resource = "other" }, func(r *instanceRef) { r.invitation = "" }} {
		bad := ref
		mutate(&bad)
		if h.workspaceAccess(bad) {
			t.Fatal("grant escaped target")
		}
	}
	w := httptest.NewRecorder()
	s.revokeInvitation(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"page":"`+testID+`","token":"`+other+`"}`)))
	if w.Code != 204 || h.workspaceAccess(ref) || h.invitationContext(testID, testID) != "" {
		t.Fatal("revoked grant remained active")
	}
}
