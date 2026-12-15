//go:build !windows

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"moengine/core/internal/cli"
	"moengine/core/internal/dev"
)

func runDev(args []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	sub := ""
	if len(args) > 0 && (args[0] == "cron" || args[0] == "inbound") {
		sub, args = args[0], args[1:]
	}
	flags := flag.NewFlagSet("moe dev", flag.ContinueOnError)
	dir := flags.String("dir", "", "project directory (default: nearest one with moe.yaml)")
	switch sub {
	case "":
		opts := dev.Options{In: os.Stdin, Out: os.Stdout}
		flags.IntVar(&opts.Port, "port", 3000, "HTTP port")
		flags.StringVar(&opts.User, "user", "owner", "default identity: owner, alice, bob or guest")
		flags.BoolVar(&opts.NoBuild, "no-build", false, "skip the build command")
		flags.BoolVar(&opts.Reset, "reset", false, "delete local data in .moe/dev first")
		notify := flags.Bool("notify", false, "also send notifications to your own devices through the server")
		rest, err := parse(flags, args)
		if err != nil {
			return err
		}
		if len(rest) > 0 {
			return fmt.Errorf("unexpected argument %q", rest[0])
		}
		project, err := projectDir(*dir)
		if err != nil {
			return err
		}
		opts.Dir = project
		if *notify {
			config, err := cli.LoadConfig()
			if err != nil {
				return err
			}
			if config.Token == "" {
				return cli.ErrNotLoggedIn
			}
			opts.Forward = cli.New(config, os.Stdout).Notify
		}
		return dev.Run(ctx, opts)

	case "cron":
		if len(args) == 0 {
			return errors.New("usage: moe dev cron list | run <name|path>")
		}
		action := args[0]
		rest, err := parse(flags, args[1:])
		if err != nil {
			return err
		}
		project, err := projectDir(*dir)
		if err != nil {
			return err
		}
		switch {
		case action == "list" && len(rest) == 0:
			jobs, err := dev.CronList(ctx, project)
			if err != nil {
				return err
			}
			for _, j := range jobs {
				when := j.Schedule
				if j.RunAt != nil {
					when = "at " + j.RunAt.Local().Format("2006-01-02 15:04:05")
				}
				fmt.Printf("%-20s %-18s %s\n", j.Name, when, j.Path)
			}
			return nil
		case action == "run" && len(rest) == 1:
			status, ok, err := dev.CronRun(ctx, project, rest[0])
			if err != nil {
				return err
			}
			fmt.Println(status)
			if !ok {
				return errors.New("job failed")
			}
			return nil
		}
		return errors.New("usage: moe dev cron list | run <name|path>")

	default: // inbound
		user := flags.String("user", "", "sender: owner, alice or bob (default: the one moe dev uses)")
		rest, err := parse(flags, args)
		if err != nil {
			return err
		}
		if len(rest) == 0 {
			return errors.New("usage: moe dev inbound [--user U] <text>")
		}
		project, err := projectDir(*dir)
		if err != nil {
			return err
		}
		path, reply, err := dev.Inbound(ctx, project, *user, strings.Join(rest, " "))
		if err != nil {
			return err
		}
		fmt.Printf("→ %s\n", path)
		if reply != "" {
			fmt.Println(reply)
		} else {
			fmt.Println("(no reply)")
		}
		return nil
	}
}
