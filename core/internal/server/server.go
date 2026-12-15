// Package server 把账号、访问控制、App 管理、KV/Files 和定时任务装在一起。
// moe-core 和 moe dev 共用它，保证本地和线上是同一套行为；监听和进程生命周期由调用方管理。
package server

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"

	"moengine/core/internal/access"
	"moengine/core/internal/apps"
	"moengine/core/internal/auth"
	"moengine/core/internal/cron"
	"moengine/core/internal/gateway"
	"moengine/core/internal/identity"
	"moengine/core/internal/internalapi"
	"moengine/core/internal/moeapi"
	"moengine/core/internal/ports"
	"moengine/core/internal/store"
	"moengine/core/internal/supervisor"
)

type Options struct {
	DB           *store.Store
	AppsDir      string
	ProjectDir   string // 见 apps.Options
	DataDir      string
	PublicOrigin *url.URL
	AppSuffix    string
	DefaultTZ    string
	InternalURL  string
	Marker       string // supervisor 用来认出自己的子进程
	PortMin      int
	PortMax      int
	Reserved     map[int]string
	Logger       *slog.Logger
	LogEcho      io.Writer
}

type Core struct {
	Auth     *auth.Service
	Access   *access.Store
	Apps     *apps.Manager
	Ports    *ports.Allocator
	Crons    *cron.Store
	Runner   *cron.Runner
	Identity *identity.Resolver
	Moe      *moeapi.Handler

	opts   Options
	stores *moeapi.Stores
}

// Close 关闭 App 的 KV / 文件库。
func (c *Core) Close() error { return c.stores.Close() }

func New(opts Options) (*Core, error) {
	allocator, err := ports.New(opts.DB, opts.PortMin, opts.PortMax, opts.Reserved)
	if err != nil {
		return nil, err
	}
	db := opts.DB.DB()
	c := &Core{opts: opts, Ports: allocator, Auth: auth.New(db), Access: access.New(db), Crons: cron.NewStore(db, opts.DefaultTZ)}
	c.Apps = apps.New(apps.Options{
		InternalURL:  opts.InternalURL,
		Crons:        c.Crons,
		AppsDir:      opts.AppsDir,
		ProjectDir:   opts.ProjectDir,
		DataDir:      opts.DataDir,
		LogDir:       filepath.Join(opts.DataDir, "logs"),
		LogEcho:      opts.LogEcho,
		PublicOrigin: opts.PublicOrigin,
		PlatformHost: c.platformHost(),
		AppSuffix:    opts.AppSuffix,
		Logger:       opts.Logger,
	}, allocator, supervisor.New(opts.Marker))
	c.Identity = &identity.Resolver{Auth: c.Auth, PublicOrigin: opts.PublicOrigin}
	c.stores = moeapi.NewStores(opts.DataDir)
	if err := c.stores.MigrateLegacy(context.Background(), db, opts.DataDir); err != nil {
		return nil, err
	}
	c.Moe = &moeapi.Handler{
		KV:     moeapi.NewKV(c.stores),
		Files:  moeapi.NewFiles(c.stores, moeapi.DefaultMaxFileBytes),
		Logger: opts.Logger,
	}
	c.Runner = cron.NewRunner(c.Crons, c.Apps, opts.Logger)
	return c, nil
}

func (c *Core) platformHost() string { return strings.ToLower(c.opts.PublicOrigin.Hostname()) }

// Gateway 是对外的 HTTP 入口。platform 处理平台域名；frontend 见 gateway.Options.Frontend。
func (c *Core) Gateway(platform http.Handler, frontend func(string) (int, bool)) http.Handler {
	return gateway.New(gateway.Options{
		Apps:         c.Apps,
		Access:       c.Access,
		Auth:         c.Auth,
		Identity:     c.Identity,
		PlatformHost: c.platformHost(),
		Platform:     platform,
		Moe:          c.Moe,
		Logger:       c.opts.Logger,
		Frontend:     frontend,
	})
}

// InternalAPI 是 App 后端用的内部接口；notifier 为 nil 表示通知不可用。
func (c *Core) InternalAPI(notifier internalapi.Notifier) http.Handler {
	return internalapi.New(internalapi.Options{
		Apps: c.Apps, Auth: c.Auth, Moe: c.Moe, Crons: c.Crons, Logger: c.opts.Logger, Notify: notifier,
	})
}
