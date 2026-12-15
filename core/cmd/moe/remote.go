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
	flags := flag.NewFlagSet("moe "+command, flag.ContinueOnError)
	var (
		dir         = flags.String("dir", "", "project directory (default: nearest one with moe.yaml)")
		appFlag     = flags.String("app", "", "app name (default: name in moe.yaml)")
		upload      = flags.Bool("upload", false, "upload the files instead of deploying from git")
		yes         = flags.Bool("yes", false, "create the app without asking")
		force       = flags.Bool("force", false, "discard local changes in the server's checkout")
		lines       = flags.Int("n", 200, "number of log lines")
		follow      = flags.Bool("f", false, "keep printing new log lines")
		noOpen      = flags.Bool("no-browser", false, "do not open a browser")
		confirmName = flags.String("confirm", "", "app name, to confirm moe delete without a prompt")
		none        = flags.Bool("none", false, "moe owner: make it a platform app without an owner")
		add         list
		remove      list
	)
	flags.Var(&add, "add", "add a member (repeatable)")
	flags.Var(&remove, "remove", "remove a member (repeatable)")
	rest, err := parse(flags, args)
	if err != nil {
		return err
	}
	config, err := cli.LoadConfig()
	if err != nil {
		return err
	}
	client := cli.New(config, os.Stdout)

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
