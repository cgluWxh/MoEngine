// moe 是 MoEngine 的命令行工具。
//
//	moe dev [--dir DIR] [--port 3000] [--user owner] [--no-build] [--reset]
//	moe dev cron list
//	moe dev cron run <name|path>
//	moe dev inbound [--user alice] <text>
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"moengine/core/internal/manifest"
)

const usage = `moe — MoEngine command line

  moe dev [--port 3000] [--user owner|alice|bob|guest] [--no-build] [--reset]
                                  run the app in the current directory locally
  moe dev cron list               list the app's cron jobs
  moe dev cron run <name|path>    run one cron job now
  moe dev inbound [--user U] <text>
                                  simulate an incoming message

All commands accept --dir to point at a project directory.
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, "moe:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		fmt.Print(usage)
		return nil
	}
	switch args[0] {
	case "dev":
		return runDev(args[1:])
	case "help", "-h", "--help":
		fmt.Print(usage)
		return nil
	}
	return fmt.Errorf("unknown command %q; see moe help", args[0])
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
