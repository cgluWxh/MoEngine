// moe 是 MoEngine 的命令行工具。命令列表见 usage。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"

	"moengine/core/internal/cli"
	"moengine/core/internal/lite"
	"moengine/core/internal/manifest"
	"moengine/core/internal/moeapi"
	"moengine/core/internal/shell"
)

const publishUsage = `moe — Publish and manage hosted apps

Run moe guide publish for the publishing workflow. Choose who can access the app
before deploying. Local workspace data is not automatically uploaded.

Develop and test locally before publishing
  moe init [name] [--kind static|flask]
                                  create a new project here (moe.yaml, example, AGENTS.md)
  moe check                       validate the project and moe.yaml
  moe dev [--port 3000] [--user owner|alice|bob|guest] [--no-build] [--reset] [--notify]
                                  run the project locally, outside the Lite workbench
  moe dev cron list               list the app's cron jobs
  moe dev cron run <name|path>    run one cron job now
  moe dev inbound [--user U] <text>
                                  simulate an incoming message

Server
  moe login <server>              sign in with a code confirmed in the browser
  moe logout | whoami
  moe deploy [--upload] [--yes] [--force]
                                  deploy the project in the current directory
                                  (from git when committed and pushed)
  moe clone [app] [dir] [--include-ignored]
                                  get the app's code to develop it locally: git apps are
                                  cloned from the repo; uploaded ones are downloaded from
                                  the server (without .gitignore'd files, unless asked)
  moe pull [app] [--force]        update from the server's git checkout and restart
  moe apps                        list apps
  moe status [app]
  moe logs [app] [-n 200] [-f]
  moe deploys [app]               recent deploys
  moe deploys show <id>           log of one deploy
  moe restart | start | stop [app]
                                  start / stop only change the current state
  moe enable | disable [app]      also start / stop now; persists across core restarts
  moe delete [app]                delete the app, its data, KV and files (cannot be undone)
  moe owner <user> [--app name]   change the owner (admin only); --none = platform app
  moe env [app]                   list environment variable names (values are never shown)
  moe env set KEY=value ... [--app name]   set; a bare KEY reads the value from stdin
  moe env rm KEY ... [--app name]
  moe access [public|login|private] [--add user] [--remove user] [--app name]
  moe port [N] [--app name]
  moe git key                     the server's SSH public key

Data (owner and admins; for debugging live data)
  moe kv ls|get|set|rm [key [json]] [--scope app|user] [--user U] [--prefix P] [--updated-after MS] [--values]
                                  platform KV; --user U reads or writes that user's data
  moe files ls|get|put|rm [id|file] [--scope app|user] [--user U] [-o out] [--as NAME]
                                  platform Files
  moe data ls                     files in the app's DATA_DIR
  moe data pull <path> [-o file] [--force]
                                  download one (SQLite: a consistent snapshot); default
                                  goes to .moe/dev/apps/<app>/ so moe dev can use it
  moe sql [--db path] [--write] [--limit N] [--json] "<SQL>"
                                  run one statement on a SQLite database in DATA_DIR;
                                  read-only unless --write
  moe curl [-X M] [-d body] [-H 'N: v'] [-i] <path>
                                  call the app itself as yourself (an owner)

  moe invalidate <topic> [--user U] [--app name]

[app] defaults to the name in moe.yaml. --dir points at another project directory.
`

const usage = `moe — MoEngine local workbench

Workspace
  moe zergit [--local]              open workbench or force local only
  moe zergit --update-apps          ask again about newer versions of preinstalled apps you changed
  moe zergit --revoke-core          revoke Core access
  moe zergit --revoke-devices       forget all remote device pairings
  moe host [dir] [--show]         register a static project and optionally show it in Chat
  moe show <app|file> [--describe 'notes'] [--with handler] [--refresh] [--state '<json>'] [--session UUID]  present in Lite; --describe only fills empty notes
  moe use <app|path> --fresh      bind an empty data space and show the app
  moe use <app|path> --share|--copy --from <usageId>   bind a referenced use's data
  moe migrate <source> <destination> move a Lite registration, not source files
  moe state get <ref>             read one live snapshot
  moe state set <ref> '<json>'    adjust supported state (- reads JSON from stdin, also for show --state)
  moe js <ref> [javascript]       run in a live workspace app (default: stdin)
  moe describe <path|app|resourceId> [text|--stdin]   read or write a resource description (UTF-8, 16 KiB; '' clears)
  moe context [--session UUID]    list workspace conversations, resources and live state on the sending page
  moe unhost <app>                remove a project from Lite without deleting data
  moe preinstalled diff <name> [--stat] [--base DIR]  show local changes to a preinstalled app
  moe guide [topic]               start with moe guide lite for shared work
  moe sdk [client.mjs|ui.css|theme.css]  print embedded source (default: client.mjs)

Local persistent data
  moe kv ls|get|set|rm [key [json]] --local [--app name]
  moe files ls|get|put|rm [id|file] --local [--app name]
  moe invalidate <topic> --local [--user U] [--app name]
  --current-user                  private scope for local kv, files and invalidate
  --from <usageId>                read-only: one kv/files read from a referenced use

CLI
  moe version                     show version information
  moe update [--check] [--force]  update moe from the latest GitHub release

To publish a public app that stays available independently of this node, see moe help publish.
Details and examples for one command: moe help <command>.
`

func main() {
	err := shell.Check()
	if err == nil {
		err = run(os.Args[1:])
	}
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, "moe:", shell.Text(err.Error()))
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		fmt.Print(usage)
		return nil
	}
	if len(args) == 2 && ((args[0] == "help" && args[1] == "publish") || (args[0] == "publish" && args[1] == "help")) {
		fmt.Print(publishUsage)
		return nil
	}
	if len(args) == 2 && args[0] == "help" {
		return runHelp(args[1])
	}
	if len(args) > 1 && (args[1] == "--help" || args[1] == "-h") {
		// Commands with free-form arguments must not take --help for one.
		if _, ok := commandHelp[args[0]]; ok || args[0] == "zergit" {
			return help(os.Stdout, args[0])
		}
	}
	switch args[0] {
	case "zergit":
		revoke := len(args) == 2 && (args[1] == "--revoke-core" || args[1] == "--revoke-devices")
		for _, arg := range args[1:] {
			if !revoke && arg != "--local" && arg != "--update-apps" {
				return errors.New("usage: moe zergit [--local] [--update-apps] | --revoke-core | --revoke-devices")
			}
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		return lite.Serve(ctx, cli.OpenBrowser, args[1:]...)
	case "describe":
		cfg, err := cli.LocalConfig()
		if err != nil {
			return err
		}
		return cli.New(cfg, os.Stdout).Describe(context.Background(), args[1:], os.Stdin)
	case "preinstalled":
		return runPreinstalled(args[1:], os.Stdout)
	case "dev":
		return runDev(args[1:])
	case "js", "state", "host", "show", "use", "migrate", "context", "unhost", "invalidate", "login", "logout", "whoami", "deploy", "clone", "pull", "apps", "status", "logs", "deploys", "restart", "start", "stop", "enable", "disable", "access", "port", "delete", "owner", "env", "git", "kv", "files", "data", "sql", "curl":
		return runRemote(args[0], args[1:])
	case "version", "update":
		return runSelf(args[0], args[1:])
	case "init":
		return runInit(args[1:])
	case "check":
		return runCheck(args[1:])
	case "guide":
		return runGuide(args[1:])
	case "sdk":
		name := "client.mjs"
		if len(args) == 2 {
			name = args[1]
		}
		source, ok := moeapi.SDKSource(name)
		if !ok || len(args) > 2 {
			return errors.New("usage: moe sdk [client.mjs|ui.css|theme.css]")
		}
		_, err := fmt.Print(source)
		return err
	case "help", "-h", "--help":
		fmt.Print(usage)
		return nil
	}
	return fmt.Errorf("unknown command %q; see moe help", args[0])
}

func runHelp(command string) error {
	if _, ok := commandFlags[command]; ok {
		return runRemote(command, []string{"--help"})
	}
	return help(os.Stdout, command)
}

// projectDir 返回项目目录：指定了就用指定的，否则从当前目录向上找 moe.yaml。
func projectDir(dir string) (string, error) {
	if dir != "" {
		return filepath.Abs(dir)
	}
	current, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(current, manifest.FileName)); err == nil {
			return current, nil
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", errors.New("no moe.yaml in this directory or above")
		}
		current = parent
	}
}

// parse 允许参数出现在位置参数后面（标准库遇到第一个位置参数就停止解析）。
func parse(flags *flag.FlagSet, args []string) ([]string, error) {
	var rest []string
	for {
		if err := flags.Parse(args); err != nil {
			return nil, err
		}
		if flags.NArg() == 0 {
			return rest, nil
		}
		rest = append(rest, flags.Arg(0))
		args = flags.Args()[1:]
	}
}
