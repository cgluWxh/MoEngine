//go:build !windows

package cli_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"moengine/core/internal/cli"
)

// call 用 client 的 token 直接调接口，返回状态码和响应体。
func call(t *testing.T, client *cli.Client, method, path string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, client.Config.Server+path, nil)
	req.Header.Set("Authorization", "Bearer "+client.Config.Token)
	res, err := http.DefaultClient.Do(req)
	must(t, err)
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(body)
}

func deployOptions(dir string) cli.DeployOptions {
	return cli.DeployOptions{Dir: dir, Upload: true, Yes: true}
}

func project(t *testing.T, name, extra string) string {
	dir := t.TempDir()
	write(t, dir, map[string]string{"moe.yaml": "name: " + name + "\nstatic: .\n" + extra, "index.html": name})
	return dir
}

func TestOwners(t *testing.T) {
	origin, core := startPlatform(t)
	ctx := context.Background()
	for name, admin := range map[string]bool{"boss": true, "ann": false, "bob": false} {
		_, err := core.Auth.CreateUser(ctx, name, "password-123", admin)
		must(t, err)
	}
	boss, bossOut := login(t, core, origin, "boss")
	ann, annOut := login(t, core, origin, "ann")
	bob, bobOut := login(t, core, origin, "bob")
	apps := func(c *cli.Client, out *buffer) string {
		t.Helper()
		must(t, c.Apps(ctx))
		return out.take()
	}
	deployUpload := func(c *cli.Client, dir string) error {
		return c.Deploy(ctx, cli.DeployOptions{Dir: dir, Upload: true, Yes: true})
	}

	// 第一次部署一个新名字，就归部署的人（管理员也一样）；之后改成没有 owner，当作平台自己的 App 来测。
	must(t, deployUpload(boss, project(t, "site", "")))
	must(t, deployUpload(ann, project(t, "annsite", "")))
	bossOut.take()
	annOut.take()
	if owner, _ := core.Access.Owner(ctx, "site"); owner == 0 {
		t.Error("the app an administrator deployed first has no owner")
	}
	must(t, core.Access.SetOwner(ctx, "site", 0))
	// listed 返回 apps 命令输出里每行第一列和第二列（App 和 owner）。
	listed := func(c *cli.Client, out *buffer) map[string]string {
		m := map[string]string{}
		for i, line := range strings.Split(strings.TrimSpace(apps(c, out)), "\n") {
			if f := strings.Fields(line); i > 0 && len(f) > 1 {
				m[f[0]] = f[1]
			}
		}
		return m
	}
	if got := listed(ann, annOut); len(got) != 1 || got["annsite"] != "ann" {
		t.Errorf("ann's list: %v", got)
	}
	if got := listed(boss, bossOut); len(got) != 2 || got["annsite"] != "ann" || got["site"] != "-" {
		t.Errorf("boss's list: %v", got)
	}
	if got := listed(bob, bobOut); len(got) != 0 {
		t.Errorf("bob sees apps: %v", got)
	}

	// 别人的 App：不能管，不能覆盖，看不到它存在；管理员的操作不受影响。
	for _, path := range []string{"/restart", "/enable", "/disable", "/logs", "/deploys", "/cron", "/access", "/owner"} {
		method := http.MethodPost
		if path == "/logs" || path == "/deploys" || path == "/cron" {
			method = http.MethodGet
		}
		if status, body := call(t, ann, method, "/api/v1/apps/site"+path); status != 404 && !(path == "/owner" || path == "/access") {
			t.Errorf("ann %s site%s = %d %s", method, path, status, body)
		}
	}
	if status, _ := call(t, ann, http.MethodDelete, "/api/v1/apps/site?confirm=site"); status != 404 {
		t.Errorf("ann deleted the platform's app: %d", status)
	}
	if err := deployUpload(ann, project(t, "site", "")); err == nil || !strings.Contains(err.Error(), "already taken") {
		t.Errorf("ann deployed over site: %v", err)
	}
	if err := deployUpload(bob, project(t, "annsite", "")); err == nil || !strings.Contains(err.Error(), "already taken") {
		t.Errorf("bob deployed over annsite: %v", err)
	}
	if status, _ := call(t, ann, http.MethodPut, "/api/v1/apps/site/access"); status != 404 {
		t.Errorf("ann changed the access of site: %d", status)
	}
	if status, _ := call(t, ann, http.MethodPost, "/api/v1/apps/site/members"); status != 404 {
		t.Errorf("ann added a member to site: %d", status)
	}
	if status, _ := call(t, ann, http.MethodPost, "/api/v1/admin/reload-apps"); status != 403 {
		t.Errorf("ann reloaded apps: %d", status)
	}
	if status, _ := call(t, ann, http.MethodPut, "/api/v1/apps/annsite/owner"); status != 403 {
		t.Errorf("ann changed an owner: %d", status)
	}

	// ann 管自己的 App：启用/禁用、访问、成员、部署记录；别人看不到这次部署。
	must(t, ann.Action(ctx, "annsite", "disable"))
	must(t, ann.Action(ctx, "annsite", "enable"))
	must(t, ann.Access(ctx, "annsite", "login", []string{"bob"}, nil))
	_, body := call(t, ann, http.MethodGet, "/api/v1/apps/annsite/deploys")
	var history struct{ Deploys []struct{ ID int64 } }
	must(t, json.Unmarshal([]byte(body), &history))
	if len(history.Deploys) != 1 {
		t.Fatalf("deploys = %s", body)
	}
	deployPath := "/api/v1/deploys/" + strconv.FormatInt(history.Deploys[0].ID, 10)
	if status, _ := call(t, ann, http.MethodGet, deployPath); status != 200 {
		t.Errorf("owner reads her deploy: %d", status)
	}
	if status, _ := call(t, bob, http.MethodGet, deployPath); status != 404 {
		t.Errorf("bob reads ann's deploy: %d", status)
	}
	if status, _ := call(t, boss, http.MethodGet, deployPath); status != 200 {
		t.Errorf("admin reads it: %d", status)
	}
	if status, _ := call(t, ann, http.MethodGet, "/api/v1/git-key"); status == 403 || status == 404 {
		t.Errorf("git key: %d", status) // 公钥不是秘密，任何登录用户都能看（没有密钥时是 400）
	}

	// 外部应用只有管理员能碰。
	external := filepath.Join(filepath.Dir(core.Apps.Get("site").Dir), "..", "ext")
	must(t, os.MkdirAll(external, 0o755))
	must(t, os.WriteFile(filepath.Join(external, "moe_external.yaml"), []byte("port: 9\naccess: public\n"), 0o644))
	core.Apps.Reload(ctx)
	if core.Apps.Get("ext") == nil {
		t.Fatal("external app not loaded")
	}
	if status, _ := call(t, ann, http.MethodPost, "/api/v1/apps/ext/disable"); status != 404 {
		t.Errorf("ann disabled an external app: %d", status)
	}
	if err := deployUpload(ann, project(t, "ext", "")); err == nil || !strings.Contains(err.Error(), "already taken") {
		t.Errorf("ann deployed over an external app: %v", err)
	}
	if status, _ := call(t, boss, http.MethodDelete, "/api/v1/apps/ext?confirm=ext"); status != 409 {
		t.Errorf("deleting an external app: %d", status)
	}
	must(t, boss.Action(ctx, "ext", "disable"))
	if status, _ := call(t, ann, http.MethodPut, "/api/v1/apps/ext/owner"); status != 403 {
		t.Errorf("owner of an external app: %d", status)
	}

	// 管理员转移 owner：ann 失去，bob 得到；--none 变回平台的 App。
	must(t, boss.SetOwner(ctx, "annsite", "bob"))
	if status, _ := call(t, ann, http.MethodGet, "/api/v1/apps/annsite/logs"); status != 404 {
		t.Errorf("former owner: %d", status)
	}
	if status, _ := call(t, bob, http.MethodGet, "/api/v1/apps/annsite/logs"); status != 200 {
		t.Errorf("new owner: %d", status)
	}
	must(t, boss.SetOwner(ctx, "annsite", ""))
	if status, _ := call(t, bob, http.MethodGet, "/api/v1/apps/annsite/logs"); status != 404 {
		t.Errorf("after clearing the owner: %d", status)
	}
	must(t, boss.SetOwner(ctx, "annsite", "ann"))

	// 删除：必须确认；清掉代码、数据、KV 和文件、各处记录；名字释放后别人可以再用。
	must(t, deployUpload(ann, project(t, "tmpapp", "")))
	root := filepath.Dir(filepath.Dir(filepath.Dir(core.Apps.Get("tmpapp").Dir)))
	data := []string{filepath.Join(root, "data", "apps", "tmpapp"), filepath.Join(root, "data", "moe", "tmpapp")}
	for _, dir := range data {
		must(t, os.MkdirAll(dir, 0o755))
		must(t, os.WriteFile(filepath.Join(dir, "x"), []byte("user data"), 0o644))
	}
	must(t, os.WriteFile(core.Apps.LogPath("tmpapp"), []byte("log\n"), 0o644))
	if err := ann.Delete(ctx, "tmpapp", "wrong"); err == nil {
		t.Error("deleted without a matching confirmation")
	}
	if status, _ := call(t, ann, http.MethodDelete, "/api/v1/apps/tmpapp"); status != 400 {
		t.Errorf("delete without confirm = %d", status)
	}
	must(t, ann.Delete(ctx, "tmpapp", "tmpapp"))
	if core.Apps.Get("tmpapp") != nil || core.Apps.AppDirExists("tmpapp") {
		t.Error("app not removed")
	}
	for _, path := range append(data, core.Apps.LogPath("tmpapp")) {
		if _, err := os.Stat(path); err == nil {
			t.Errorf("%s was not deleted", path)
		}
	}
	if status, _ := call(t, boss, http.MethodGet, "/api/v1/apps/tmpapp/deploys"); status != 200 {
		t.Errorf("deploys of a deleted app: %d", status)
	} else if _, body := call(t, boss, http.MethodGet, "/api/v1/apps/tmpapp/deploys"); strings.Contains(body, `"id"`) {
		t.Errorf("deploy records left: %s", body)
	}
	if owner, _ := core.Access.Owner(ctx, "tmpapp"); owner != 0 {
		t.Error("owner record left")
	}
	must(t, deployUpload(bob, project(t, "tmpapp", ""))) // 名字释放了

	// 第一次部署失败：名字还是 ann 的，可以重试或删除。
	if err := deployUpload(ann, project(t, "flaky", "build: exit 3\n")); err == nil {
		t.Fatal("broken build succeeded")
	}
	if owner, _ := core.Access.Owner(ctx, "flaky"); owner == 0 {
		t.Error("the claim was lost after a failed first deploy")
	}
	if err := deployUpload(bob, project(t, "flaky", "")); err == nil || !strings.Contains(err.Error(), "already taken") {
		t.Errorf("bob took ann's claimed name: %v", err)
	}
	must(t, ann.Delete(ctx, "flaky", "flaky"))
	if owner, _ := core.Access.Owner(ctx, "flaky"); owner != 0 {
		t.Error("claim not released by delete")
	}
}
