// moe-core 是 MoEngine v2 的核心进程：账号与登录、按 Host 转发请求、托管静态文件、管理 App 进程。
//
// 子命令（在服务停止或运行时都可以执行，直接操作 data/core.sqlite）：
//
//	moe-core update [--check] [--force]       从 GitHub 最新 release 原地更新自己，重启后生效
//	moe-core user add <username> [--admin]   从标准输入读密码
//	moe-core user admin <username> [--off]
//	moe-core account-code                     生成一次性注册 / 改密链接
//	moe-core migrate-users <engine.db>        从旧引擎导入全部用户（只能导入到没有用户的 core.sqlite）
//	moe-core migrate-kv <engine.db> <app>...  导入旧引擎里这些 App 的 KV 记录
//	moe-core migrate-notifications <engine.db>  从旧引擎导入通知数据（只能导入到空的 services.sqlite）
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"maps"
	"moengine/core/internal/version"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"moengine/core/internal/applog"
	"moengine/core/internal/apps"
	"moengine/core/internal/auth"
	"moengine/core/internal/deploy"
	"moengine/core/internal/internalapi"
	"moengine/core/internal/notify"
	"moengine/core/internal/platform"
	"moengine/core/internal/server"
	"moengine/core/internal/store"
	"moengine/core/internal/supervisor"
)

func main() {
	if err := run(); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, "moe-core:", err)
		os.Exit(1)
	}
}

type config struct {
	root         string
	configPath   string // <data>/config.json
	appsDir      string
	dataDir      string
	listen       string
	internal     string
	notify       bool
	polling      bool
	defaultTZ    string
	publicOrigin *url.URL
	appSuffix    string
	portMin      int
	portMax      int
}

func loadConfig() (*config, error) {
	cwd, _ := os.Getwd()
	c := &config{}
	var publicOrigin, portRange string
	flag.StringVar(&c.root, "root", cwd, "MoEngine root directory (contains apps/ and data/)")
	flag.StringVar(&c.appsDir, "apps", "", "apps directory (default <root>/apps)")
	flag.StringVar(&c.dataDir, "data", "", "data directory (default <root>/data)")
	flag.StringVar(&c.listen, "listen", "127.0.0.1:4532", "HTTP listen address (put a TLS reverse proxy in front)")
	flag.StringVar(&c.internal, "internal-listen", "127.0.0.1:4531", "internal API for app backends (MOE_INTERNAL_URL; loopback only)")
	flag.BoolVar(&c.notify, "notifications", true, "run notifications, channels and inbound")
	flag.BoolVar(&c.polling, "channel-polling", true, "poll iLink / Telegram bots; use --channel-polling=false when testing with copies of production data")
	flag.StringVar(&c.defaultTZ, "default-tz", "", "time zone for moe.yaml cron entries without tz (default: config.json default_timezone, else UTC)")
	flag.StringVar(&publicOrigin, "public-origin", "", "platform origin (default: public_origin in config.json)")
	flag.StringVar(&c.appSuffix, "app-suffix", "", "suffix for bare app hostnames (default: app_hostname_suffix in config.json)")
	flag.StringVar(&portRange, "app-ports", "20000-20999", "range for automatically assigned app ports")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("moe-core", version.Version)
		os.Exit(0)
	}

	root, err := filepath.Abs(c.root)
	if err != nil {
		return nil, err
	}
	c.root = root
	if c.appsDir == "" {
		c.appsDir = filepath.Join(root, "apps")
	}
	if c.dataDir == "" {
		c.dataDir = filepath.Join(root, "data")
	}
	if c.appsDir, err = filepath.Abs(c.appsDir); err != nil {
		return nil, err
	}
	if c.dataDir, err = filepath.Abs(c.dataDir); err != nil {
		return nil, err
	}

	// 配置文件在数据目录里：data/config.json（含密钥，随 data/ 一起备份）。
	c.configPath = filepath.Join(c.dataDir, "config.json")
	var file struct {
		PublicOrigin      string `json:"public_origin"`
		AppHostnameSuffix string `json:"app_hostname_suffix"`
		DefaultTimezone   string `json:"default_timezone"`
		ChannelConfig     struct {
			DefaultTimezone string `json:"default_timezone"`
		} `json:"channel_config"`
	}
	if data, err := os.ReadFile(c.configPath); err == nil {
		if err := json.Unmarshal(data, &file); err != nil {
			return nil, fmt.Errorf("%s: %w", c.configPath, err)
		}
	} else if errors.Is(err, os.ErrNotExist) {
		slog.Warn("config file not found, using defaults", "path", c.configPath)
	} else {
		return nil, err
	}
	if publicOrigin == "" {
		publicOrigin = file.PublicOrigin
	}
	if publicOrigin == "" {
		publicOrigin = "http://app.core.localhost:4532"
	}
	if c.publicOrigin, err = url.Parse(publicOrigin); err != nil || c.publicOrigin.Hostname() == "" {
		return nil, fmt.Errorf("invalid public origin %q", publicOrigin)
	}
	if c.appSuffix == "" {
		c.appSuffix = file.AppHostnameSuffix
	}
	if c.appSuffix == "" {
		c.appSuffix = strings.TrimPrefix(c.publicOrigin.Hostname(), "app.")
	}
	c.appSuffix = strings.ToLower(strings.Trim(c.appSuffix, "."))
	for _, tz := range []string{file.DefaultTimezone, file.ChannelConfig.DefaultTimezone, "UTC"} {
		if c.defaultTZ == "" {
			c.defaultTZ = tz
		}
	}
	if _, err := time.LoadLocation(c.defaultTZ); err != nil {
		return nil, fmt.Errorf("default time zone: %w", err)
	}
	if host, _, err := net.SplitHostPort(c.internal); err != nil {
		return nil, fmt.Errorf("--internal-listen: %w", err)
	} else if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return nil, errors.New("--internal-listen must be a loopback address")
	}

	lo, hi, ok := strings.Cut(portRange, "-")
	if c.portMin, err = strconv.Atoi(lo); !ok || err != nil {
		return nil, fmt.Errorf("invalid --app-ports %q", portRange)
	}
	if c.portMax, err = strconv.Atoi(hi); err != nil {
		return nil, fmt.Errorf("invalid --app-ports %q", portRange)
	}
	if c.publicOrigin.Scheme != "https" && c.publicOrigin.Hostname() != "localhost" && !strings.HasSuffix(c.publicOrigin.Hostname(), ".localhost") {
		return nil, errors.New("public origin must use https except for localhost")
	}
	return c, nil
}

// reservedPorts 返回平台自己使用的端口，不分配给 App。
func reservedPorts(c *config) map[int]string {
	reserved := map[int]string{}
	add := func(addr, use string) {
		if _, port, err := net.SplitHostPort(addr); err == nil {
			if n, err := strconv.Atoi(port); err == nil {
				reserved[n] = use
			}
		}
	}
	add(c.listen, "moe-core")
	add(c.internal, "moe-core internal")
	return reserved
}

func run() error {
	// update 不读配置、不碰数据库。
	if len(os.Args) > 1 && os.Args[1] == "update" {
		return runUpdate(os.Args[2:])
	}
	c, err := loadConfig()
	if err != nil {
		return err
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	slog.SetDefault(logger)

	// 写成 moe-core --root <dir> update 也可以。
	if args := flag.Args(); len(args) > 0 && args[0] == "update" {
		return runUpdate(args[1:])
	}

	if err := os.MkdirAll(c.dataDir, 0o755); err != nil {
		return err
	}
	db, err := store.Open(filepath.Join(c.dataDir, "core.sqlite"))
	if err != nil {
		return err
	}
	defer db.Close()
	authService := auth.New(db.DB())

	if args := flag.Args(); len(args) > 0 {
		return command(context.Background(), c, authService, args)
	}

	sum := sha256.Sum256([]byte(c.dataDir))
	marker := hex.EncodeToString(sum[:8])
	if killed := supervisor.KillStale(marker); len(killed) > 0 {
		logger.Warn("killed processes left by a previous run", "pids", killed)
	}

	core, err := server.New(server.Options{
		DB: db, AppsDir: c.appsDir, DataDir: c.dataDir, PublicOrigin: c.publicOrigin, AppSuffix: c.appSuffix,
		DefaultTZ: c.defaultTZ, InternalURL: "http://" + c.internal, Marker: marker,
		PortMin: c.portMin, PortMax: c.portMax, Reserved: reservedPorts(c), Logger: logger,
	})
	if err != nil {
		return err
	}
	defer core.Close()
	manager, authService, cronRunner := core.Apps, core.Auth, core.Runner
	defer manager.Shutdown()
	deployer := deploy.New(deploy.Options{Apps: manager, DB: db.DB(), AppsDir: c.appsDir, DataDir: c.dataDir, Logger: logger})
	// 在停 App 之前执行：取消进行中的部署。
	defer deployer.Close()

	notifier, err := newNotifier(c, manager, authService)
	if err != nil {
		return err
	}
	// 注册在 server.Shutdown 之后执行：先停止接收请求和 cron，再关闭通知。
	defer notifier.Stop()
	handler := core.Gateway(platform.New(platform.Options{
		Apps: manager, Access: core.Access, Auth: authService, Identity: core.Identity, Logger: logger,
		Crons: core.Crons, Runner: cronRunner, Notify: notifier, Deploys: deployer, DeleteApp: core.DeleteApp, DB: db, Moe: core.Moe,
	}), nil)
	httpServer := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
	}
	// 先监听，端口被占时直接失败，不去启动 App。
	listener, err := net.Listen("tcp", c.listen)
	if err != nil {
		return err
	}
	var internalNotify internalapi.Notifier
	if notifier != nil {
		internalNotify = notifier
	}
	internalServer := &http.Server{
		Handler:           core.InternalAPI(internalNotify),
		ReadHeaderTimeout: 10 * time.Second,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
	}
	internalListener, err := net.Listen("tcp", c.internal)
	if err != nil {
		return err
	}
	go internalServer.Serve(internalListener)
	defer internalServer.Close()

	// 端口已经占住，不会有另一个实例在部署。
	if err := deployer.Recover(context.Background()); err != nil {
		return fmt.Errorf("recover deploys: %w", err)
	}
	result := manager.Reload(context.Background())
	logger.Info("moe-core started", "version", version.Version)
	logger.Info("apps loaded", "apps", len(manager.List()), "started", result.Started, "errors", result.Errors)
	logger.Info("moe-core listening", "listen", c.listen, "platform", c.publicOrigin.String(),
		"app_suffix", c.appSuffix, "internal", c.internal, "default_tz", c.defaultTZ)
	if users, err := authService.Users(context.Background()); err == nil && len(users) == 0 {
		logger.Warn("no users yet; create an admin with: moe-core user add <name> --admin")
	}

	// 在 App 加载之后启动：要给已有的 inbound 渠道补上 moe.yaml 声明的路由。
	if notifier != nil {
		if err := notifier.Start(); err != nil {
			return fmt.Errorf("start notifications: %w", err)
		}
	}

	stopCleanup := make(chan struct{})
	go func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-stopCleanup:
				return
			case <-ticker.C:
				if err := authService.Cleanup(context.Background()); err != nil {
					logger.Warn("auth cleanup", "error", err)
				}
			}
		}
	}()
	defer close(stopCleanup)

	cronCtx, stopCron := context.WithCancel(context.Background())
	cronDone := make(chan struct{})
	go func() { cronRunner.Run(cronCtx); close(cronDone) }()
	// 先停 cron（等正在执行的任务结束），再停 App（defer 按相反顺序执行）。
	defer func() { stopCron(); <-cronDone }()

	errs := make(chan error, 1)
	go func() { errs <- httpServer.Serve(listener) }()
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)
	select {
	case sig := <-signals:
		logger.Info("shutting down", "signal", sig.String())
	case err := <-errs:
		logger.Error("server stopped", "error", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	httpServer.Shutdown(ctx)
	return nil
}

// command 执行运维子命令。
func command(ctx context.Context, c *config, a *auth.Service, args []string) error {
	switch {
	case len(args) >= 3 && args[0] == "user" && args[1] == "add":
		admin := len(args) == 4 && args[3] == "--admin"
		if len(args) > 4 || (len(args) == 4 && !admin) {
			return errors.New("usage: moe-core user add <username> [--admin]")
		}
		fmt.Fprint(os.Stderr, "password: ")
		password, err := readLine(os.Stdin)
		if err != nil {
			return err
		}
		user, err := a.CreateUser(ctx, args[2], password, admin)
		if err != nil {
			return err
		}
		fmt.Printf("created user %d %s (admin: %v)\n", user.ID, user.Username, user.IsAdmin)
	case len(args) >= 3 && args[0] == "user" && args[1] == "admin":
		on := !(len(args) == 4 && args[3] == "--off")
		user, err := a.UserByName(ctx, args[2])
		if err != nil {
			return err
		}
		if err := a.SetAdmin(ctx, user.ID, on); err != nil {
			return err
		}
		fmt.Printf("%s admin: %v\n", user.Username, on)
	case len(args) >= 3 && args[0] == "migrate-kv":
		for _, app := range args[2:] {
			if err := migrateKV(ctx, a, args[1], app); err != nil {
				return err
			}
		}
	case len(args) == 2 && args[0] == "migrate-notifications":
		counts, err := notify.Migrate(ctx, args[1], filepath.Join(c.dataDir, notifyDB))
		if err != nil {
			return err
		}
		for _, name := range slices.Sorted(maps.Keys(counts)) {
			fmt.Printf("%s: %d\n", name, counts[name])
		}
	case len(args) == 2 && args[0] == "migrate-users":
		return migrateUsers(ctx, c, a, args[1])
	case len(args) == 1 && args[0] == "account-code":
		code, expires, err := a.CreateAccountCode(ctx, 0)
		if err != nil {
			return err
		}
		fmt.Printf("%s/auth/account#code=%s\nvalid until %s\n", c.publicOrigin, url.QueryEscape(code), expires.Format(time.RFC3339))
	default:
		return errors.New("unknown command; see the comment at the top of cmd/moe-core/main.go")
	}
	return nil
}

// readLine 读一行，不回显由调用方的终端负责（可用 read -s 再管道输入）。
func readLine(f *os.File) (string, error) {
	var b strings.Builder
	buf := make([]byte, 1)
	for {
		n, err := f.Read(buf)
		if n == 1 {
			if buf[0] == '\n' {
				break
			}
			b.WriteByte(buf[0])
		}
		if err != nil {
			if b.Len() > 0 {
				break
			}
			return "", err
		}
	}
	return strings.TrimRight(b.String(), "\r"), nil
}

// notifyDB 是通知数据库的文件名（在 data/ 下），和 core.sqlite 分开。
const notifyDB = "services.sqlite"

// newNotifier 打开通知模块；--notifications=false 时返回 nil（通知接口返回 503）。
func newNotifier(c *config, manager *apps.Manager, authService *auth.Service) (*notify.Service, error) {
	if !c.notify {
		slog.Warn("notifications disabled")
		return nil, nil
	}
	channels, err := notify.LoadConfig(c.configPath)
	if err != nil {
		return nil, err
	}
	log, err := applog.Open(manager.LogPath(notify.LogID))
	if err != nil {
		return nil, err
	}
	return notify.New(notify.Options{
		Database: filepath.Join(c.dataDir, notifyDB),
		Config:   channels,
		Apps:     notify.CoreApps{Manager: manager, Auth: authService},
		Logger:   slog.New(slog.NewTextHandler(log.Writer("notify"), nil)),
		Polling:  c.polling,

		PublicOrigin: c.publicOrigin,
	})
}
