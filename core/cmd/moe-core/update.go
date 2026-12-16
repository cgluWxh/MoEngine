package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"

	"moengine/core/internal/cli"
	"moengine/core/internal/version"
)

// runUpdate 处理 moe-core update：原地替换自己的可执行文件。正在运行的 core 不受影响，重启后才是新版本。
func runUpdate(args []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	flags := flag.NewFlagSet("moe-core update", flag.ContinueOnError)
	check := flags.Bool("check", false, "only report whether a newer version exists")
	force := flags.Bool("force", false, "also update a local (dev) build, or reinstall the same version")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	u := &cli.Updater{Name: "moe-core", Current: version.Version, Out: os.Stdout}
	if api := os.Getenv("MOE_RELEASE_API"); api != "" { // 测试和自建发布用
		u.API = api
	}
	if err := u.Update(ctx, *check, *force); err != nil {
		return err
	}
	if !*check {
		fmt.Println("正在运行的 moe-core 要重启后才用上新版本（重启时它管的应用也会跟着重启）")
	}
	return nil
}
