// Package ports 给 App 分配和修改监听端口。
//
// 端口记在 core.sqlite 里，App 通过 PORT 环境变量拿到。默认从一个区间里挑最小的空闲端口；
// 管理接口和 CLI 可以改成指定端口。
package ports

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"sync"

	"moengine/core/internal/store"
)

type Allocator struct {
	store    *store.Store
	min, max int
	reserved map[int]string // 平台自己占用的端口，值是用途
	external map[int]string // 外部应用固定使用的端口，值是应用 ID

	mu sync.Mutex
}

func New(s *store.Store, min, max int, reserved map[int]string) (*Allocator, error) {
	if min < 1024 || max > 65535 || min > max {
		return nil, fmt.Errorf("invalid app port range %d-%d", min, max)
	}
	return &Allocator{store: s, min: min, max: max, reserved: reserved}, nil
}

// Ensure 返回 App 的端口，没有就分配一个。
func (a *Allocator) Ensure(ctx context.Context, appID string) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	port, err := a.store.Port(ctx, appID)
	if err == nil {
		return port, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return 0, err
	}
	used, err := a.store.Ports(ctx)
	if err != nil {
		return 0, err
	}
	taken := map[int]bool{}
	for _, p := range used {
		taken[p] = true
	}
	for candidate := a.min; candidate <= a.max; candidate++ {
		if taken[candidate] || a.reserved[candidate] != "" || a.external[candidate] != "" || !Free(candidate) {
			continue
		}
		if err := a.store.SetPort(ctx, appID, candidate); err != nil {
			return 0, err
		}
		return candidate, nil
	}
	return 0, fmt.Errorf("no free port in %d-%d", a.min, a.max)
}

// Set 把 App 改到指定端口。current 是 App 当前正在使用的端口（没有运行时为 0），
// 这个端口被 App 自己占着，不做空闲检查。
func (a *Allocator) Set(ctx context.Context, appID string, port, current int) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if port < 1024 || port > 65535 {
		return fmt.Errorf("port must be between 1024 and 65535")
	}
	if owner := a.external[port]; owner != "" {
		return fmt.Errorf("port %d is used by the external app %s", port, owner)
	}
	if use := a.reserved[port]; use != "" {
		return fmt.Errorf("port %d is used by the platform (%s)", port, use)
	}
	if port != current && !Free(port) {
		return fmt.Errorf("port %d is already in use on this machine", port)
	}
	return a.store.SetPort(ctx, appID, port)
}

// Get 返回 App 已分配的端口，没有时返回 0。
func (a *Allocator) Get(ctx context.Context, appID string) (int, error) {
	port, err := a.store.Port(ctx, appID)
	if errors.Is(err, store.ErrNotFound) {
		return 0, nil
	}
	return port, err
}

// Release 释放已移除 App 的端口。
func (a *Allocator) Release(ctx context.Context, appID string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.store.DeletePort(ctx, appID)
}

// Free 检查本机 127.0.0.1 上的端口当前能否监听。
func Free(port int) bool {
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return false
	}
	listener.Close()
	return true
}

// SetExternal 登记外部应用固定使用的端口（整体替换），自动分配会避开它们。
func (a *Allocator) SetExternal(ports map[int]string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.external = ports
}

// Conflict 说明 appID 的外部应用使用 port 时和谁冲突；没有冲突时返回空串。
func (a *Allocator) Conflict(ctx context.Context, port int, appID string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if use := a.reserved[port]; use != "" {
		return "the platform (" + use + ")", nil
	}
	assigned, err := a.store.Ports(ctx)
	if err != nil {
		return "", err
	}
	for id, p := range assigned {
		if p == port && id != appID {
			return "the app " + id, nil
		}
	}
	return "", nil
}
