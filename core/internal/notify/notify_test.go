package notify

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type invocation struct {
	app, path string
	user      int64
	message   map[string]any
}

type fakeApps struct {
	mu    sync.Mutex
	calls []invocation
	err   error
}

func (f *fakeApps) List() []AppInfo {
	return []AppInfo{
		{ID: "notes", Name: "笔记", Notify: true, Inbound: []Declaration{{AppID: "notes", Prefix: "nk ", Path: "/api/inbound"}}},
		{ID: "chat", Name: "聊天", Notify: true, Inbound: []Declaration{{AppID: "chat", Path: "/inbound", Fallback: true}}},
		{ID: "silent", Name: "静音"}, // 没有声明 notify: true，不是通知来源
	}
}

func (f *fakeApps) Invoke(_ context.Context, app, path string, user int64, message []byte) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return "", f.err
	}
	var decoded map[string]any
	json.Unmarshal(message, &decoded)
	f.calls = append(f.calls, invocation{app, path, user, decoded})
	return app + ":" + decoded["text"].(string), nil
}

var ctx = context.Background()

func newService(t *testing.T, config Config, polling bool) (*Service, *fakeApps) {
	t.Helper()
	apps := &fakeApps{}
	s, err := New(Options{
		Database: filepath.Join(t.TempDir(), "services.sqlite"), Config: config, Apps: apps, Polling: polling,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Stop)
	return s, apps
}

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

func register(t *testing.T, s *Service, user int64, channel, endpoint string) string {
	t.Helper()
	item, err := s.registerEndpoint(ctx, user, "moengine-console", channel, channel, []byte(endpoint), "default")
	if err != nil {
		t.Fatal(err)
	}
	return item["id"].(string)
}

// waitFor 等后台任务达到某个状态。
func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !done(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for " + what)
		}
	}
}

func TestDeclaredRoutesAndDispatch(t *testing.T) {
	s, apps := newService(t, Config{}, false)
	id := register(t, s, 7, "wechat", `{"openid":"o-7"}`)
	routes := func() []string {
		var list []string
		for _, r := range must(s.listRoutes(ctx, 7, id)) {
			list = append(list, r.str("prefix")+"|"+r.str("target_app_id")+"|"+r.str("handler_name"))
		}
		slices.Sort(list)
		return list
	}
	want := []string{"nk |notes|/api/inbound", "|chat|/inbound"}
	slices.Sort(want)
	if got := routes(); !slices.Equal(got, want) {
		t.Fatalf("routes: %q", got)
	}
	send := func(external, text string) string {
		return must(s.dispatch(ctx, inboundMessage{endpointID: id, channel: "wechat", externalID: external, text: text}))
	}
	// 前缀匹配并去掉前缀；没匹配的走 fallback；同一条消息只处理一次。
	if got := send("1", "nk buy milk"); got != "notes:buy milk" {
		t.Fatalf("prefix route: %q", got)
	}
	if got := send("2", "hello"); got != "chat:hello" {
		t.Fatalf("fallback route: %q", got)
	}
	if got := send("2", "hello"); got != "" || len(apps.calls) != 2 || apps.calls[0].user != 7 {
		t.Fatalf("duplicate: %q %v", got, apps.calls)
	}
	// 重复声明和重复登记都不会多建。
	if err := s.ensureDeclaredRoutes(ctx); err != nil {
		t.Fatal(err)
	}
	if again := register(t, s, 7, "wechat", `{"openid":"o-7"}`); again != id || len(routes()) != 2 {
		t.Fatalf("duplicated: %s %v", again, routes())
	}
}

func TestFailedInboundIsRecorded(t *testing.T) {
	s, apps := newService(t, Config{}, false)
	id := register(t, s, 7, "wechat", `{"openid":"o"}`)
	apps.err = errors.New("app is down")
	if _, err := s.dispatch(ctx, inboundMessage{endpointID: id, channel: "wechat", externalID: "x", text: "hi"}); err == nil {
		t.Fatal("expected an error")
	}
	r := must(queryOne(ctx, s.db, `SELECT status, error FROM inbound_receipts`))
	if r.str("status") != "failed" || r.str("error") != "app is down" {
		t.Fatalf("receipt: %v", r)
	}
}

func TestRoutesAndPreferences(t *testing.T) {
	s, _ := newService(t, Config{}, false)
	inbound := register(t, s, 7, "wechat", `{"openid":"o"}`)
	if _, err := s.createRoute(ctx, 7, inbound, routeSpec{prefix: "x", appID: "notes", path: "/not-declared"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("undeclared path: %v", err)
	}
	if _, err := s.createRoute(ctx, 8, inbound, routeSpec{prefix: "x", appID: "notes", path: "/api/inbound"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another user's endpoint: %v", err)
	}

	phone := register(t, s, 7, "webpush", `{"endpoint":"https://push.example/a"}`)
	// 只给 outbound endpoint 排投递。
	count := func(app string) int {
		item := must(s.Send(ctx, 7, app, "", "b", nil))
		return len(item["deliveries"].([]row))
	}
	if count("notes") != 1 {
		t.Fatal("expected one delivery")
	}
	if _, err := s.replacePreferences(ctx, 7, "notes", map[string]any{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("incomplete preferences: %v", err)
	}
	must(s.replacePreferences(ctx, 7, "default", map[string]any{phone: false}))
	must(s.replacePreferences(ctx, 7, "notes", map[string]any{phone: true}))
	if count("notes") != 1 || count("chat") != 0 {
		t.Fatal("preferences are not applied")
	}
	_, sources, err := s.deliverySettings(ctx, 7)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, item := range sources {
		order = append(order, item.AppID)
	}
	if !slices.Equal(order, []string{"default", "notes", "chat", ChatSource}) || sources[2].Endpoints[phone] || sources[3].Deletable || sources[3].Endpoints[phone] {
		t.Fatalf("sources: %v %+v", order, sources)
	}
	if err := s.deletePreferences(ctx, 7, "notes"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("installed app preferences: %v", err)
	}
}

func TestChatNotification(t *testing.T) {
	s, _ := newService(t, Config{}, false)
	for range 2 {
		if err := s.SendChat(ctx, 7, "event", "标题", "任务已完成", "/console/workbench"); err != nil {
			t.Fatal(err)
		}
	}
	history := must(s.history(ctx, 7, 10))
	if len(history) != 1 || history[0]["title"] != "AI Chat: 标题" {
		t.Fatal(history)
	}
	if _, err := s.Send(ctx, 7, ChatSource, "伪造", "消息", nil); err == nil {
		t.Fatal("reserved source")
	}
}

func TestSendAndQuickEndpoint(t *testing.T) {
	s, _ := newService(t, Config{}, false)
	item := must(s.Send(ctx, 7, "notes", "提醒", "喝水", nil))
	if item["title"] != "笔记: 提醒" {
		t.Fatalf("title: %v", item["title"])
	}
	quick := must(s.quickEndpoint(ctx, 7))
	token := quick["token"].(string)
	if !strings.HasPrefix(token, "mqp_") || quick["path"] != "/api/push/"+token {
		t.Fatalf("quick endpoint: %v", quick)
	}
	must(s.sendQuick(ctx, token, "default", "Ping", "pong", nil))
	if len(must(s.history(ctx, 7, 10))) != 2 {
		t.Fatal("history")
	}
	must(s.rotateQuickEndpoint(ctx, 7))
	if _, err := s.sendQuick(ctx, token, "default", "", "b", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old token: %v", err)
	}
	// 14 天后清理。
	if err := s.purge(ctx, time.Now().Add(15*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if len(must(s.history(ctx, 7, 10))) != 0 {
		t.Fatal("not purged")
	}
}

func TestDeliveryRetriesAndGivesUp(t *testing.T) {
	status := 500
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) }))
	defer server.Close()
	s, _ := newService(t, Config{VAPIDPrivate: testSenderPrivate}, false)
	id := register(t, s, 7, "webpush", `{"endpoint":"`+server.URL+`","keys":{"p256dh":"`+testReceiverPublic+`","auth":"`+testAuth+`"}}`)
	must(s.Send(ctx, 7, "default", "t", "b", nil))

	now := time.Now()
	attempt := func() row {
		t.Helper()
		d := must(s.claim(ctx, now))
		if d == nil {
			t.Fatal("nothing to claim")
		}
		if err := s.deliver(ctx, d); err != nil {
			t.Fatal(err)
		}
		return must(queryOne(ctx, s.db, `SELECT * FROM notification_deliveries`))
	}
	for i := 1; i <= 4; i++ {
		r := attempt()
		if r.str("status") != "retrying" || r.int("attempt_count") != int64(i) {
			t.Fatalf("attempt %d: %v", i, r)
		}
		now = now.Add(2 * time.Hour)
	}
	if r := attempt(); r.str("status") != "failed" || r["next_attempt_at"] != nil {
		t.Fatalf("after all retries: %v", r)
	}

	// 订阅失效：直接失败并停用 endpoint。
	status = http.StatusGone
	must(s.Send(ctx, 7, "default", "t", "b", nil))
	now = time.Now().Add(time.Second)
	if err := s.deliver(ctx, must(s.claim(ctx, now))); err != nil {
		t.Fatal(err)
	}
	if must(s.endpointByID(ctx, 7, id))["enabled"] != false {
		t.Fatal("endpoint still enabled")
	}
}

func TestInterruptedDeliveryIsRetried(t *testing.T) {
	s, _ := newService(t, Config{}, false)
	register(t, s, 7, "wecom", `{"user_id":"u"}`)
	must(s.Send(ctx, 7, "default", "t", "b", nil))
	must(s.claim(ctx, time.Now())) // 进程在发送途中退出
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	// 没有配置企业微信，重新认领后永久失败。
	waitFor(t, "delivery", func() bool {
		return must(queryOne(ctx, s.db, `SELECT status FROM notification_deliveries`)).str("status") == "failed"
	})
}

func TestWeCom(t *testing.T) {
	tokens, sent := 0, []map[string]any{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/cgi-bin/gettoken" {
			tokens++
			writeJSON(w, 200, map[string]any{"errcode": 0, "access_token": "t", "expires_in": 7200})
			return
		}
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		sent = append(sent, body)
		if len(sent) == 1 {
			writeJSON(w, 200, map[string]any{"errcode": 42001, "errmsg": "expired"})
			return
		}
		writeJSON(w, 200, map[string]any{"errcode": 0, "msgid": "m1"})
	}))
	defer server.Close()
	s, _ := newService(t, Config{WeComCorpID: "c", WeComCorpSecret: "s", WeComAgentID: 1}, false)
	driver := &weCom{service: s, apiBase: server.URL}
	result, err := driver.deliver(ctx, []byte(`{"user_id":"zhang"}`), notification{appID: "notes", appName: "笔记", body: "<b>"})
	if err != nil || result.messageID != "m1" || tokens != 2 {
		t.Fatalf("deliver: %v %+v tokens=%d", err, result, tokens)
	}
	if got := sent[1]["text"].(map[string]any)["content"]; got != "笔记: <b>" || sent[1]["touser"] != "zhang" {
		t.Fatalf("message: %v", sent[1])
	}
}

// botServer 是假的 Telegram / iLink：updates 里的内容在下一次长轮询返回，发出的消息进 sent。
type botServer struct {
	*httptest.Server
	updates chan any
	sent    chan string
}

func newBotServer(t *testing.T) *botServer {
	b := &botServer{updates: make(chan any, 10), sent: make(chan string, 20)}
	poll := func(r *http.Request) []any {
		select {
		case update := <-b.updates:
			return []any{update}
		case <-r.Context().Done():
		case <-time.After(100 * time.Millisecond):
		}
		return []any{}
	}
	b.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		switch {
		case strings.HasSuffix(r.URL.Path, "/getMe"):
			writeJSON(w, 200, map[string]any{"ok": true, "result": map[string]any{"id": 42, "username": "moe_bot"}})
		case strings.HasSuffix(r.URL.Path, "/getUpdates"):
			writeJSON(w, 200, map[string]any{"ok": true, "result": poll(r)})
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			b.sent <- body["text"].(string)
			writeJSON(w, 200, map[string]any{"ok": true})
		case r.URL.Path == "/ilink/bot/getupdates":
			if r.Header.Get("Authorization") != "Bearer ilink-token" || r.Header.Get("AuthorizationType") != "ilink_bot_token" {
				w.WriteHeader(401)
				return
			}
			writeJSON(w, 200, map[string]any{"ret": 0, "get_updates_buf": "c", "msgs": poll(r)})
		case r.URL.Path == "/ilink/bot/sendmessage":
			msg := body["msg"].(map[string]any)
			item := msg["item_list"].([]any)[0].(map[string]any)
			b.sent <- item["text_item"].(map[string]any)["text"].(string)
			writeJSON(w, 200, map[string]any{"ret": 0})
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(b.Close)
	return b
}

func (b *botServer) expect(t *testing.T, contains string) {
	t.Helper()
	select {
	case text := <-b.sent:
		if !strings.Contains(text, contains) {
			t.Fatalf("sent %q, want %q", text, contains)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("nothing sent, want %q", contains)
	}
}

func TestTelegram(t *testing.T) {
	bot := newBotServer(t)
	s, apps := newService(t, Config{TelegramAPIBase: bot.URL}, true)
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	bind := must(s.telegram.issueBindCode(ctx, "123:abc", 7, "手机"))
	update := func(id, message int, text string) any {
		return map[string]any{"update_id": id, "message": map[string]any{"message_id": message, "chat": map[string]any{"id": 5550001111}, "text": text}}
	}
	bot.updates <- update(1, 10, bind["code"].(string))
	bot.expect(t, "绑定成功")

	items := must(s.listEndpoints(ctx, 7))
	endpoint := items[0]["endpoint"].(map[string]any)
	if len(items) != 1 || endpoint["bot_token"] != hidden || endpoint["bot_username"] != "moe_bot" {
		t.Fatalf("endpoints: %v", items)
	}
	bot.updates <- update(2, 11, "nk milk")
	bot.expect(t, "notes:milk")
	if got := apps.calls[0].message; got["sender_id"] != "5550001111" || got["external_message_id"] != "11" {
		t.Fatalf("message: %v", got)
	}
	// 投递走同一个 bot。
	must(s.Send(ctx, 7, "default", "标题", "正文", nil))
	bot.expect(t, "*标题*\n\n正文")

	s.telegram.removeUser(7, "123:abc")
	if len(s.telegram.bots) != 0 {
		t.Fatal("bot not removed")
	}
}

func TestILink(t *testing.T) {
	bot := newBotServer(t)
	s, _ := newService(t, Config{}, true)
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	id, created, err := s.ilink.add(ctx, ilinkEndpoint{BotUserID: "u@im", Token: "ilink-token", BaseURL: bot.URL, AccountID: "a"}, 7, "微信")
	if err != nil || !created {
		t.Fatal(err, created)
	}
	if err := s.ensureRoutes(ctx, id); err != nil {
		t.Fatal(err)
	}
	// 还没有来信时没有会话上下文，消息先暂存。
	if result := must(s.ilink.send(ctx, "u@im", "earlier")); result["cached"] != true {
		t.Fatalf("send: %v", result)
	}
	update := func(id int, text string) any {
		return map[string]any{"message_type": 1, "message_id": id, "from_user_id": "someone", "context_token": "ctx",
			"item_list": []any{map[string]any{"text_item": map[string]any{"text": text}}}}
	}
	bot.updates <- update(9007199254740993, "1")
	bot.expect(t, "有 1 条未即时送达的提醒\n\nearlier")
	bot.updates <- update(9007199254740995, "hello")
	bot.expect(t, "chat:hello")
	r := must(queryOne(ctx, s.db, `SELECT external_message_id FROM inbound_receipts`))
	if r.str("external_message_id") != "9007199254740995" {
		t.Fatalf("message id: %v", r)
	}
	// 快过期时提醒一次。
	later := time.Now().Add(48 * time.Hour)
	s.ilink.promptRenewals(ctx, later)
	bot.expect(t, "请回复 1 续期")
	s.ilink.promptRenewals(ctx, later)
	if len(bot.sent) != 0 {
		t.Fatal("prompted twice")
	}
}

func TestRenewalTime(t *testing.T) {
	at := func(day, hour int) time.Time { return time.Date(2026, 3, day, hour, 30, 0, 0, time.Local) }
	exact := func(day, hour int) time.Time { return time.Date(2026, 3, day, hour, 0, 0, 0, time.Local) }
	for _, c := range []struct{ last, want time.Time }{
		{at(1, 14), at(2, 12)},
		{at(1, 1), exact(1, 21)}, // 23 点以后：当天 21 点
		{at(1, 5), exact(1, 21)}, // 凌晨：前一天 21 点
		{at(1, 10), at(2, 8)},    // 8 点以后不用改
	} {
		if got := renewalTime(c.last); !got.Equal(c.want) {
			t.Errorf("renewalTime(%v) = %v, want %v", c.last, got, c.want)
		}
	}
}

func TestPollingDisabled(t *testing.T) {
	bot := newBotServer(t)
	s, _ := newService(t, Config{TelegramAPIBase: bot.URL}, false)
	must(s.telegram.issueBindCode(ctx, "123:abc", 7, "d"))
	if s.telegram.bots["123:abc"].cancel != nil {
		t.Fatal("polling although disabled")
	}
}

func TestMigrate(t *testing.T) {
	dir := t.TempDir()
	engine := filepath.Join(dir, "engine.db")
	old := must(sql.Open("sqlite", engine))
	must(old.Exec(schema))
	now := time.Now().Unix()
	must(old.Exec(`INSERT INTO notification_endpoints(id, user_id, channel, capabilities_json, endpoint_json, created_at)
		VALUES ('e1', 5, 'wechat', '["inbound"]', '{"openid":"o"}', ?)`, now))
	for _, r := range [][3]string{{"r1", "notekit", "rpost"}, {"r2", "localtest", "message"}} {
		must(old.Exec(`INSERT INTO inbound_routes(id, endpoint_id, prefix, target_app_id, handler_name, created_at, updated_at)
			VALUES (?, 'e1', ?, ?, ?, ?, ?)`, r[0], r[0]+" ", r[1], r[2], now, now))
	}
	must(old.Exec(`INSERT INTO notifications(id, user_id, app_id, title, body, created_at) VALUES ('n1', 5, 'default', 't', 'b', ?)`, now))
	must(old.Exec(`INSERT INTO notification_deliveries(id, notification_id, endpoint_id, status, created_at, updated_at)
		VALUES ('d1', 'n1', 'e1', 'pending', ?, ?)`, now, now))
	old.Close()

	target := filepath.Join(dir, "services.sqlite")
	counts := must(Migrate(ctx, engine, target))
	if counts["inbound_routes"] != 1 || counts["inbound_routes_dropped"] != 1 || counts["deliveries_skipped"] != 1 {
		t.Fatalf("counts: %v", counts)
	}
	db := must(openDB(target))
	defer db.Close()
	route := must(queryOne(ctx, db, `SELECT handler_name FROM inbound_routes`))
	delivery := must(queryOne(ctx, db, `SELECT status FROM notification_deliveries`))
	if route.str("handler_name") != "/api/inbound/rpost" || delivery.str("status") != "skipped" {
		t.Fatal(route, delivery)
	}
	if _, err := Migrate(ctx, engine, target); err == nil {
		t.Fatal("migrated twice")
	}
}
