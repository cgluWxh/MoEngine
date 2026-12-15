// moe-core 是 MoEngine v2 的核心进程：账号与登录、按 Host 转发请求、托管静态文件、管理 App 进程。
//
// 子命令（在服务停止或运行时都可以执行，直接操作 data/core.sqlite）：
//
//	moe-core user add <username> [--admin]   从标准输入读密码
//	moe-core user admin <username> [--off]
//	moe-core account-code                     生成一次性注册 / 改密链接
//	moe-core migrate-users <engine.db>        从旧引擎导入全部用户（只能导入到没有用户的 core.sqlite）
//	moe-core migrate-kv <engine.db> <app>...  导入旧引擎里这些 App 的 KV 记录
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
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"moengine/core/internal/access"
	"moengine/core/internal/applog"
	"moengine/core/internal/apps"
	"moengine/core/internal/auth"
	"moengine/core/internal/cron"
	"moengine/core/internal/gateway"
	"moengine/core/internal/identity"
	"moengine/core/internal/internalapi"
	"moengine/core/internal/moeapi"
	"moengine/core/internal/platform"
	"moengine/core/internal/ports"
	"moengine/core/internal/services"
	"moengine/core/internal/store"
	"moengine/core/internal/supervisor"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "moe-core:", err)
		os.Exit(1)
	}
}

type config struct {
	root         string
	appsDir      string
	dataDir      string
	listen       string
	internal     string
	services     servicesConfig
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
	flag.StringVar(&c.root, "root", cwd, "MoEngine root directory (contains apps/, data/, config.json)")
	flag.StringVar(&c.appsDir, "apps", "", "apps directory (default <root>/apps)")
	flag.StringVar(&c.dataDir, "data", "", "data directory (default <root>/data)")
	flag.StringVar(&c.listen, "listen", "127.0.0.1:4532", "HTTP listen address (put a TLS reverse proxy in front)")
	flag.StringVar(&c.internal, "internal-listen", "127.0.0.1:4531", "internal API for app backends (MOE_INTERNAL_URL; loopback only)")
	flag.BoolVar(&c.services.enabled, "services", true, "run moe-services (notifications, channels, inbound)")
	flag.StringVar(&c.services.listen, "services-listen", "127.0.0.1:4530", "moe-services listen address (loopback only)")
	flag.StringVar(&c.services.python, "python", "", "Python for moe-services (default <root>/.venv/bin/python, else python3)")
	flag.BoolVar(&c.services.polling, "channel-polling", true, "poll iLink / Telegram bots; use --channel-polling=false when testing with copies of production data")
	flag.StringVar(&c.defaultTZ, "default-tz", "", "time zone for moe.yaml cron entries without tz (default: config.json default_timezone, else UTC)")
	flag.StringVar(&publicOrigin, "public-origin", "", "platform origin (default: public_origin in config.json)")
	flag.StringVar(&c.appSuffix, "app-suffix", "", "suffix for bare app hostnames (default: app_hostname_suffix in config.json)")
	flag.StringVar(&portRange, "app-ports", "20000-20999", "range for automatically assigned app ports")
	flag.Parse()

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

	// 平台域名和 App 后缀与旧引擎共用 config.json，保证两边一致。
	var file struct {
		PublicOrigin      string `json:"public_origin"`
		AppHostnameSuffix string `json:"app_hostname_suffix"`
		DefaultTimezone   string `json:"default_timezone"`
		ChannelConfig     struct {
			DefaultTimezone string `json:"default_timezone"`
		} `json:"channel_config"`
	}
	if data, err := os.ReadFile(filepath.Join(root, "config.json")); err == nil {
		if err := json.Unmarshal(data, &file); err != nil {
			return nil, fmt.Errorf("config.json: %w", err)
		}
	}
	if publicOrigin == "" {
		publicOrigin = file.PublicOrigin
	}
	if publicOrigin == "" {
		publicOrigin = "http://app.localhost:4532"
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
	for name, addr := range map[string]string{"--internal-listen": c.internal, "--services-listen": c.services.listen} {
		if host, _, err := net.SplitHostPort(addr); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		} else if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
			return nil, fmt.Errorf("%s must be a loopback address", name)
		}
	}
	c.services.dir = filepath.Join(root, "services")
	if c.services.python == "" {
		c.services.python = filepath.Join(root, ".venv", "bin", "python")
		if _, err := os.Stat(c.services.python); err != nil {
			c.services.python = "python3"
		}
	}
	if _, err := os.Stat(filepath.Join(root, "config.json")); err == nil {
		c.services.configPath = filepath.Join(root, "config.json")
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
	if c.services.enabled {
		add(c.services.listen, "moe-services")
	}
	return reserved
}

func run() error {
	c, err := loadConfig()
	if err != nil {
		return err
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	slog.SetDefault(logger)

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

	allocator, err := ports.New(db, c.portMin, c.portMax, reservedPorts(c))
	if err != nil {
		return err
	}
	platformHost := strings.ToLower(c.publicOrigin.Hostname())
	cronStore := cron.NewStore(db.DB(), c.defaultTZ)
	manager := apps.New(apps.Options{
		InternalURL:  "http://" + c.internal,
		Crons:        cronStore,
		AppsDir:      c.appsDir,
		DataDir:      c.dataDir,
		LogDir:       filepath.Join(c.dataDir, "logs"),
		PublicOrigin: c.publicOrigin,
		PlatformHost: platformHost,
		AppSuffix:    c.appSuffix,
		Logger:       logger,
	}, allocator, supervisor.New(marker))
	defer manager.Shutdown()

	accessStore := access.New(db.DB())
	resolver := &identity.Resolver{
		Auth:         authService,
		PublicOrigin: c.publicOrigin,
	}
	moeAPI := &moeapi.Handler{
		KV:     moeapi.NewKV(db.DB()),
		Files:  moeapi.NewFiles(db.DB(), c.dataDir, moeapi.DefaultMaxFileBytes),
		Logger: logger,
	}
	cronRunner := cron.NewRunner(cronStore, manager, logger)
	svc, err := startServices(c, marker, logger)
	if err != nil {
		return err
	}
	defer svc.Stop()
	handler := gateway.New(gateway.Options{
		Apps:         manager,
		Access:       accessStore,
		Auth:         authService,
		Identity:     resolver,
		PlatformHost: platformHost,
		Platform: platform.New(platform.Options{
			Apps: manager, Access: accessStore, Auth: authService, Identity: resolver, Logger: logger,
			Crons: cronStore, Runner: cronRunner, Services: svc,
		}),
		Moe:    moeAPI,
		Logger: logger,
	})
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
	}
	// 先监听，端口被占时直接失败，不去启动 App。
	listener, err := net.Listen("tcp", c.listen)
	if err != nil {
		return err
	}
	internalServer := &http.Server{
		Handler: internalapi.New(internalapi.Options{
			Apps: manager, Auth: authService, Moe: moeAPI, Crons: cronStore, Logger: logger, Services: svc,
		}),
		ReadHeaderTimeout: 10 * time.Second,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
	}
	internalListener, err := net.Listen("tcp", c.internal)
	if err != nil {
		return err
	}
	go internalServer.Serve(internalListener)
	defer internalServer.Close()

	result := manager.Reload(context.Background())
	logger.Info("apps loaded", "apps", len(manager.List()), "started", result.Started, "errors", result.Errors)
	logger.Info("moe-core listening", "listen", c.listen, "platform", c.publicOrigin.String(),
		"app_suffix", c.appSuffix, "internal", c.internal, "default_tz", c.defaultTZ)
	if users, err := authService.Users(context.Background()); err == nil && len(users) == 0 {
		logger.Warn("no users yet; create an admin with: moe-core user add <name> --admin")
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
	go func() { errs <- server.Serve(listener) }()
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
	server.Shutdown(ctx)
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

type servicesConfig struct {
	enabled    bool
	listen     string
	python     string
	polling    bool
	dir        string
	configPath string
}

// startServices 拉起 moe-services；--services=false 时返回 nil（通知接口返回 503）。
func startServices(c *config, marker string, logger *slog.Logger) (*services.Services, error) {
	if !c.services.enabled {
		logger.Warn("moe-services disabled; notifications are unavailable")
		return nil, nil
	}
	if _, err := os.Stat(filepath.Join(c.services.dir, "moe_services")); err != nil {
		return nil, fmt.Errorf("moe-services not found in %s (use --services=false to run without it)", c.services.dir)
	}
	log, err := applog.Open(filepath.Join(c.dataDir, "logs", services.ProcessID+".log"))
	if err != nil {
		return nil, err
	}
	if !c.services.polling {
		logger.Warn("channel polling disabled: iLink / Telegram messages are not received")
	}
	return services.Start(services.Options{
		Dir: c.services.dir, Python: c.services.python, Listen: c.services.listen, DataDir: c.dataDir,
		ConfigPath: c.services.configPath, InternalURL: "http://" + c.internal, Polling: c.services.polling, Marker: marker,
	}, log)
}
