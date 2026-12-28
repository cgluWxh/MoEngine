package lite

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCurrentTurn(t *testing.T) {
	c := &chat{sessions: map[string]*run{testID: {page: secondID, turn: cidOne}}}
	h := &hosts{secret: "test", turn: c.currentTurn}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "http://127.0.0.1:4533/api/lite/turn/"+testID, nil)
	h.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("answered without the local credential", w.Code)
	}
	w = httptest.NewRecorder()
	r.Header.Set("Authorization", "Bearer test")
	h.ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), secondID) || !strings.Contains(w.Body.String(), cidOne) {
		t.Fatal(w.Code, w.Body)
	}
}
