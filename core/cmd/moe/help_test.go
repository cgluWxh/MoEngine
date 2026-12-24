package main

import (
	"bytes"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Help for one command names only what that command accepts.
func TestCommandHelp(t *testing.T) {
	for _, text := range []string{usage, publishUsage} {
		for _, m := range regexp.MustCompile(`(?m)^  moe ([a-z]+(?: \| [a-z]+)*)`).FindAllStringSubmatch(text, -1) {
			for _, command := range strings.Split(m[1], " | ") {
				var out bytes.Buffer
				if err := help(&out, command); err != nil || out.Len() == 0 || strings.Count(out.String(), "\n") > 25 {
					t.Errorf("%s: %v\n%s", command, err, &out)
				}
			}
		}
	}
	for command, text := range commandHelp {
		flags, ok := commandFlags[command]
		if !ok {
			continue
		}
		for _, m := range regexp.MustCompile(`--([a-z-]+)`).FindAllStringSubmatch(text, -1) {
			if !slices.Contains(flags, m[1]) && !(command == "describe" && m[1] == "stdin") {
				t.Errorf("%s help mentions --%s, which it does not accept", command, m[1])
			}
		}
	}
	if help(&bytes.Buffer{}, "nope") == nil {
		t.Error("help for an unknown command")
	}
}

// Every command builds its own flag set; a foreign flag fails in one line.
func TestForeignFlags(t *testing.T) {
	for command := range commandFlags {
		if err := runRemote(command, []string{"--help"}); err != nil {
			t.Errorf("%s: %v", command, err)
		}
		err := runRemote(command, []string{"--not-a-flag"})
		if err == nil || strings.Contains(err.Error(), "\n") || !strings.Contains(err.Error(), "moe help "+command) {
			t.Errorf("%s: %v", command, err)
		}
	}
}
