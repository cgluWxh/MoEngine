//go:build !windows

package dev

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var errNotRunning = errors.New("moe dev is not running for this project; start it first")

// call 调用正在运行的 moe dev 的控制接口。
func call(ctx context.Context, dir, method, path string, body, out any) error {
	data, err := os.ReadFile(filepath.Join(dir, ".moe", "dev", stateFile))
	if err != nil {
		return errNotRunning
	}
	var state struct{ URL string }
	if err := json.Unmarshal(data, &state); err != nil {
		return errNotRunning
	}
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = strings.NewReader(string(encoded))
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, state.URL+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set(controlHeader, "1")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return errNotRunning
	}
	defer res.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return err
	}
	if res.StatusCode >= 300 {
		var failure struct{ Error string }
		if json.Unmarshal(payload, &failure) == nil && failure.Error != "" {
			return errors.New(failure.Error)
		}
		return errors.New(res.Status)
	}
	return json.Unmarshal(payload, out)
}

type Job struct {
	Name     string     `json:"name"`
	Path     string     `json:"path"`
	Schedule string     `json:"schedule"`
	RunAt    *time.Time `json:"at"`
}

func CronList(ctx context.Context, dir string) ([]Job, error) {
	var out struct{ Jobs []Job }
	err := call(ctx, dir, http.MethodGet, "/__dev/cron", nil, &out)
	return out.Jobs, err
}

// CronRun 立即执行一个定时任务，返回后端的状态行。
func CronRun(ctx context.Context, dir, ref string) (string, bool, error) {
	var out struct {
		Status string
		OK     bool
	}
	err := call(ctx, dir, http.MethodPost, "/__dev/cron/run?ref="+url.QueryEscape(ref), nil, &out)
	return out.Status, out.OK, err
}

// Inbound 模拟一条收到的消息，返回 App 的回复。
func Inbound(ctx context.Context, dir, user, text string) (path, reply string, err error) {
	var out struct{ Path, Reply string }
	err = call(ctx, dir, http.MethodPost, "/__dev/inbound", map[string]string{"text": text, "user": user}, &out)
	return out.Path, out.Reply, err
}
