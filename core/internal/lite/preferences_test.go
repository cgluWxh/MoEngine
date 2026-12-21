package lite

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMachineDefaults(t *testing.T) {
	mux := testRoutes(t, t.TempDir())
	request := func(method, path, body string, status int) string {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, "/api/chat/"+path, strings.NewReader(body)))
		if w.Code != status {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	check := func(value string) {
		t.Helper()
		if got := request("GET", "sessions", "", 200); !strings.Contains(got, `"defaults":`+value) {
			t.Fatal(got)
		}
	}
	check(`{"model":"sonnet","effort":"medium","autoCompact":400000}`)
	const updated = `{"model":"opus","effort":"high","autoCompact":0}`
	request("PUT", "defaults", updated, 204)
	request("PUT", "defaults", `{"model":"other","effort":"low"}`, 400)
	request("PUT", "defaults", `{"autoCompact":123}`, 400)
	check(updated)
	request("PUT", "defaults", `{"enterSends":true}`, 204)
	check(`{"model":"opus","effort":"high","autoCompact":0,"enterSends":true}`)
	request("PUT", "defaults", `{"enterSends":false}`, 204)
	check(updated)
}

func TestProjectTitle(t *testing.T) {
	for input, want := range map[string]string{
		"  修改\n  输入框的文件排序逻辑": "[MoEngine] 修改 输入框的文件排…",
		"图片":         "[MoEngine] 图片",
		"123456789🚀": "[MoEngine] 123456789🚀",
	} {
		if got := projectTitle("/work/MoEngine/", input); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}
