package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"time"

	"moengine/core/internal/cli"
	"moengine/core/internal/version"
)

// runSelf 处理 moe version 和 moe update。
func runSelf(command string, args []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	flags := flag.NewFlagSet("moe "+command, flag.ContinueOnError)
	check := flags.Bool("check", false, "moe update: only report whether a newer version exists")
	force := flags.Bool("force", false, "moe update: also update a local (dev) build, or reinstall the same version")
	rest, err := parse(flags, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return fmt.Errorf("unexpected argument %q", rest[0])
	}
	if command == "update" {
		u := &cli.Updater{Current: version.Version, Out: os.Stdout}
		if api := os.Getenv("MOE_RELEASE_API"); api != "" { // 测试和自建发布用
			u.API = api
		}
		return u.Update(ctx, *check, *force)
	}
	fmt.Printf("moe %s (%s/%s)\n", version.Version, runtime.GOOS, runtime.GOARCH)
	if config, err := cli.LoadConfig(); err == nil && config.Token != "" {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if v := cli.New(config, os.Stdout).ServerVersion(ctx); v != "" {
			fmt.Printf("server %s (%s)\n", v, config.Server)
		}
	}
	return nil
}
