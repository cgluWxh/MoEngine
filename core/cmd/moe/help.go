package main

import (
	"flag"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
)

// commandFlags is what each server or workspace command accepts. A flag outside
// its command is an error, and help never lists it.
var commandFlags = map[string][]string{
	"show": {"state", "describe", "with", "port", "refresh", "session"}, "context": {"session"}, "state": {},
	"use": {"fresh", "share", "copy", "from", "session"}, "host": {"show", "dir", "session"}, "unhost": {}, "migrate": {},
	"kv":         {"local", "app", "current-user", "from", "prefix", "updated-after", "values", "scope", "user", "dir", "session"},
	"files":      {"local", "app", "current-user", "from", "o", "as", "scope", "user", "dir", "session"},
	"invalidate": {"local", "app", "current-user", "scope", "user", "dir", "session"},
	"login":      {"no-browser"}, "logout": {}, "whoami": {}, "apps": {}, "git": {},
	"deploy": {"upload", "yes", "force", "app", "dir"}, "clone": {"include-ignored", "app", "dir"}, "pull": {"force", "app", "dir"},
	"status": {"app", "dir"}, "restart": {"app", "dir"}, "start": {"app", "dir"}, "stop": {"app", "dir"}, "enable": {"app", "dir"}, "disable": {"app", "dir"},
	"logs": {"n", "f", "app", "dir"}, "deploys": {"app", "dir"}, "access": {"add", "remove", "app", "dir"}, "port": {"app", "dir"},
	"delete": {"confirm", "app", "dir"}, "owner": {"none", "app", "dir"}, "env": {"app", "dir"},
	"data": {"o", "force", "app", "dir"}, "sql": {"db", "write", "limit", "json", "app", "dir"}, "curl": {"X", "d", "H", "i", "app", "dir"},
}

// commandHelp covers what is used inside a conversation. Each entry stands on
// its own, so one failed attempt needs one lookup. Other commands show their
// lines from the usage text and their flags.
var commandHelp = map[string]string{
	"show": `moe show <file|app> [flags] — open something beside the chat, or bring it to a place

Paths work as in the shell, relative to the current directory. The file must be
inside the conversation's working directory. An app is an .html file, a project
directory or a registered name.

  --state '<json>'    where to look, or launch values for an app:
                      PDF {"page":5} or {"find":"short phrase"}; Markdown {"find":"..."};
                      text {"line":132}; audio and video {"currentTime":83.4}; - reads stdin
  --describe 'note'   leave a note on the result; only fills empty notes
  --with text-editor  read HTML or Markdown as source
  --port N            show the service this file started, now on localhost:N
  --refresh           after changing an app's code: ask the user to reload it
  --session UUID      another conversation (default: this one)

  moe show ./paper.pdf --state '{"page":5}'
  moe show ./pendulum.html --state '{"length":2}'

Prints a ref for state and js. More: moe guide lite
`,
	"context": `moe context [--session UUID] — list other workspace conversations, resources, live state and refs
session is the workbench ID; native is the agent's own session ID when known.

Read-only: it doesn't change what the user sees.
`,
	"state": `moe state get <ref>            read the current state
moe state set <ref> '<json>'   replace the named top-level fields (- reads stdin)

show and context print refs, and which fields are writable.
  moe state set <ref> '{"page":5}'
`,
	"js": `moe js <ref> '<javascript>'     run in the user's live app and print the result
moe js <ref> -                  the same, reading the script from stdin

An expression returns its value; use return in longer scripts. Effects are real
and may persist. Works in file viewers too; prefer state set where it is enough.
`,
	"describe": `moe describe <path|app|resourceId>             read the notes on a resource
moe describe <path|app|resourceId> '<text>'    replace them ('' clears)
moe describe <path|app|resourceId> --stdin     replace them from stdin (UTF-8, 16 KiB)

A resource is known once it has been shown.
`,
	"use": `moe use <app|path> --fresh                     start with empty data
moe use <app|path> --share --from <usageId>    keep working on the same records
moe use <app|path> --copy --from <usageId>     independent copy of the records

Binds an existing app's data to this work and shows it. Plain moe show uses the
app's default data. Read first: moe guide reuse
`,
	"host": `moe host [dir] [--show] — register a multi-file app (a directory with moe.yaml)

A single HTML file needs no registration: moe show ./app.html. See moe guide app.
`,
	"unhost": `moe unhost <app> — remove an app from the workspace; its data and source stay
`,
	"migrate": `moe migrate <source> <destination> — point an existing app at source you have moved

Keeps its identity and data. It doesn't move files.
`,
	"kv": `moe kv ls  --local --app <app> [--prefix P] [--values] [--updated-after MS]
moe kv get <key> --local --app <app>
moe kv set <key> '<json>' --local --app <app>      (- reads stdin)
moe kv rm  <key> --local --app <app>

  --local             workspace data, also over Remote; without it, a published app's
  --app               registered name or path, e.g. ./quiz.html
  --current-user      what the page's moe.kv('user') sees; default is shared 'app' data
  --from <usageId>    read a referenced use without binding it

More: moe guide storage. In a page: moe sdk | grep -n -A 20 ' kv'
For a published app use --scope app|user and --user U instead of --current-user.
`,
	"files": `moe files ls  --local --app <app>
moe files get <id> --local --app <app> [-o file]
moe files put <file> --local --app <app> [--as NAME]
moe files rm  <id> --local --app <app>

  --local             workspace data, also over Remote; without it, a published app's
  --app               registered name or path, e.g. ./quiz.html
  --current-user      what the page's moe.files sees by default; the CLI default is shared 'app' data
  --from <usageId>    read a referenced use without binding it

More: moe guide storage. In a page: moe sdk | grep -n -A 20 ' files'
For a published app use --scope app|user and --user U instead of --current-user.
`,
	"invalidate": `moe invalidate <topic> --local --app <app> [--current-user]

Tell open pages that subscribed with moe.subscribe(topic) to read again.
KV changes already do this. For a published app omit --local; --user U selects a user.
`,
	"guide": `moe guide [topic] — how to do things; without a topic, the list
`,
	"sdk": `moe sdk [client.mjs|ui.css|theme.css] — print the source pages load from /_moe/
`,
	"preinstalled": `moe preinstalled diff <name> [--stat] [--base DIR] — your changes to a preinstalled app
`,
}

func help(out io.Writer, command string) error {
	if text, ok := commandHelp[command]; ok {
		fmt.Fprint(out, text)
		return nil
	}
	lines := usageLines(command)
	if lines == "" {
		return fmt.Errorf("unknown command %q; see moe help", command)
	}
	fmt.Fprint(out, lines)
	return nil
}

var usageCommand = regexp.MustCompile(`^  moe ([a-z]+(?: \| [a-z]+)*)`)

// usageLines returns a command's own lines from the usage texts.
func usageLines(command string) string {
	var out strings.Builder
	matched := false
	for _, line := range strings.Split(usage+"\n"+publishUsage, "\n") {
		if m := usageCommand.FindStringSubmatch(line); m != nil {
			matched = slices.Contains(strings.Split(m[1], " | "), command)
		} else if !strings.HasPrefix(line, "        ") {
			matched = false
		}
		if matched {
			out.WriteString(strings.TrimPrefix(line, "  ") + "\n")
		}
	}
	return out.String()
}

// only narrows the shared flag definitions to one command and gives it its help.
func only(all *flag.FlagSet, command string) *flag.FlagSet {
	flags := flag.NewFlagSet(all.Name(), flag.ContinueOnError)
	for _, name := range commandFlags[command] {
		f := all.Lookup(name)
		flags.Var(f.Value, f.Name, f.Usage)
	}
	flags.SetOutput(io.Discard)
	return flags
}

func printCommandHelp(out io.Writer, command string, flags *flag.FlagSet) {
	_ = help(out, command)
	if _, ok := commandHelp[command]; !ok && len(commandFlags[command]) > 0 {
		fmt.Fprintln(out, "\nFlags")
		flags.SetOutput(out)
		flags.PrintDefaults()
	}
}
