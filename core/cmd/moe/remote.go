package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"

	"moengine/core/internal/cli"
	"moengine/core/internal/manifest"
)

// list 是可以重复出现的参数。
type list []string

func (l *list) String() string     { return strings.Join(*l, ",") }
func (l *list) Set(v string) error { *l = append(*l, v); return nil }

// runRemote 执行访问服务器的命令。
func runRemote(command string, args []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if command == "js" {
		if len(args) < 1 || len(args) > 2 {
			return errors.New("usage: moe js <instance> [javascript]")
		}
		var code string
		if len(args) == 1 || args[1] == "-" {
			data, err := io.ReadAll(io.LimitReader(os.Stdin, (256<<10)+1))
			if err != nil {
				return err
			}
			code = string(data)
		} else {
			code = args[1]
		}
		cfg, err := cli.LocalConfig()
		if err != nil {
			return err
		}
		return cli.New(cfg, os.Stdout).JavaScript(ctx, args[0], code)
	}
	flags := flag.NewFlagSet("moe "+command, flag.ContinueOnError)
	if command == "kv" || command == "files" {
		usage := flags.Usage
		flags.Usage = func() {
			fmt.Fprintln(flags.Output(), "Workspace data: use --local, including over Remote. See moe guide storage.")
			fmt.Fprintf(flags.Output(), "Browser SDK: /_moe/client.mjs is embedded. Inspect with moe sdk | grep -n -A 20 ' %s'\n", command)
			usage()
		}
	}
	var (
		initial      = flags.String("state", "", "moe show: initial Shared State JSON object")
		description  = flags.String("describe", "", "moe show: set initial resource notes only if empty (no append or overwrite)")
		handler      = flags.String("with", "", "moe show: select file handler (a registered app whose manifest declares a matching `open`, e.g. text-editor or pdf-reader)")
		refresh      = flags.Bool("refresh", false, "moe show: offer a web app reload (apply --state on acceptance); visible documents update automatically")
		show         = flags.Bool("show", false, "moe host: present beside this conversation")
		from         = flags.String("from", "", "a usageId referenced in this conversation: source for use, or read-only source for kv/files --local")
		fresh        = flags.Bool("fresh", false, "use: bind empty KV and Files")
		share        = flags.Bool("share", false, "use: share source KV and Files")
		copyData     = flags.Bool("copy", false, "use: snapshot source KV and Files")
		session      = flags.String("session", os.Getenv("MOE_CHAT_SESSION"), "target Lite conversation UUID")
		local        = flags.Bool("local", false, "use moe zergit for kv, files or invalidate")
		dir          = flags.String("dir", "", "project directory (default: nearest one with moe.yaml)")
		appFlag      = flags.String("app", "", "app name (default: name in moe.yaml)")
		upload       = flags.Bool("upload", false, "upload the files instead of deploying from git")
		includeIgn   = flags.Bool("include-ignored", false, "moe clone: also download files that .gitignore excludes (upload/manual apps)")
		yes          = flags.Bool("yes", false, "create the app without asking")
		force        = flags.Bool("force", false, "discard local changes in the server's checkout")
		lines        = flags.Int("n", 200, "number of log lines")
		follow       = flags.Bool("f", false, "keep printing new log lines")
		noOpen       = flags.Bool("no-browser", false, "do not open a browser")
		confirmName  = flags.String("confirm", "", "app name, to confirm moe delete without a prompt")
		none         = flags.Bool("none", false, "moe owner: make it a platform app without an owner")
		scope        = flags.String("scope", "", "moe kv / files: app or user (default: app, or user with --user)")
		currentUser  = flags.Bool("current-user", false, "Lite: use the current user's private data")
		userFlag     = flags.String("user", "", "moe kv / files: whose user-scope data (name or ID)")
		updatedAfter = flags.Int64("updated-after", 0, "moe kv ls: strictly newer than Unix milliseconds")
		prefix       = flags.String("prefix", "", "moe kv ls: only keys with this prefix")
		values       = flags.Bool("values", false, "moe kv ls: show the values")
		outFlag      = flags.String("o", "", "moe files get / data pull: output file (- = stdout)")
		nameFlag     = flags.String("as", "", "moe files put: file name (default: the file's name)")
		dbFlag       = flags.String("db", "", "moe sql: database path in DATA_DIR (default: the only one)")
		write        = flags.Bool("write", false, "moe sql: allow statements that change data")
		limit        = flags.Int("limit", 0, "moe sql: most rows to return (default 1000)")
		jsonOut      = flags.Bool("json", false, "moe sql: print the raw JSON result")
		method       = flags.String("X", "", "moe curl: HTTP method")
		bodyFlag     = flags.String("d", "", "moe curl: request body (@file reads a file, - reads stdin)")
		include      = flags.Bool("i", false, "moe curl: print the status line and headers")
		headers      list
		add          list
		remove       list
	)
	flags.Var(&add, "add", "add a member (repeatable)")
	flags.Var(&remove, "remove", "remove a member (repeatable)")
	flags.Var(&headers, "H", "moe curl: request header 'Name: value' (repeatable)")
	rest, err := parse(flags, args)
	if err != nil {
		return err
	}
	var config cli.Config
	if *handler != "" && command != "show" {
		return errors.New("--with requires moe show")
	}
	if *description != "" && command != "show" {
		return errors.New("--describe requires moe show")
	}
	if *initial != "" && command != "show" {
		return errors.New("--state requires moe show")
	}
	if *show && command != "host" {
		return errors.New("--show requires moe host")
	}
	if *currentUser {
		if !*local || (command != "kv" && command != "files" && command != "invalidate") || *userFlag != "" || (*scope != "" && *scope != "user") {
			return errors.New("--current-user requires local kv, files or invalidate and conflicts with --user or --scope app")
		}
		*scope = "user"
	}
	mode := ""
	for name, enabled := range map[string]bool{"fresh": *fresh, "share": *share, "copy": *copyData} {
		if enabled {
			if mode != "" || command != "use" {
				return errors.New("moe use requires exactly one of --fresh, --share, --copy")
			}
			mode = name
		}
	}
	if *from != "" && command != "use" && !(*local && (command == "kv" || command == "files")) {
		return errors.New("--from requires moe use, or kv/files with --local")
	}
	if *from != "" && *session == "" {
		return errors.New("--from requires a Lite conversation or --session UUID")
	}
	if command == "use" && (mode == "fresh") != (*from == "") {
		return errors.New("--share and --copy require --from <usageId>; --fresh takes no source")
	}
	if command == "use" && (len(rest) != 1 || mode == "") {
		return errors.New("usage: moe use <app|path> --fresh | --share --from <usageId> | --copy --from <usageId>")
	}
	if command == "state" || command == "use" || command == "host" || command == "unhost" || command == "show" || command == "migrate" || command == "context" || *local {
		switch command {
		case "state", "host", "show", "use", "unhost", "migrate", "context", "kv", "files", "invalidate":
		default:
			return errors.New("--local is only available for kv, files and invalidate")
		}
		config, err = cli.LocalConfig()

	} else {
		config, err = cli.LoadConfig()
	}
	if err != nil {
		return err
	}
	client := cli.New(config, os.Stdout)
	if command == "state" {
		if len(rest) == 2 && rest[0] == "get" && *session == os.Getenv("MOE_CHAT_SESSION") {
			return client.GetState(ctx, *session, rest[1])
		}
		if len(rest) != 3 || rest[0] != "set" || *session != os.Getenv("MOE_CHAT_SESSION") {
			return errors.New("usage: moe state get <ref> | moe state set <ref> '<json>'")
		}
		return client.SetState(ctx, *session, rest[1], rest[2])
	}
	if command == "use" {
		return client.Use(ctx, rest[0], *session, mode, *from)
	}
	if *local && (command == "kv" || command == "files" || command == "invalidate") {
		client.SetLocalSession(*session, *from)
		if *scope == "user" && *userFlag == "" {
			*userFlag = "@current"
		}
		if *appFlag != "" {
			*appFlag, err = client.ResolveLocal(ctx, *appFlag)
			if err != nil {
				return err
			}
		}
	}

	// app 依次取：位置参数（allowPositional）、--app、moe.yaml。
	app := func(allowPositional bool) (string, error) {
		if allowPositional && len(rest) > 0 {
			name := rest[0]
			rest = rest[1:]
			return name, nil
		}
		if *appFlag != "" {
			return *appFlag, nil
		}
		project, err := projectDir(*dir)
		if err != nil {
			return "", fmt.Errorf("%w; pass the app name", err)
		}
		mf, err := manifest.Load(project, "")
		if err != nil {
			return "", err
		}
		return mf.Name, nil
	}
	done := func() error {
		if len(rest) > 0 {
			return fmt.Errorf("unexpected argument %q", rest[0])
		}
		return nil
	}
	// withApp 用于 "moe <command> [app]" 这类命令。
	withApp := func(run func(string) error) error {
		name, err := app(true)
		if err != nil {
			return err
		}
		if err := done(); err != nil {
			return err
		}
		return run(name)
	}

	switch command {
	case "migrate":
		if len(rest) != 2 {
			return errors.New("usage: moe migrate <source> <destination>")
		}
		return client.Migrate(ctx, rest[0], rest[1])
	case "context":
		if err := done(); err != nil {
			return err
		}
		return client.LocalContext(ctx, *session)
	case "show":
		if len(rest) != 1 {
			return errors.New("usage: moe show <app|file> [--describe 'notes'] [--with handler] [--refresh] [--state '<json>'] [--session UUID]")
		}
		return client.Show(ctx, rest[0], *session, *refresh, *handler, *initial, *description)
	case "host", "unhost":
		if len(rest) > 1 || command == "unhost" && len(rest) != 1 {
			return errors.New("usage: moe host [dir] | moe unhost <app>")
		}
		arg := *dir
		if len(rest) == 1 {
			arg = rest[0]
		} else if arg, err = projectDir(arg); err != nil {
			return err
		}
		target := ""
		if *show {
			target = *session
			if target == "" {
				return errors.New("--show 需要 Lite 会话或 --session UUID")
			}
		}
		return client.Host(ctx, arg, command == "unhost", target)
	case "invalidate":
		if len(rest) != 1 {
			return errors.New("usage: moe invalidate <topic> [--app name] [--user U] [--local]")
		}
		name, err := app(false)
		if err != nil {
			return err
		}
		return client.Invalidate(ctx, name, cli.DataScope{Scope: *scope, User: *userFlag}, rest[0])
	case "login":
		server := config.Server
		if len(rest) > 0 {
			server, rest = rest[0], rest[1:]
		}
		if err := done(); err != nil {
			return err
		}
		if server == "" {
			return errors.New("usage: moe login <server>")
		}
		return client.Login(ctx, server, !*noOpen)
	case "logout":
		return errors.Join(done(), client.Logout(ctx))
	case "whoami":
		return errors.Join(done(), client.WhoAmI(ctx))
	case "apps":
		return errors.Join(done(), client.Apps(ctx))
	case "deploy":
		if err := done(); err != nil {
			return err
		}
		project, err := projectDir(*dir)
		if err != nil {
			return err
		}
		opts := cli.DeployOptions{Dir: project, App: *appFlag, Upload: *upload, Yes: *yes, Force: *force}
		if info, err := os.Stdin.Stat(); err == nil && info.Mode()&os.ModeCharDevice != 0 {
			opts.Confirm = confirm
		}
		return client.Deploy(ctx, opts)
	case "clone":
		name, err := app(true)
		if err != nil {
			return err
		}
		target := ""
		if len(rest) > 0 {
			target, rest = rest[0], rest[1:]
		}
		if err := done(); err != nil {
			return err
		}
		return client.Clone(ctx, cli.CloneOptions{App: name, Dir: target, IncludeIgnored: *includeIgn})
	case "pull":
		return withApp(func(name string) error { return client.Pull(ctx, name, *force) })
	case "status":
		return withApp(func(name string) error { return client.Status(ctx, name) })
	case "restart", "start", "stop", "enable", "disable":
		return withApp(func(name string) error { return client.Action(ctx, name, command) })
	case "logs":
		return withApp(func(name string) error { return client.Logs(ctx, name, *lines, *follow) })
	case "deploys":
		if len(rest) > 0 && rest[0] == "show" {
			if len(rest) != 2 {
				return errors.New("usage: moe deploys show <id>")
			}
			id, err := strconv.ParseInt(rest[1], 10, 64)
			if err != nil {
				return fmt.Errorf("invalid deploy id %q", rest[1])
			}
			return client.ShowDeploy(ctx, id)
		}
		return withApp(func(name string) error { return client.Deploys(ctx, name) })
	case "access":
		mode := ""
		if len(rest) > 0 {
			mode, rest = rest[0], rest[1:]
		}
		name, err := app(false)
		if err != nil {
			return err
		}
		if err := done(); err != nil {
			return err
		}
		return client.Access(ctx, name, mode, add, remove)
	case "port":
		port := 0
		if len(rest) > 0 {
			if port, err = strconv.Atoi(rest[0]); err != nil || port <= 0 {
				return fmt.Errorf("invalid port %q", rest[0])
			}
			rest = rest[1:]
		}
		name, err := app(false)
		if err != nil {
			return err
		}
		if err := done(); err != nil {
			return err
		}
		return client.Port(ctx, name, port)
	case "delete":
		name, err := app(true)
		if err != nil {
			return err
		}
		if err := done(); err != nil {
			return err
		}
		answer := *confirmName
		if answer == "" {
			if info, err := os.Stdin.Stat(); err != nil || info.Mode()&os.ModeCharDevice == 0 {
				return fmt.Errorf("deleting %s cannot be undone; pass --confirm %s", name, name)
			}
			fmt.Fprintf(os.Stderr, "删除 %s 的代码、数据、KV 和文件，之后找不回。输入应用名确认：", name)
			answer, _ = bufio.NewReader(os.Stdin).ReadString('\n')
			answer = strings.TrimSpace(answer)
		}
		return client.Delete(ctx, name, answer)
	case "owner":
		username := ""
		if len(rest) > 0 {
			username, rest = rest[0], rest[1:]
		}
		if username == "" && !*none {
			return errors.New("usage: moe owner <user> [--app name] | moe owner --none [--app name]")
		}
		name, err := app(false)
		if err != nil {
			return err
		}
		if err := done(); err != nil {
			return err
		}
		return client.SetOwner(ctx, name, username)
	case "env":
		return runEnv(ctx, client, rest, app)
	case "kv", "files", "data", "sql", "curl":
		name, err := app(false)
		if err != nil {
			return err
		}
		return runData(ctx, client, command, rest, name, dataFlags{
			scope: cli.DataScope{Scope: *scope, User: *userFlag}, prefix: *prefix, updatedAfter: *updatedAfter, values: *values, out: *outFlag, fileName: *nameFlag,
			db: *dbFlag, write: *write, limit: *limit, json: *jsonOut, force: *force, method: *method, body: *bodyFlag,
			include: *include, headers: headers, dir: *dir,
		})
	case "git":
		if len(rest) != 1 || rest[0] != "key" {
			return errors.New("usage: moe git key")
		}
		return client.GitKey(ctx)
	}
	return fmt.Errorf("unknown command %q; see moe help", command)
}

func confirm(question string) bool {
	fmt.Fprintf(os.Stderr, "%s [y/N] ", question)
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes"
}

// runEnv 处理 moe env：不带子命令列出名字；set KEY=value ...；rm KEY ...。
// set KEY（不带 =）从标准输入读值，避免密钥留在 shell 历史里。
func runEnv(ctx context.Context, client *cli.Client, rest []string, app func(bool) (string, error)) error {
	action := ""
	if len(rest) > 0 && (rest[0] == "set" || rest[0] == "rm" || rest[0] == "list") {
		action, rest = rest[0], rest[1:]
	}
	switch action {
	case "", "list":
		name, err := app(action == "")
		if err != nil {
			return err
		}
		return client.EnvList(ctx, name)
	case "set":
		vars := map[string]string{}
		for _, arg := range rest {
			name, value, found := strings.Cut(arg, "=")
			if !found {
				data, err := readSecret()
				if err != nil {
					return fmt.Errorf("%s: %w", arg, err)
				}
				value = data
			}
			vars[name] = value
		}
		if len(vars) == 0 {
			return errors.New("usage: moe env set KEY=value ... [--app name]   (KEY alone reads the value from stdin)")
		}
		name, err := app(false)
		if err != nil {
			return err
		}
		return client.EnvSet(ctx, name, vars)
	default: // rm
		if len(rest) == 0 {
			return errors.New("usage: moe env rm KEY ... [--app name]")
		}
		name, err := app(false)
		if err != nil {
			return err
		}
		return client.EnvRemove(ctx, name, rest)
	}
}

// readSecret 从标准输入读一个值（去掉末尾换行）。终端里不读，要求用 KEY=value 或管道。
func readSecret() (string, error) {
	if info, err := os.Stdin.Stat(); err != nil || info.Mode()&os.ModeCharDevice != 0 {
		return "", errors.New("write KEY=value, or pipe the value in: printf %s \"$VALUE\" | moe env set KEY")
	}
	data, err := io.ReadAll(io.LimitReader(os.Stdin, 32<<10))
	if err != nil {
		return "", err
	}
	return strings.TrimRight(string(data), "\r\n"), nil
}

type dataFlags struct {
	updatedAfter               int64
	scope                      cli.DataScope
	prefix, out, fileName      string
	db, method, body, dir      string
	values, write, json, force bool
	include                    bool
	limit                      int
	headers                    []string
}

// runData 处理看和改线上数据的命令：kv、files、data、sql、curl。
func runData(ctx context.Context, client *cli.Client, command string, rest []string, app string, f dataFlags) error {
	need := func(n int, usage string) error {
		if len(rest) != n {
			return errors.New("usage: " + usage)
		}
		return nil
	}
	help := "moe help"
	if command == "data" {
		help = "moe help publish"
	}
	sub := ""
	if command == "kv" || command == "files" || command == "data" {
		if len(rest) == 0 {
			return fmt.Errorf("usage: moe %s <ls|...>; see %s", command, help)
		}
		sub, rest = rest[0], rest[1:]
	}
	switch command + " " + sub {
	case "kv ls":
		if err := need(0, "moe kv ls [--scope app|user] [--user U] [--prefix P] [--updated-after MS] [--values]"); err != nil {
			return err
		}
		return client.KVListAfter(ctx, app, f.scope, f.prefix, f.values, f.updatedAfter)
	case "kv get":
		if err := need(1, "moe kv get <key> [--scope app|user] [--user U]"); err != nil {
			return err
		}
		return client.KVGet(ctx, app, f.scope, rest[0])
	case "kv set":
		if err := need(2, "moe kv set <key> <json> [--scope app|user] [--user U]   (json - reads stdin)"); err != nil {
			return err
		}
		value := rest[1]
		if value == "-" {
			data, err := io.ReadAll(io.LimitReader(os.Stdin, 2<<20))
			if err != nil {
				return err
			}
			value = string(data)
		}
		return client.KVSet(ctx, app, f.scope, rest[0], value)
	case "kv rm":
		if err := need(1, "moe kv rm <key> [--scope app|user] [--user U]"); err != nil {
			return err
		}
		return client.KVDelete(ctx, app, f.scope, rest[0])
	case "files ls":
		if err := need(0, "moe files ls [--scope app|user] [--user U]"); err != nil {
			return err
		}
		return client.FilesList(ctx, app, f.scope)
	case "files get":
		if err := need(1, "moe files get <id> [-o file]"); err != nil {
			return err
		}
		return client.FilesGet(ctx, app, rest[0], f.out)
	case "files put":
		if err := need(1, "moe files put <file> [--scope app|user] [--user U] [--as NAME]"); err != nil {
			return err
		}
		return client.FilesPut(ctx, app, f.scope, rest[0], f.fileName)
	case "files rm":
		if err := need(1, "moe files rm <id>"); err != nil {
			return err
		}
		return client.FilesDelete(ctx, app, rest[0])
	case "data ls":
		if err := need(0, "moe data ls"); err != nil {
			return err
		}
		return client.DataList(ctx, app)
	case "data pull":
		if err := need(1, "moe data pull <path in DATA_DIR> [-o file] [--force]"); err != nil {
			return err
		}
		out := f.out
		if out == "" {
			// 默认放进本地 moe dev 的数据目录，之后 moe dev 就能用线上的数据复现问题。
			project, err := projectDir(f.dir)
			if err != nil {
				return fmt.Errorf("%w; pass -o <file>", err)
			}
			out = filepath.Join(project, ".moe", "dev", "apps", app, filepath.FromSlash(rest[0]))
		}
		return client.DataPull(ctx, app, rest[0], out, f.force)
	case "sql ":
		query := strings.Join(rest, " ")
		if len(rest) == 0 {
			if info, err := os.Stdin.Stat(); err != nil || info.Mode()&os.ModeCharDevice != 0 {
				return errors.New("usage: moe sql [--db path] [--write] [--limit N] [--json] \"<SQL>\"   (or pipe the SQL in)")
			}
			data, err := io.ReadAll(io.LimitReader(os.Stdin, 1<<20))
			if err != nil {
				return err
			}
			query = string(data)
		}
		return client.SQL(ctx, app, f.db, query, f.write, f.limit, f.json)
	case "curl ":
		if err := need(1, "moe curl [-X METHOD] [-d body] [-H 'Name: value'] [-i] <path>"); err != nil {
			return err
		}
		opts := cli.CurlOptions{Method: f.method, Path: rest[0], Headers: f.headers, Include: f.include}
		switch {
		case f.body == "-":
			opts.Body = os.Stdin
		case strings.HasPrefix(f.body, "@"):
			file, err := os.Open(f.body[1:])
			if err != nil {
				return err
			}
			defer file.Close()
			opts.Body = file
		case f.body != "":
			opts.Body = strings.NewReader(f.body)
		}
		return client.Curl(ctx, app, opts)
	}
	return fmt.Errorf("unknown subcommand %q for moe %s; see %s", sub, command, help)
}
