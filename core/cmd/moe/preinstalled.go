package main

import (
	"archive/zip"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"moengine/core/internal/manifest"
)

// runPreinstalled compares the working copy to its last installed release, never
// to the current executable (which may be several releases ahead).
func runPreinstalled(args []string, out io.Writer) error {
	if len(args) < 2 || args[0] != "diff" || !manifest.ValidName(args[1]) {
		return errors.New("usage: moe preinstalled diff <name> [--stat] [--base DIR]")
	}
	flags := flag.NewFlagSet("preinstalled diff", flag.ContinueOnError)
	stat := flags.Bool("stat", false, "list added, modified and deleted files only")
	baseDir := flags.String("base", "", "compare against an explicit original directory")
	if err := flags.Parse(args[2:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected argument: %s", flags.Arg(0))
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	name := args[1]
	root := filepath.Join(home, ".moe")
	local, err := os.OpenRoot(filepath.Join(root, "preinstalled", name))
	if err != nil {
		return err
	}
	defer local.Close()
	var base fs.FS
	if *baseDir != "" {
		dir, err := os.OpenRoot(*baseDir)
		if err != nil {
			return err
		}
		defer dir.Close()
		base = dir.FS()
	} else {
		archive, err := zip.OpenReader(filepath.Join(root, "preinstalled-base", name+".zip"))
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("no installed baseline for %s; use --base DIR with the original app", name)
		}
		if err != nil {
			return err
		}
		defer archive.Close()
		base = archive
	}
	return diffApp(out, base, local.FS(), *stat)
}

func appFiles(tree fs.FS) (map[string][32]byte, error) {
	files := make(map[string][32]byte)
	err := fs.WalkDir(tree, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Name() == ".git" {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("unsupported app file: %s", path)
		}
		f, err := tree.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		h := sha256.New()
		if _, err := io.Copy(h, f); err != nil {
			return err
		}
		files[path] = [32]byte(h.Sum(nil))
		return nil
	})
	return files, err
}

func diffApp(out io.Writer, base, local fs.FS, stat bool) error {
	before, err := appFiles(base)
	if err != nil {
		return err
	}
	after, err := appFiles(local)
	if err != nil {
		return err
	}
	var paths []string
	for p, hash := range before {
		if next, ok := after[p]; !ok || next != hash {
			paths = append(paths, p)
		}
	}
	for p := range after {
		if _, ok := before[p]; !ok {
			paths = append(paths, p)
		}
	}
	if len(paths) == 0 {
		_, err := fmt.Fprintln(out, "No changes.")
		return err
	}
	slices.Sort(paths)
	var source []string
	for _, p := range paths {
		status := "M"
		if _, ok := before[p]; !ok {
			status = "A"
		} else if _, ok := after[p]; !ok {
			status = "D"
		}
		if _, err := fmt.Fprintf(out, "%s\t%s\n", status, p); err != nil {
			return err
		}
		if !strings.Contains("/"+p, "/vendor/") {
			source = append(source, p)
		}
	}
	if stat || len(source) == 0 {
		return nil
	}
	git, err := exec.LookPath("git")
	if err != nil {
		_, err = fmt.Fprintln(out, "Git unavailable; showing file summary only.")
		return err
	}
	// Stage only changed source files. Neither a checkout nor a Git index is needed.
	dir, err := os.MkdirTemp("", "moe-diff-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	for side, tree := range map[string]fs.FS{"base": base, "local": local} {
		root := filepath.Join(dir, side)
		if err := os.Mkdir(root, 0700); err != nil {
			return err
		}
		for _, p := range source {
			if _, ok := before[p]; side == "base" && !ok {
				continue
			}
			if _, ok := after[p]; side == "local" && !ok {
				continue
			}
			path, err := filepath.Localize(p)
			if err != nil {
				return err
			}
			dest := filepath.Join(root, path)
			if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
				return err
			}
			data, err := fs.ReadFile(tree, p)
			if err != nil {
				return err
			}
			if err := os.WriteFile(dest, data, 0600); err != nil {
				return err
			}
		}
	}
	cmd := exec.Command(git, "diff", "--no-index", "--no-ext-diff", "--no-textconv", "--no-prefix", "--", "base", "local")
	cmd.Dir, cmd.Stdout, cmd.Stderr = dir, out, os.Stderr
	err = cmd.Run()
	if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() == 1 {
		return nil // git diff --no-index reports differences with status 1.
	}
	return err
}
