package cron

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"moengine/core/internal/manifest"
	"moengine/core/internal/store"
)

type hit struct {
	path, body, trigger, scheduled, name string
}

type fakeTarget struct {
	mu     sync.Mutex
	addr   string
	down   bool
	paused bool
	status int
	hits   []hit
	logs   []string
}

func (f *fakeTarget) Backend(string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.addr, !f.down
}

func (f *fakeTarget) Paused(string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.paused
}

func (f *fakeTarget) setPaused(v bool) {
	f.mu.Lock()
	f.paused = v
	f.mu.Unlock()
}

func (f *fakeTarget) Log(_, text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logs = append(f.logs, text)
}

func (f *fakeTarget) snapshot() ([]hit, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]hit(nil), f.hits...), append([]string(nil), f.logs...)
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time  { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) set(t time.Time) { c.mu.Lock(); c.t = t; c.mu.Unlock() }

func setup(t *testing.T) (*Store, *Runner, *fakeTarget, *clock) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "core.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	target := &fakeTarget{status: 200}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		target.mu.Lock()
		target.hits = append(target.hits, hit{r.URL.Path, string(body), r.Header.Get("X-Moe-Trigger"), r.Header.Get("X-Moe-Scheduled-At"), r.Header.Get("X-Moe-Cron-Name")})
		status := target.status
		target.mu.Unlock()
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	target.addr = strings.TrimPrefix(srv.URL, "http://")
	clk := &clock{t: time.Date(2026, 12, 15, 9, 0, 30, 0, time.UTC)}
	s := NewStore(db.DB(), "Asia/Shanghai")
	s.now = clk.now
	r := NewRunner(s, target, slog.New(slog.NewTextHandler(io.Discard, nil)))
	return s, r, target, clk
}

// step 推进时钟并执行一轮，等待本轮触发的任务结束。
func step(r *Runner, clk *clock, t time.Time) {
	clk.set(t)
	r.poll(context.Background())
	r.wg.Wait()
}

func TestReconcile(t *testing.T) {
	s, _, _, _ := setup(t)
	ctx := context.Background()
	crons := []manifest.Cron{
		{Name: "nightly", Schedule: "0 3 * * *", Path: "/api/cleanup"},
		{Schedule: "*/5 * * * *", TZ: "UTC", Path: "/api/poll"},
	}
	if err := s.Reconcile(ctx, "notes", crons); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Put(ctx, "notes", Spec{Key: "runtime", At: ptr(time.Now().Add(time.Hour)), Path: "/x"}); err != nil {
		t.Fatal(err)
	}
	jobs, _ := s.List(ctx, "notes")
	if len(jobs) != 3 {
		t.Fatalf("jobs = %d", len(jobs))
	}
	var nightly Job
	for _, j := range jobs {
		if j.Key == "nightly" {
			nightly = j
		}
	}
	// 没写 tz 用平台默认时区：上海 03:00 = UTC 19:00。
	if nightly.TZ != "Asia/Shanghai" || nightly.NextRunAt.UTC() != time.Date(2026, 12, 15, 19, 0, 0, 0, time.UTC) {
		t.Errorf("nightly = %+v next %v", nightly, nightly.NextRunAt.UTC())
	}
	// 暂停状态在再次协调后保留；删掉的 yaml 条目被删除；运行时任务不动。
	s.SetEnabled(ctx, "notes", nightly.ID, false)
	if err := s.Reconcile(ctx, "notes", crons[:1]); err != nil {
		t.Fatal(err)
	}
	jobs, _ = s.List(ctx, "notes")
	if len(jobs) != 2 || jobs[0].Key != "nightly" || jobs[0].Enabled || jobs[1].Key != "runtime" {
		t.Errorf("after reconcile: %+v", jobs)
	}
	// 改 schedule 会重新计算下次运行。
	crons[0].Schedule = "0 4 * * *"
	s.Reconcile(ctx, "notes", crons[:1])
	j, _ := s.Get(ctx, "notes", nightly.ID)
	if j.Schedule != "0 4 * * *" || j.NextRunAt.UTC().Hour() != 20 {
		t.Errorf("schedule change: %+v", j)
	}
	if err := s.Delete(ctx, "notes", nightly.ID); err != ErrNotFound {
		t.Errorf("deleting manifest job: %v", err)
	}
}

func ptr(t time.Time) *time.Time { return &t }

func TestSpecValidation(t *testing.T) {
	s, _, _, _ := setup(t)
	ctx := context.Background()
	at := time.Now().Add(time.Hour)
	for _, sp := range []Spec{
		{Path: "/x"},
		{At: &at, Schedule: "* * * * *", TZ: "UTC", Path: "/x"},
		{Schedule: "* * * * *", Path: "/x"},
		{At: &at, Path: "x"},
		{At: &at, Path: "/x", Payload: json.RawMessage(`{bad`)},
		{At: &at, Path: "/x", Key: "has space"},
		{Schedule: "0 0 31 2 *", TZ: "UTC", Path: "/x"},
	} {
		if _, err := s.Put(ctx, "a", sp); err == nil {
			t.Errorf("accepted %+v", sp)
		}
	}
	// 同名替换。
	j1, _ := s.Put(ctx, "a", Spec{Key: "remind:1", At: &at, Path: "/x", Payload: json.RawMessage(`{"n":1}`)})
	j2, _ := s.Put(ctx, "a", Spec{Key: "remind:1", Schedule: "0 9 * * *", TZ: "Asia/Shanghai", Path: "/y"})
	if j1.ID != j2.ID || j2.RunAt != nil || j2.Path != "/y" || j2.Payload != nil {
		t.Errorf("replace: %+v -> %+v", j1, j2)
	}
	// 不同 App 的同名任务互不影响。
	j3, _ := s.Put(ctx, "b", Spec{Key: "remind:1", At: &at, Path: "/x"})
	if j3.ID == j1.ID {
		t.Error("jobs shared across apps")
	}
}

func TestPeriodic(t *testing.T) {
	s, r, target, clk := setup(t)
	ctx := context.Background()
	s.Reconcile(ctx, "notes", []manifest.Cron{{Name: "tick", Schedule: "*/10 * * * *", TZ: "UTC", Path: "/api/tick"}})
	base := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)

	step(r, clk, base.Add(9*time.Minute))
	step(r, clk, base.Add(10*time.Minute+2*time.Second))
	step(r, clk, base.Add(10*time.Minute+3*time.Second)) // 同一次不重复触发
	hits, _ := target.snapshot()
	if len(hits) != 1 || hits[0].path != "/api/tick" || hits[0].trigger != "cron" || hits[0].scheduled != "2026-12-15T09:10:00Z" || hits[0].body != "{}" || hits[0].name != "tick" {
		t.Fatalf("hits = %+v", hits)
	}
	// 停机 1 小时：错过的不补跑，直接排到下一次。
	step(r, clk, base.Add(75*time.Minute))
	hits, logs := target.snapshot()
	jobs, _ := s.List(ctx, "notes")
	if len(hits) != 1 || jobs[0].NextRunAt.UTC() != base.Add(80*time.Minute) || !strings.Contains(strings.Join(logs, "\n"), "missed") {
		t.Errorf("missed run: hits=%d next=%v logs=%v", len(hits), jobs[0].NextRunAt, logs)
	}
	// 连续 5 次失败后停用。
	target.mu.Lock()
	target.status = 500
	target.mu.Unlock()
	for i := 0; i < 6; i++ {
		step(r, clk, base.Add(time.Duration(80+10*i)*time.Minute+time.Second))
	}
	hits, logs = target.snapshot()
	j, _ := s.Get(ctx, "notes", jobs[0].ID)
	if len(hits) != 6 || j.Enabled || j.Failures != 5 || j.LastStatus != "500 Internal Server Error" || !strings.Contains(logs[len(logs)-1], "disabled") {
		t.Errorf("auto-disable: hits=%d job=%+v", len(hits), j)
	}
	// 恢复后清零。
	j, _ = s.SetEnabled(ctx, "notes", j.ID, true)
	if !j.Enabled || j.Failures != 0 || !j.NextRunAt.After(clk.now()) {
		t.Errorf("re-enable: %+v", j)
	}
}

func TestOneOff(t *testing.T) {
	s, r, target, clk := setup(t)
	ctx := context.Background()
	base := clk.now()
	j, err := s.Put(ctx, "notes", Spec{Key: "remind:42", At: ptr(base.Add(time.Minute)), Path: "/api/remind", Payload: json.RawMessage(`{"node":42}`)})
	if err != nil {
		t.Fatal(err)
	}
	// 平台停了 3 小时：24 小时内的一次性任务照样补跑，成功后删除。
	step(r, clk, base.Add(3*time.Hour))
	hits, _ := target.snapshot()
	if len(hits) != 1 || hits[0].body != `{"node":42}` {
		t.Fatalf("hits = %+v", hits)
	}
	if _, err := s.Get(ctx, "notes", j.ID); err != ErrNotFound {
		t.Errorf("one-off not deleted after success: %v", err)
	}
	// 超过 24 小时：丢弃并记日志。
	s.Put(ctx, "notes", Spec{Key: "old", At: ptr(base.Add(time.Minute)), Path: "/api/remind"})
	step(r, clk, base.Add(25*time.Hour))
	hits, logs := target.snapshot()
	if len(hits) != 1 || !strings.Contains(logs[len(logs)-1], "more than 24h") {
		t.Errorf("stale one-off: hits=%d logs=%v", len(hits), logs)
	}
	// App 不在运行：失败，1 分钟后重试；恢复后成功。
	now := base.Add(26 * time.Hour)
	clk.set(now)
	j, _ = s.Put(ctx, "notes", Spec{Key: "retry", At: ptr(now), Path: "/api/remind"})
	target.mu.Lock()
	target.down = true
	target.mu.Unlock()
	step(r, clk, now.Add(time.Second))
	j, _ = s.Get(ctx, "notes", j.ID)
	if j.Failures != 1 || j.LastStatus != "app not running" || !j.NextRunAt.Equal(now.Add(time.Second+time.Minute)) {
		t.Errorf("after failure: %+v next %v", j, j.NextRunAt)
	}
	target.mu.Lock()
	target.down = false
	target.mu.Unlock()
	step(r, clk, now.Add(30*time.Second)) // 还没到重试时间
	step(r, clk, now.Add(2*time.Minute))
	if _, err := s.Get(ctx, "notes", j.ID); err != ErrNotFound {
		t.Errorf("retry did not complete: %v", err)
	}
}

func TestLeaseAfterCrash(t *testing.T) {
	s, r, target, clk := setup(t)
	ctx := context.Background()
	base := clk.now()
	j, _ := s.Put(ctx, "notes", Spec{At: ptr(base), Path: "/api/remind"})
	// 模拟 core 在执行中退出：任务已被认领（推到租约到期），但没有写回结果。
	scheduled := *j.NextRunAt
	lease := base.Add(oneOffLease)
	if ok, _ := s.claim(ctx, j.ID, scheduled, &lease); !ok {
		t.Fatal("claim failed")
	}
	step(r, clk, base.Add(time.Minute))
	if hits, _ := target.snapshot(); len(hits) != 0 {
		t.Fatal("ran while leased")
	}
	step(r, clk, lease.Add(time.Second))
	if hits, _ := target.snapshot(); len(hits) != 1 {
		t.Fatal("not retried after lease expired")
	}
}

// 停止或禁用的 App：任务直接跳过，不算失败，恢复后继续。
func TestPausedApp(t *testing.T) {
	s, r, target, clk := setup(t)
	ctx := context.Background()
	s.Reconcile(ctx, "notes", []manifest.Cron{{Name: "tick", Schedule: "*/10 * * * *", TZ: "UTC", Path: "/api/tick"}})
	base := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	remind, _ := s.Put(ctx, "notes", Spec{Key: "remind", At: ptr(base.Add(time.Minute)), Path: "/api/remind"})

	target.setPaused(true)
	for i := 1; i <= 8; i++ { // 周期任务连续 8 次到点，一次性任务每分钟看一次
		step(r, clk, base.Add(time.Duration(i)*10*time.Minute+time.Second))
	}
	hits, logs := target.snapshot()
	jobs, _ := s.List(ctx, "notes")
	for _, j := range jobs {
		if j.Key == "tick" && (!j.Enabled || j.Failures != 0 || !strings.Contains(j.LastStatus, "stopped or disabled")) {
			t.Errorf("tick = %+v", j)
		}
	}
	if len(hits) != 0 || len(logs) != 0 {
		t.Errorf("a paused app was called: hits=%v logs=%v", hits, logs)
	}
	// 恢复后：一次性任务仍在 24 小时内，补跑。
	target.setPaused(false)
	step(r, clk, base.Add(91*time.Minute))
	hits, _ = target.snapshot()
	// 一次性任务补跑，周期任务只有恢复后到点的那一次（10:30），期间错过的不补。两个任务并发执行，顺序不固定。
	got := map[string]string{}
	for _, h := range hits {
		got[h.path] = h.scheduled
	}
	if len(hits) != 2 || got["/api/tick"] != "2026-12-15T10:30:00Z" || got["/api/remind"] == "" {
		t.Errorf("after resume: %+v", hits)
	}
	if _, err := s.Get(ctx, "notes", remind.ID); err != ErrNotFound {
		t.Errorf("one-off not deleted: %v", err)
	}
}
