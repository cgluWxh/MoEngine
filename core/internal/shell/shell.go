// Package shell keeps what differs between the shells that run moe in one
// place. Everything else writes commands for Bash and passes text through Text.
package shell

import (
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

type Kind int

const (
	Bash       Kind = iota // Any POSIX shell, or unknown.
	PowerShell             // 7, pwsh.exe
	Legacy                 // 5.1, powershell.exe. Mangles quotes and piped text.
)

// Hint follows instructions written before anyone knows which shell will run.
const Hint = "In PowerShell, write & $env:MOE_CLI wherever you see \"$MOE_CLI\"; moe's own output already uses the calling shell's syntax."

var powershell = strings.NewReplacer(
	`"$MOE_CLI"`, `& $env:MOE_CLI`,
	"```bash", "```powershell",
	`'\''`, `''`,
	`grep -n -A 20 `, `Select-String -SimpleMatch -Context 0,20 `,
)

var heredoc = regexp.MustCompile(`(?m)^(.+) <<'EOF'\n((?s:.*?))\nEOF$`)

// Text shows commands the way the calling shell needs them.
func Text(s string) string { return current().text(s) }

func (k Kind) text(s string) string {
	if k == Bash {
		return s
	}
	return powershell.Replace(heredoc.ReplaceAllString(s, "@'\n$2\n'@ | $1"))
}

// Value returns an argument, or standard input for "-".
func Value(arg string, limit int64) (string, error) {
	if arg != "-" {
		return arg, nil
	}
	data, err := io.ReadAll(io.LimitReader(os.Stdin, limit+1))
	if err != nil {
		return "", err
	}
	if int64(len(data)) > limit {
		return "", fmt.Errorf("standard input exceeds %d KiB", limit>>10)
	}
	text := strings.TrimPrefix(string(data), "\ufeff")
	if current() == Legacy && replaced(text) {
		fmt.Fprintln(os.Stderr, "moe: warning: Windows PowerShell may have replaced non-ASCII characters with ?. If so, first run in the same command: "+utf8Pipe)
	}
	return text, nil
}

const utf8Pipe = `$OutputEncoding = [Text.UTF8Encoding]::new($false)`

func replaced(s string) bool {
	return strings.Contains(s, "??") && !strings.ContainsFunc(s, func(r rune) bool { return r > 127 })
}

// Check refuses arguments whose quotes PowerShell before 7.3 dropped. They may
// still be valid JavaScript or text, with another meaning.
func Check() error {
	if current() == Bash || !lostQuotes(commandLine()) {
		return nil
	}
	return errors.New(`this PowerShell version removed double quotes from an argument, so nothing was run. Write \" for each double quote inside it, e.g. --state '{\"page\":5}'. For values containing spaces or longer text, pass - and pipe it in:
` + utf8Pipe + `
@'
{"page":5}
'@ | & $env:MOE_CLI ... --state -`)
}

var argument = regexp.MustCompile(`(?s)^"[^"]*\s[^"]*"$|^""$`)

// lostQuotes finds quotes in a raw command line that neither are escaped nor
// enclose a whole argument. The program has removed those.
func lostQuotes(line string) bool {
	line = strings.TrimSpace(line)
	if rest, ok := strings.CutPrefix(line, `"`); ok {
		_, line, _ = strings.Cut(rest, `"`)
	} else if i := strings.IndexAny(line, " \t"); i >= 0 {
		line = line[i:]
	} else {
		return false
	}
	start, quoted, escaped, slashes := -1, false, false, 0
	lost := func(arg string) bool {
		return !escaped && strings.Contains(arg, `"`) && !argument.MatchString(arg)
	}
	for i, r := range line {
		space := !quoted && (r == ' ' || r == '\t' || r == '\n' || r == '\r')
		if space {
			if start >= 0 && lost(line[start:i]) {
				return true
			}
			start, escaped = -1, false
		} else if start < 0 {
			start = i
		}
		if r == '"' {
			if slashes%2 == 1 {
				escaped = true
			} else {
				quoted = !quoted
			}
		}
		if r == '\\' {
			slashes++
		} else {
			slashes = 0
		}
	}
	return start >= 0 && lost(line[start:])
}
