package gateway_test

import (
	"context"
	"encoding/json"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"moengine/core/internal/apps"
	"moengine/core/internal/supervisor"
)

type externalApps struct{ open, login, ctl int }

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func writeExternal(t *testing.T, appsDir, id, config string, files map[string]string) {
	t.Helper()
	dir := filepath.Join(appsDir, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	files["moe_external.yaml"] = config
	for name, body := range files {
		mode := os.FileMode(0o644)
		if strings.HasSuffix(name, ".sh") {
			mode = 0o755
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
}

// ctl.sh 像 init.d 脚本：start 起一个后台进程，输出不重定向（继承命令的输出文件），
// 如果用管道收输出，start 会一直不返回。
const ctlScript = `#!/bin/sh
cd "$(dirname "$0")"
case "$1" in
start) PORT=%d python3 echo.py &
       echo $! > pid ;;
stop) [ -f pid ] && kill $(cat pid); rm -f pid ;;
status) [ -f pid ] && kill -0 $(cat pid) 2>/dev/null ;;
esac
`

func writeExternalApps(t *testing.T, appsDir string) externalApps {
	t.Helper()
	ext := externalApps{open: freePort(t), login: freePort(t), ctl: freePort(t)}
	writeExternal(t, appsDir, "ext-open", "port: "+strconv.Itoa(ext.open)+"\naccess: public\nrun: exec python3 echo.py\n", map[string]string{"echo.py": echoServer})
	writeExternal(t, appsDir, "ext-login", "port: "+strconv.Itoa(ext.login)+"\naccess: login\nrun: exec python3 echo.py\n", map[string]string{"echo.py": echoServer})
	writeExternal(t, appsDir, "ext-ctl", "port: "+strconv.Itoa(ext.ctl)+"\naccess: public\nlog_file: ctl.log\ncontrol:\n  start: ./ctl.sh start\n  stop: ./ctl.sh stop\n  status: ./ctl.sh status\n",
		map[string]string{"echo.py": echoServer, "ctl.sh": strings.Replace(ctlScript, "%d", strconv.Itoa(ext.ctl), 1), "ctl.log": "line from the daemon\n"})
	// 没有端口：纯进程管理。
	writeExternal(t, appsDir, "ext-bare", "control:\n  start: ./ctl.sh start\n  stop: ./ctl.sh stop\n  status: ./ctl.sh status\n",
		map[string]string{"ctl.sh": "#!/bin/sh\ncd \"$(dirname \"$0\")\"\ncase \"$1\" in\nstart) touch up ;;\nstop) rm -f up ;;\nstatus) [ -f up ] ;;\nesac\n"})
	// autostart: false：core 启动时不执行 start，只有手动才会。
	writeExternal(t, appsDir, "ext-manual", "autostart: false\ncontrol:\n  start: ./ctl.sh start\n  stop: ./ctl.sh stop\n  status: ./ctl.sh status\n",
		map[string]string{"ctl.sh": "#!/bin/sh\ncd \"$(dirname \"$0\")\"\ncase \"$1\" in\nstart) touch up ;;\nstop) rm -f up ;;\nstatus) [ -f up ] ;;\nesac\n"})
	t.Cleanup(func() { // 脚本方式的服务不随 core 停止，测试结束时自己停。
		exec.Command(filepath.Join(appsDir, "ext-ctl", "ctl.sh"), "stop").Run()
	})
	return ext
}

// waitUp 等应用的状态变成 running。
func (e *env) waitUp(id string) {
	e.t.Helper()
	e.waitState(id, supervisor.StateRunning)
}

func (e *env) waitState(id string, want supervisor.State) {
	e.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for e.manager.Status(id).State != want {
		if time.Now().After(deadline) {
			e.t.Fatalf("%s: state %+v, want %s", id, e.manager.Status(id), want)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (e *env) waitHTTP(host string) {
	e.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if s, _ := e.echo(host, "/", nil); s == 200 {
			return
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("%s did not start serving", host)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (e *env) echo(host, path string, header map[string]string) (int, map[string]any) {
	e.t.Helper()
	r := e.do(req{host: host, path: path, header: header})
	var out map[string]any
	json.Unmarshal([]byte(r.body), &out)
	return r.status, out
}

func TestExternalPassthrough(t *testing.T) {
	e := setup(t, withExternal)
	// /auth 和 /_moe 都原样转给程序；X-Moe-* 伪造头被删；协议按对外地址、客户端地址链保留。
	for _, path := range []string{"/auth/login", "/_moe/v1/kv/user/x", "/anything?a=1"} {
		status, out := e.echo("ext-open.test.local", path, map[string]string{
			"X-Moe-Role": "owner", "X-Moe-User-Id": "1", "X-Forwarded-For": "203.0.113.9", "Authorization": "Bearer app-own-token",
		})
		if status != 200 || out["path"] != path {
			t.Fatalf("GET %s = %d %v", path, status, out)
		}
		headers := out["headers"].(map[string]any)
		for name := range headers {
			if strings.HasPrefix(name, "X-Moe-") {
				t.Errorf("%s: header %s reached the app", path, name)
			}
		}
		if headers["X-Forwarded-Proto"] != "https" || headers["X-Forwarded-For"] != "203.0.113.9, 127.0.0.1" ||
			headers["Host"] != "ext-open.test.local" || headers["Authorization"] != "Bearer app-own-token" {
			t.Errorf("%s: headers = %v", path, headers)
		}
	}
	// public：没有 Origin 检查，程序自己的写请求照常通过。
	if r := e.do(req{method: "POST", host: "ext-open.test.local", path: "/x", body: "{}"}); r.status != 200 {
		t.Errorf("POST = %d", r.status)
	}
	// MoEngine App 也按对外地址写协议。
	if _, out := e.echo("api.test.local", "/", nil); out["headers"].(map[string]any)["X-Forwarded-Proto"] != "https" {
		t.Errorf("app headers = %v", out["headers"])
	}
	// run 方式的外部应用有 DATA_DIR（在 data/ 下，随整个 data 备份），但没有 MOE_APP_URL 之类的 MoEngine 接口。
	want := filepath.Join(filepath.Dir(e.appsDir), "data", "apps", "ext-open")
	_, out := e.echo("ext-open.test.local", "/", nil)
	if out["data_dir"] != want || out["app_url"] != nil {
		t.Errorf("DATA_DIR = %v (want %s), MOE_APP_URL = %v", out["data_dir"], want, out["app_url"])
	}
	if info, err := os.Stat(want); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("data dir: %v %v", info, err)
	}
}

func TestExternalLifecycle(t *testing.T) {
	e := setup(t, withExternal)
	ctx := context.Background()
	get := func() int { s, _ := e.echo("ext-open.test.local", "/", nil); return s }
	if get() != 200 || e.manager.Paused("ext-open") || !e.manager.Enabled("ext-open") {
		t.Fatal("not serving")
	}

	// stop 是临时的：重新扫描不能又把它拉起来。
	if err := e.manager.Stop(ctx, "ext-open"); err != nil {
		t.Fatal(err)
	}
	e.manager.Reload(ctx)
	if get() != 503 || !e.manager.Paused("ext-open") || e.manager.Status("ext-open").State != supervisor.StateStopped {
		t.Fatalf("after stop: %d %+v", get(), e.manager.Status("ext-open"))
	}
	if err := e.manager.Start(ctx, "ext-open"); err != nil {
		t.Fatal(err)
	}
	e.waitRunning("ext-open")
	if get() != 200 {
		t.Fatal("not serving after start")
	}

	// disable 持久：停止、网关 503、重新扫描不拉起，也不能 start / restart。
	if err := e.manager.SetEnabled(ctx, "ext-open", false); err != nil {
		t.Fatal(err)
	}
	e.manager.Reload(ctx)
	r := e.do(req{host: "ext-open.test.local", path: "/"})
	if r.status != 503 || !strings.Contains(r.body, "disabled") || e.manager.Status("ext-open").State != supervisor.StateStopped {
		t.Fatalf("after disable: %d %s %+v", r.status, r.body, e.manager.Status("ext-open"))
	}
	if err := e.manager.Start(ctx, "ext-open"); err != apps.ErrDisabled {
		t.Errorf("start while disabled: %v", err)
	}
	if err := e.manager.Restart(ctx, "ext-open"); err != apps.ErrDisabled {
		t.Errorf("restart while disabled: %v", err)
	}
	if err := e.manager.SetEnabled(ctx, "ext-open", true); err != nil {
		t.Fatal(err)
	}
	e.waitRunning("ext-open")
	if get() != 200 {
		t.Fatal("not serving after enable")
	}

	// MoEngine App 也一样：禁用后网关 503、不执行 cron。
	if err := e.manager.SetEnabled(ctx, "api", false); err != nil {
		t.Fatal(err)
	}
	if r := e.do(req{host: "api.test.local", path: "/"}); r.status == 200 || !e.manager.Paused("api") {
		t.Errorf("disabled app: %d paused=%v", r.status, e.manager.Paused("api"))
	}
	if err := e.manager.SetEnabled(ctx, "site", false); err != nil { // 静态 App 没有进程，也能禁用
		t.Fatal(err)
	}
	if r := e.do(req{host: "site.test.local", path: "/"}); r.status != 503 {
		t.Errorf("disabled static app: %d", r.status)
	}
	if err := e.manager.Stop(ctx, "site"); err != apps.ErrNoProcess {
		t.Errorf("stop static app: %v", err)
	}
	if err := e.manager.SetEnabled(ctx, "nope", true); err != apps.ErrUnknownApp {
		t.Errorf("unknown app: %v", err)
	}
}

func TestExternalLogin(t *testing.T) {
	e := setup(t, withExternal)
	alice, bob := e.login("alice", "password-alice"), e.login("bob", "password-bob")
	host := "ext-login.test.local"

	// 未登录：登录入口在 /_moe/auth，不占用程序的 /auth。
	r := e.do(req{host: host, path: "/page?x=1", header: map[string]string{"Accept": "text/html"}})
	if r.status != 302 || r.header.Get("Location") != "/_moe/auth/login?return_to=%2Fpage%3Fx%3D1" {
		t.Fatalf("guest page: %d %s", r.status, r.header.Get("Location"))
	}
	r = e.do(req{host: host, path: "/api"})
	if r.status != 401 || !strings.Contains(r.body, "/_moe/auth/login") {
		t.Fatalf("guest api: %d %s", r.status, r.body)
	}
	r = e.do(req{host: host, path: "/_moe/auth/login?return_to=/page"})
	state := responseCookie(r, "moe_login_state")
	sso, _ := url.Parse(r.header.Get("Location"))
	if r.status != 302 || state == nil || state.Path != "/_moe/auth/" || sso.Path != "/auth/sso" ||
		sso.Query().Get("callback_url") != "https://"+host+"/_moe/auth/callback" {
		t.Fatalf("login start: %d %+v %v", r.status, state, sso)
	}
	// 走完登录，回到原来的页面，之后请求带上会话。
	r = e.do(req{host: "app.test.local", path: sso.RequestURI(), header: cookie(alice)})
	callback, _ := url.Parse(r.header.Get("Location"))
	if r.status != 303 || callback.Path != "/_moe/auth/callback" {
		t.Fatalf("sso: %d %v", r.status, callback)
	}
	r = e.do(req{host: host, path: callback.RequestURI(), header: map[string]string{"Cookie": "moe_login_state=" + state.Value}})
	session := responseCookie(r, "moe_session")
	if r.status != 303 || r.header.Get("Location") != "/page" || session == nil {
		t.Fatalf("callback: %d %s %v", r.status, r.header.Get("Location"), session)
	}
	logged := cookie(session.Value)
	logged["X-Moe-Role"] = "guest"
	status, out := e.echo(host, "/page", logged)
	headers, _ := out["headers"].(map[string]any)
	if status != 200 || headers["Cookie"] != nil || headers["X-Moe-Role"] != nil {
		t.Fatalf("logged in: %d %v", status, out)
	}
	if r := e.do(req{host: host, path: "/_moe/auth/me", header: cookie(session.Value)}); !strings.Contains(r.body, `"role":"owner"`) {
		t.Errorf("me: %s", r.body)
	}
	// 写请求照样检查 Origin。
	if r := e.do(req{method: "POST", host: host, path: "/x", header: cookie(session.Value)}); r.status != 403 {
		t.Errorf("POST without origin = %d", r.status)
	}
	if r := e.do(req{method: "POST", host: host, path: "/x", header: map[string]string{"Cookie": cookie(session.Value)["Cookie"], "Origin": "https://" + host}}); r.status != 200 {
		t.Errorf("POST with origin = %d", r.status)
	}
	// 另一个用户走同样的流程。
	r = e.do(req{host: host, path: "/_moe/auth/login?return_to=/"})
	state = responseCookie(r, "moe_login_state")
	sso, _ = url.Parse(r.header.Get("Location"))
	r = e.do(req{host: "app.test.local", path: sso.RequestURI(), header: cookie(bob)})
	callback, _ = url.Parse(r.header.Get("Location"))
	r = e.do(req{host: host, path: callback.RequestURI(), header: map[string]string{"Cookie": "moe_login_state=" + state.Value}})
	bobSession := responseCookie(r, "moe_session")
	if bobSession == nil {
		t.Fatalf("bob callback: %d", r.status)
	}
	// access: login 允许任何登录用户；private 才只给成员（判断和 MoEngine App 是同一份代码）。
	if r := e.do(req{host: host, path: "/page", header: cookie(bobSession.Value)}); r.status != 200 {
		t.Errorf("signed-in non-member = %d", r.status)
	}
}

func TestExternalControl(t *testing.T) {
	e := setup(t, withExternal)
	ctx := context.Background()
	get := func() int { s, _ := e.echo("ext-ctl.test.local", "/", nil); return s }
	// core 启动时执行了 start（脚本把后台进程留在自己的会话里）；状态来自 status 命令。
	if get() != 200 || e.manager.Status("ext-ctl").State != supervisor.StateRunning {
		t.Fatalf("not running: %d %+v", get(), e.manager.Status("ext-ctl"))
	}
	if lines, err := e.manager.TailLog("ext-ctl", 5); err != nil || len(lines) != 1 || lines[0] != "line from the daemon" {
		t.Errorf("log_file tail = %v %v", lines, err)
	}
	// core 自己的记录写进 data/logs。
	if lines, _ := os.ReadFile(e.manager.LogPath("ext-ctl")); !strings.Contains(string(lines), "start ok") {
		t.Errorf("control log: %s", lines)
	}

	if err := e.manager.Stop(ctx, "ext-ctl"); err != nil {
		t.Fatal(err)
	}
	if e.manager.Status("ext-ctl").State != supervisor.StateStopped || get() != 502 {
		t.Fatalf("after stop: %d %+v", get(), e.manager.Status("ext-ctl"))
	}
	e.manager.Reload(ctx) // 手动停止后重新扫描不拉起
	if e.manager.Status("ext-ctl").State != supervisor.StateStopped {
		t.Fatal("reload restarted a stopped app")
	}
	if err := e.manager.Start(ctx, "ext-ctl"); err != nil {
		t.Fatal(err)
	}
	e.waitUp("ext-ctl")
	if err := e.manager.Restart(ctx, "ext-ctl"); err != nil {
		t.Fatal(err)
	}
	e.waitUp("ext-ctl")
	e.waitHTTP("ext-ctl.test.local") // status 说进程在，端口可能还没监听
	if get() != 200 {
		t.Fatal("not serving after restart")
	}
	if err := e.manager.SetEnabled(ctx, "ext-ctl", false); err != nil {
		t.Fatal(err)
	}
	if e.manager.Status("ext-ctl").State != supervisor.StateStopped || get() != 503 {
		t.Fatalf("after disable: %d %+v", get(), e.manager.Status("ext-ctl"))
	}
	if err := e.manager.SetEnabled(ctx, "ext-ctl", true); err != nil {
		t.Fatal(err)
	}
	e.waitUp("ext-ctl")
	e.waitHTTP("ext-ctl.test.local")

	// 没有端口、只有脚本。
	if st := e.manager.Status("ext-bare"); st.State != supervisor.StateRunning {
		t.Errorf("ext-bare: %+v", st)
	}
	if r := e.do(req{host: "ext-bare.test.local", path: "/"}); r.status != 421 {
		t.Errorf("an app without a port is routed: %d", r.status)
	}

	// autostart: false：启动时没有执行 start；手动 start 才会。
	if st := e.manager.Status("ext-manual"); st.State != supervisor.StateStopped {
		t.Errorf("ext-manual was started by core: %+v", st)
	}
	if err := e.manager.Start(ctx, "ext-manual"); err != nil {
		t.Fatal(err)
	}
	if st := e.manager.Status("ext-manual"); st.State != supervisor.StateRunning {
		t.Errorf("ext-manual after start: %+v", st)
	}

	// core 退出不停止脚本方式的服务。
	e.manager.Shutdown()
	if conn, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(e.ext.ctl), 2*time.Second); err != nil {
		t.Errorf("the service was stopped with core: %v", err)
	} else {
		conn.Close()
	}
}

func TestExternalConfigErrors(t *testing.T) {
	e := setup(t, withExternal)
	ctx := context.Background()
	// 端口和另一个外部应用、平台冲突。
	writeExternal(t, e.appsDir, "dup", "port: "+strconv.Itoa(e.ext.open)+"\naccess: public\n", map[string]string{})
	writeExternal(t, e.appsDir, "platform", "port: 41000\naccess: public\n", map[string]string{})
	// 只占端口、不代理的程序也参与冲突检查。
	writeExternal(t, e.appsDir, "portonly", "port: "+strconv.Itoa(e.ext.open)+"\n", map[string]string{})
	// 目录里同时有两种配置。
	writeApp(t, e.appsDir, "both", "name: both\n", nil)
	writeExternal(t, e.appsDir, "both", "port: "+strconv.Itoa(freePort(t))+"\naccess: public\n", map[string]string{})
	// 主机名和别的应用重复。
	writeExternal(t, e.appsDir, "samehost", "port: "+strconv.Itoa(freePort(t))+"\naccess: public\nhosts: [api]\n", map[string]string{})
	result := e.manager.Reload(ctx)
	for id, want := range map[string]string{"dup": "already used by the external app", "portonly": "already used by the external app", "platform": "platform", "both": "keep only one", "samehost": "already used by"} {
		if !strings.Contains(result.Errors[id], want) {
			t.Errorf("%s: %q, want %q", id, result.Errors[id], want)
		}
	}
	if r := e.do(req{host: "dup.test.local", path: "/"}); r.status != 421 {
		t.Errorf("conflicting app is routed: %d", r.status)
	}
	// 自动分配避开外部应用的端口。
	if st, _ := e.echo("ext-open.test.local", "/", nil); st != 200 {
		t.Errorf("original external app broke: %d", st)
	}
	if err := e.manager.SetPort(ctx, "api", e.ext.open); err == nil || !strings.Contains(err.Error(), "external app") {
		t.Errorf("SetPort to an external port: %v", err)
	}
	if err := e.manager.SetPort(ctx, "ext-open", 41500); err == nil {
		t.Error("changed the port of an external app")
	}
	// 外部应用的配置写坏时沿用上一次的。
	os.WriteFile(filepath.Join(e.appsDir, "ext-open", "moe_external.yaml"), []byte("port: 1\nbogus: 1\n"), 0o644)
	if r := e.manager.Reload(ctx); r.Errors["ext-open"] == "" {
		t.Error("broken external config not reported")
	}
	if st, _ := e.echo("ext-open.test.local", "/", nil); st != 200 {
		t.Errorf("broken config took the app down: %d", st)
	}
}
