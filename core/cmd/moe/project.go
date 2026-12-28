package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"

	"moengine/core/internal/cli"
	"moengine/core/internal/guide"
	"moengine/core/internal/scaffold"
	"moengine/core/internal/shell"
)

// runInit 在当前目录（或 --dir）生成新项目：moe init [name] [--kind static|flask]。
func runInit(args []string) error {
	flags := flag.NewFlagSet("moe init", flag.ContinueOnError)
	dir := flags.String("dir", ".", "target directory")
	kind := flags.String("kind", "static", "project kind: "+strings.Join(scaffold.Kinds, " or "))
	rest, err := parse(flags, args)
	if err != nil {
		return err
	}
	if len(rest) > 1 {
		return fmt.Errorf("unexpected argument %q", rest[1])
	}
	target, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	name := scaffold.DefaultName(target)
	if len(rest) == 1 {
		name = rest[0]
	}
	if name == "" {
		return errors.New("cannot derive an app name from the directory; pass one: moe init <name>")
	}
	files, err := scaffold.Files(name, *kind)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		return err
	}
	written, skipped, err := scaffold.Write(target, files)
	if err != nil {
		return err
	}
	for _, name := range written {
		fmt.Println("created", name)
	}
	for _, name := range skipped {
		fmt.Println("kept   ", name, "(already exists)")
	}
	fmt.Printf("\n下一步：moe dev 在本机运行；moe check 检查配置；moe deploy 发布。AI 助手先运行 moe guide。\n")
	return nil
}

// runCheck 检查项目：moe check [--dir]。有错误时退出码非 0。
func runCheck(args []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	flags := flag.NewFlagSet("moe check", flag.ContinueOnError)
	dir := flags.String("dir", "", "project directory (default: nearest one with moe.yaml)")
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
	return cli.Check(ctx, project).Print(os.Stdout)
}

// runGuide 打印指南：moe guide 是入口，moe guide <主题> 是某个主题。
func runGuide(args []string) error {
	if len(args) > 1 {
		return errors.New("usage: moe guide [topic]")
	}
	topic := ""
	if len(args) == 1 {
		topic = args[0]
	}
	text, err := guide.Read(topic)
	if err != nil {
		return err
	}
	fmt.Print(shell.Text(text))
	return nil
}
