package cron

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// 周期任务的到期时间早于这个时间以上，视为错过（平台停机或部署期间），不补跑。
	missedGrace = 2 * time.Minute
	runTimeout  = 2 * time.Minute
	oneOffLease = runTimeout + time.Minute
	maxParallel = 8
)

// Target 告诉 Runner 去哪里触发任务。
type Target interface {
	// Backend 返回 App 后端的地址（如 127.0.0.1:20001）；App 不存在或没在运行时 ok 为 false。
	Backend(appID string) (addr string, ok bool)
	// Log 写入 App 的日志。
	Log(appID, text string)
	// Paused 表示 App 被停止或禁用。这时任务直接跳过，不算失败（否则连续失败会把任务停用）。
	Paused(appID string) bool
}

type Runner struct {
	store  *Store
	target Target
	logger *slog.Logger
	client *http.Client
	tick   time.Duration

	mu       sync.Mutex
	inFlight map[int64]bool
	sem      chan struct{}
	wg       sync.WaitGroup
}

func NewRunner(store *Store, target Target, logger *slog.Logger) *Runner {
	return &Runner{
		store: store, target: target, logger: logger,
		client:   &http.Client{Timeout: runTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		tick:     time.Second,
		inFlight: map[int64]bool{},
		sem:      make(chan struct{}, maxParallel),
	}
}

// Run 每秒检查到期任务，直到 ctx 结束；返回前等待正在执行的任务。
func (r *Runner) Run(ctx context.Context) {
	ticker := time.NewTicker(r.tick)
	defer ticker.Stop()
	for {
		r.poll(ctx)
		select {
		case <-ctx.Done():
			r.wg.Wait()
			return
		case <-ticker.C:
		}
	}
}

func (r *Runner) poll(ctx context.Context) {
	now := r.store.now()
	jobs, err := r.store.due(ctx, now)
	if err != nil {
		if ctx.Err() == nil {
			r.logger.Error("cron poll", "error", err)
		}
		return
	}
	for _, j := range jobs {
		r.mu.Lock()
		busy := r.inFlight[j.ID]
		r.mu.Unlock()
		if busy {
			continue
		}
		r.dispatch(ctx, j, now)
	}
}

func (r *Runner) dispatch(ctx context.Context, j Job, now time.Time) {
	scheduled := *j.NextRunAt
	if r.target.Paused(j.AppID) {
		next := now.Add(time.Minute) // 一次性任务过一会儿再看，恢复后 24 小时内仍会补跑
		if j.RunAt == nil {
			if sched, err := Parse(j.Schedule, j.TZ); err == nil {
				next = sched.Next(now)
			}
		}
		r.store.skip(ctx, j.ID, next, "skipped: the app is stopped or disabled")
		return
	}
	var next time.Time
	if j.RunAt == nil {
		sched, err := Parse(j.Schedule, j.TZ)
		if err != nil {
			r.store.record(ctx, Job{ID: j.ID, Failures: MaxFailures}, now, false, "invalid schedule: "+err.Error(), nil)
			return
		}
		next = sched.Next(now)
		if now.Sub(scheduled) > missedGrace {
			r.store.skip(ctx, j.ID, next, "missed "+scheduled.Format(time.RFC3339))
			r.target.Log(j.AppID, fmt.Sprintf("cron %s missed run at %s (not caught up)", j.Key, scheduled.Format(time.RFC3339)))
			return
		}
	} else {
		if now.Sub(*j.RunAt) > CatchUpWindow {
			r.store.remove(ctx, j.ID)
			r.target.Log(j.AppID, fmt.Sprintf("cron %s dropped: scheduled at %s, more than 24h ago", j.Key, j.RunAt.Format(time.RFC3339)))
			return
		}
		next = now.Add(oneOffLease)
	}
	if ok, err := r.store.claim(ctx, j.ID, scheduled, &next); err != nil || !ok {
		return
	}
	r.mu.Lock()
	r.inFlight[j.ID] = true
	r.mu.Unlock()
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer func() {
			r.mu.Lock()
			delete(r.inFlight, j.ID)
			r.mu.Unlock()
		}()
		select {
		case r.sem <- struct{}{}:
		case <-ctx.Done():
			return
		}
		defer func() { <-r.sem }()
		r.execute(context.WithoutCancel(ctx), j, scheduled)
	}()
}

// RunNow 立即触发一次（控制台的“运行”按钮），不改变计划。
func (r *Runner) RunNow(ctx context.Context, j Job) (status string, ok bool) {
	return r.invoke(ctx, j, r.store.now())
}

func (r *Runner) execute(ctx context.Context, j Job, scheduled time.Time) {
	started := r.store.now()
	status, ok := r.invoke(ctx, j, scheduled)
	var retry *time.Time
	if !ok && j.RunAt != nil {
		t := r.store.now().Add(time.Minute << j.Failures) // 1、2、4、8 分钟
		retry = &t
	}
	disabled, err := r.store.record(ctx, j, started, ok, status, retry)
	if err != nil {
		r.logger.Error("cron record", "app", j.AppID, "job", j.Key, "error", err)
	}
	line := fmt.Sprintf("cron %s %s %s (%s)", j.Key, j.Path, status, r.store.now().Sub(started).Round(time.Millisecond))
	if disabled {
		line += fmt.Sprintf("; disabled after %d consecutive failures", MaxFailures)
		r.logger.Warn("cron job disabled", "app", j.AppID, "job", j.Key, "status", status)
	}
	r.target.Log(j.AppID, line)
}

func requestID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// invoke POST 到 App 后端。2xx 算成功。
func (r *Runner) invoke(ctx context.Context, j Job, scheduled time.Time) (string, bool) {
	addr, ok := r.target.Backend(j.AppID)
	if !ok {
		return "app not running", false
	}
	body := "{}"
	if len(j.Payload) > 0 {
		body = string(j.Payload)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+j.Path, strings.NewReader(body))
	if err != nil {
		return err.Error(), false
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Moe-Trigger", "cron")
	req.Header.Set("X-Moe-Request-Id", requestID())
	req.Header.Set("X-Moe-Cron-Id", strconv.FormatInt(j.ID, 10))
	req.Header.Set("X-Moe-Cron-Name", j.Key)
	req.Header.Set("X-Moe-Scheduled-At", scheduled.UTC().Format(time.RFC3339))
	res, err := r.client.Do(req)
	if err != nil {
		return "error: " + err.Error(), false
	}
	io.Copy(io.Discard, io.LimitReader(res.Body, 1<<20))
	res.Body.Close()
	return res.Status, res.StatusCode >= 200 && res.StatusCode < 300
}
