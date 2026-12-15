// Package cron 保存并按时触发 App 的定时任务。
//
// 规则（见 plans/2026-12-14-moe-v2.md）：
//   - moe.yaml 的任务每次加载时协调：key 相同的保留（连同暂停状态和运行记录），yaml 里没有的删除；
//     App 运行时创建的任务从不被协调动到。
//   - 错过的周期任务不补跑；一次性任务在 24 小时内照样补跑，超过则丢弃。
//   - 连续 5 次失败（非 2xx 或连不上）自动停用。一次性任务失败后按 1、2、4、8 分钟重试。
package cron

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"moengine/core/internal/manifest"
)

const (
	SourceManifest = "manifest"
	SourceApp      = "app"

	MaxFailures   = 5
	CatchUpWindow = 24 * time.Hour
	maxPayload    = 64 << 10
)

var (
	ErrNotFound = errors.New("cron job not found")
	keyPattern  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$`)
)

type Job struct {
	ID         int64           `json:"id"`
	AppID      string          `json:"app_id"`
	Source     string          `json:"source"`
	Key        string          `json:"name"`
	Schedule   string          `json:"schedule,omitempty"`
	TZ         string          `json:"tz,omitempty"`
	RunAt      *time.Time      `json:"at,omitempty"`
	Path       string          `json:"path"`
	Payload    json.RawMessage `json:"data,omitempty"`
	Enabled    bool            `json:"enabled"`
	Failures   int             `json:"failures"`
	NextRunAt  *time.Time      `json:"next_run_at,omitempty"`
	LastRunAt  *time.Time      `json:"last_run_at,omitempty"`
	LastStatus string          `json:"last_status,omitempty"`
	CreatedAt  time.Time       `json:"created_at"`
}

type Store struct {
	db        *sql.DB
	defaultTZ string
	now       func() time.Time
}

// NewStore：defaultTZ 是 moe.yaml 任务没写 tz 时使用的时区。
func NewStore(db *sql.DB, defaultTZ string) *Store {
	return &Store{db: db, defaultTZ: defaultTZ, now: time.Now}
}

func ms(t time.Time) int64 { return t.UnixMilli() }

func fromMs(v sql.NullInt64) *time.Time {
	if !v.Valid {
		return nil
	}
	t := time.UnixMilli(v.Int64)
	return &t
}

const columns = `id, app_id, source, key, schedule, tz, run_at, path, payload, enabled, failures, next_run_at, last_run_at, last_status, created_at`

func scanJob(row interface{ Scan(...any) error }) (Job, error) {
	var j Job
	var runAt, next, last sql.NullInt64
	var payload sql.NullString
	var enabled int
	var created int64
	err := row.Scan(&j.ID, &j.AppID, &j.Source, &j.Key, &j.Schedule, &j.TZ, &runAt, &j.Path, &payload, &enabled, &j.Failures, &next, &last, &j.LastStatus, &created)
	if err != nil {
		return j, err
	}
	j.RunAt, j.NextRunAt, j.LastRunAt = fromMs(runAt), fromMs(next), fromMs(last)
	if payload.Valid {
		j.Payload = json.RawMessage(payload.String)
	}
	j.Enabled = enabled == 1
	j.CreatedAt = time.UnixMilli(created)
	return j, nil
}

func (s *Store) query(ctx context.Context, where string, args ...any) ([]Job, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+columns+` FROM crons WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	jobs := []Job{}
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}

// List 返回 App 的全部任务。
func (s *Store) List(ctx context.Context, appID string) ([]Job, error) {
	return s.query(ctx, `app_id = ? ORDER BY source DESC, key`, appID)
}

func (s *Store) Get(ctx context.Context, appID string, id int64) (Job, error) {
	jobs, err := s.query(ctx, `app_id = ? AND id = ?`, appID, id)
	if err != nil {
		return Job{}, err
	}
	if len(jobs) == 0 {
		return Job{}, ErrNotFound
	}
	return jobs[0], nil
}

// manifestKey：yaml 写了 name 就用 name，否则用 (path, schedule, tz) 的哈希。
func manifestKey(c manifest.Cron) string {
	if c.Name != "" {
		return c.Name
	}
	sum := sha256.Sum256([]byte(c.Path + "\x00" + strings.Join(strings.Fields(c.Schedule), " ") + "\x00" + c.TZ))
	return "auto-" + hex.EncodeToString(sum[:6])
}

// Reconcile 让 App 的 manifest 任务与 moe.yaml 一致。
func (s *Store) Reconcile(ctx context.Context, appID string, crons []manifest.Cron) error {
	now := s.now()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	keep := make([]any, 0, len(crons)+1)
	keep = append(keep, appID)
	for _, c := range crons {
		tz := c.TZ
		if tz == "" {
			tz = s.defaultTZ
		}
		sched, err := Parse(c.Schedule, tz)
		if err != nil {
			return fmt.Errorf("cron %s: %w", c.Path, err)
		}
		key := manifestKey(c)
		keep = append(keep, key)
		var id int64
		var oldSchedule, oldTZ string
		err = tx.QueryRowContext(ctx, `SELECT id, schedule, tz FROM crons WHERE app_id = ? AND source = 'manifest' AND key = ?`, appID, key).
			Scan(&id, &oldSchedule, &oldTZ)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			_, err = tx.ExecContext(ctx, `INSERT INTO crons(app_id, source, key, schedule, tz, path, next_run_at, created_at) VALUES (?, 'manifest', ?, ?, ?, ?, ?, ?)`,
				appID, key, c.Schedule, tz, c.Path, ms(sched.Next(now)), ms(now))
		case err == nil:
			// 有 name 的任务可以改 schedule / path；时间变了才重新计算下次运行。
			if oldSchedule != c.Schedule || oldTZ != tz {
				_, err = tx.ExecContext(ctx, `UPDATE crons SET schedule = ?, tz = ?, path = ?, next_run_at = ? WHERE id = ?`, c.Schedule, tz, c.Path, ms(sched.Next(now)), id)
			} else {
				_, err = tx.ExecContext(ctx, `UPDATE crons SET path = ? WHERE id = ?`, c.Path, id)
			}
		}
		if err != nil {
			return err
		}
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(keep)-1), ",")
	query := `DELETE FROM crons WHERE app_id = ? AND source = 'manifest'`
	if placeholders != "" {
		query += ` AND key NOT IN (` + placeholders + `)`
	}
	if _, err := tx.ExecContext(ctx, query, keep...); err != nil {
		return err
	}
	return tx.Commit()
}

// RemoveManifestJobs 删除已移除 App 的 manifest 任务（运行时任务保留，App 回来后继续）。
func (s *Store) RemoveManifestJobs(ctx context.Context, appID string) error {
	return s.Reconcile(ctx, appID, nil)
}

// DeleteApp 删除 App 的全部任务（App 被删除时）。
func (s *Store) DeleteApp(ctx context.Context, appID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM crons WHERE app_id = ?`, appID)
	return err
}

// Spec 是运行时创建或修改任务的参数。
type Spec struct {
	Key      string          `json:"name"`
	Schedule string          `json:"schedule"`
	TZ       string          `json:"tz"`
	At       *time.Time      `json:"at"`
	Path     string          `json:"path"`
	Payload  json.RawMessage `json:"data"`
}

func (sp *Spec) validate() (*Schedule, error) {
	if !strings.HasPrefix(sp.Path, "/") || strings.HasPrefix(sp.Path, "//") {
		return nil, errors.New("path must start with /")
	}
	if len(sp.Payload) > maxPayload {
		return nil, errors.New("data is limited to 64 KiB")
	}
	if len(sp.Payload) > 0 && !json.Valid(sp.Payload) {
		return nil, errors.New("data must be JSON")
	}
	if string(sp.Payload) == "null" {
		sp.Payload = nil
	}
	if sp.Key != "" && !keyPattern.MatchString(sp.Key) {
		return nil, errors.New("name must be 1-128 characters of letters, digits and _.:-")
	}
	switch {
	case sp.At != nil && sp.Schedule != "":
		return nil, errors.New("give either at or schedule, not both")
	case sp.At != nil:
		if sp.TZ != "" {
			return nil, errors.New("tz is only for schedule; put the offset in at")
		}
		return nil, nil
	case sp.Schedule != "":
		if sp.TZ == "" {
			return nil, errors.New("schedule needs an explicit tz")
		}
		sched, err := Parse(sp.Schedule, sp.TZ)
		if err != nil {
			return nil, err
		}
		if sched.Next(time.Now()).IsZero() {
			return nil, errors.New("schedule never fires")
		}
		return &sched, nil
	}
	return nil, errors.New("at or schedule is required")
}

func randomKey() string {
	b := make([]byte, 9)
	rand.Read(b)
	return "job-" + base64.RawURLEncoding.EncodeToString(b)
}

func (sp *Spec) nextRun(sched *Schedule, now time.Time) time.Time {
	if sched != nil {
		return sched.Next(now)
	}
	return *sp.At
}

// Put 创建任务；同名的运行时任务存在时整个替换（重新启用、清零失败次数）。
func (s *Store) Put(ctx context.Context, appID string, sp Spec) (Job, error) {
	sched, err := sp.validate()
	if err != nil {
		return Job{}, err
	}
	if sp.Key == "" {
		sp.Key = randomKey()
	}
	now := s.now()
	var runAt any
	if sp.At != nil {
		runAt = ms(*sp.At)
	}
	var payload any
	if len(sp.Payload) > 0 {
		payload = string(sp.Payload)
	}
	var id int64
	err = s.db.QueryRowContext(ctx, `INSERT INTO crons(app_id, source, key, schedule, tz, run_at, path, payload, next_run_at, created_at)
		VALUES (?, 'app', ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(app_id, source, key) DO UPDATE SET schedule = excluded.schedule, tz = excluded.tz, run_at = excluded.run_at,
			path = excluded.path, payload = excluded.payload, next_run_at = excluded.next_run_at, enabled = 1, failures = 0, last_status = ''
		RETURNING id`,
		appID, sp.Key, sp.Schedule, sp.TZ, runAt, sp.Path, payload, ms(sp.nextRun(sched, now)), ms(now)).Scan(&id)
	if err != nil {
		return Job{}, err
	}
	return s.Get(ctx, appID, id)
}

// FindByKey 按名字查任务，运行时任务优先（两边可以重名）。
func (s *Store) FindByKey(ctx context.Context, appID, key string) (Job, error) {
	jobs, err := s.query(ctx, `app_id = ? AND key = ? ORDER BY source = 'app' DESC LIMIT 1`, appID, key)
	if err != nil {
		return Job{}, err
	}
	if len(jobs) == 0 {
		return Job{}, ErrNotFound
	}
	return jobs[0], nil
}

// Delete 删除运行时任务。manifest 任务只能从 moe.yaml 删除。
func (s *Store) Delete(ctx context.Context, appID string, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM crons WHERE app_id = ? AND id = ? AND source = 'app'`, appID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetEnabled 暂停或恢复任务（manifest 任务也可以，暂停状态在部署后保留）。恢复时清零失败次数并重新计算下次运行。
func (s *Store) SetEnabled(ctx context.Context, appID string, id int64, enabled bool) (Job, error) {
	j, err := s.Get(ctx, appID, id)
	if err != nil {
		return Job{}, err
	}
	next := j.NextRunAt
	if enabled && j.Schedule != "" {
		sched, err := Parse(j.Schedule, j.TZ)
		if err != nil {
			return Job{}, err
		}
		t := sched.Next(s.now())
		next = &t
	}
	var nextMs any
	if next != nil {
		nextMs = ms(*next)
	}
	flag := 0
	if enabled {
		flag = 1
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE crons SET enabled = ?, failures = CASE WHEN ? = 1 THEN 0 ELSE failures END, next_run_at = ? WHERE id = ?`,
		flag, flag, nextMs, id); err != nil {
		return Job{}, err
	}
	return s.Get(ctx, appID, id)
}

// due 返回已到期的启用任务。
func (s *Store) due(ctx context.Context, now time.Time) ([]Job, error) {
	return s.query(ctx, `enabled = 1 AND next_run_at IS NOT NULL AND next_run_at <= ? ORDER BY next_run_at LIMIT 100`, ms(now))
}

// claim 在触发前推进 next_run_at，保证同一次只触发一次。一次性任务推到租约到期时间：core 在执行中退出时，重启后会再执行一次。
func (s *Store) claim(ctx context.Context, id int64, expected time.Time, next *time.Time) (bool, error) {
	if next == nil || next.IsZero() {
		next = nil // 不会再触发的周期任务（如 2 月 31 日）
	}
	var nextMs any
	if next != nil {
		nextMs = ms(*next)
	}
	res, err := s.db.ExecContext(ctx, `UPDATE crons SET next_run_at = ? WHERE id = ? AND next_run_at = ?`, nextMs, id, ms(expected))
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

func (s *Store) skip(ctx context.Context, id int64, next time.Time, status string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE crons SET next_run_at = ?, last_status = ? WHERE id = ?`, ms(next), status, id)
	return err
}

func (s *Store) remove(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM crons WHERE id = ?`, id)
	return err
}

// record 写回一次执行的结果。失败达到上限时停用；一次性任务失败时 retryAt 非空。
func (s *Store) record(ctx context.Context, j Job, ranAt time.Time, ok bool, status string, retryAt *time.Time) (disabled bool, err error) {
	if ok {
		if j.RunAt != nil { // 一次性任务成功后删除
			return false, s.remove(ctx, j.ID)
		}
		_, err := s.db.ExecContext(ctx, `UPDATE crons SET failures = 0, last_run_at = ?, last_status = ? WHERE id = ?`, ms(ranAt), status, j.ID)
		return false, err
	}
	failures := j.Failures + 1
	disabled = failures >= MaxFailures
	enabled := 1
	if disabled {
		enabled = 0
	}
	var retry any
	if retryAt != nil && !disabled {
		retry = ms(*retryAt)
	}
	query := `UPDATE crons SET failures = ?, enabled = ?, last_run_at = ?, last_status = ? WHERE id = ?`
	args := []any{failures, enabled, ms(ranAt), status, j.ID}
	if j.RunAt != nil {
		query = `UPDATE crons SET failures = ?, enabled = ?, last_run_at = ?, last_status = ?, next_run_at = ? WHERE id = ?`
		args = []any{failures, enabled, ms(ranAt), status, retry, j.ID}
	}
	_, err = s.db.ExecContext(ctx, query, args...)
	return disabled, err
}
