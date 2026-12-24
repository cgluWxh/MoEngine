package lite

import (
	"archive/zip"
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const declinedKey = "declinedAppUpdates" // app -> release the user chose not to take

// AppFiles hashes the files that make up an app. A .git beside them is the
// user's own and never part of a release.
func AppFiles(tree fs.FS) (map[string][32]byte, error) {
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

func releaseID(files map[string][32]byte) string {
	sum := sha256.New()
	for _, path := range slices.Sorted(maps.Keys(files)) {
		hash := files[path]
		fmt.Fprintf(sum, "%s\x00%x\n", path, hash)
	}
	return hex.EncodeToString(sum.Sum(nil))
}

// asker puts one question to the terminal. answered is false when nobody could
// reply, which is not a decision worth remembering.
type asker func(question string) (yes, answered bool)

func askTerminal(ctx context.Context, lines *bufio.Scanner) asker {
	if lines == nil {
		return nil
	}
	return func(question string) (bool, bool) {
		fmt.Print(question)
		type reply struct{ yes, answered bool }
		answer := make(chan reply, 1)
		go func() {
			ok := lines.Scan()
			text := strings.ToLower(strings.TrimSpace(lines.Text()))
			answer <- reply{ok && (text == "y" || text == "yes"), ok}
		}()
		select {
		case <-ctx.Done():
			return false, false
		case r := <-answer:
			return r.yes, r.answered
		}
	}
}

// updateApp brings an installed app to the release in this executable. Files the
// user has not touched are replaced; anything else needs their consent.
func (h *hosts) updateApp(name string, src fs.FS, ask asker, askAgain bool) error {
	root := filepath.Join(h.store.home, ".moe")
	dir := filepath.Join(root, "preinstalled", name)
	baseline := filepath.Join(root, "preinstalled-base", name+".zip")
	// Removed or replaced by the user: not ours to bring back.
	real, err := filepath.EvalSymlinks(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if p, ok := h.projects[name]; !ok || p.Dir != real {
		return nil
	}
	next, err := AppFiles(src)
	if err != nil {
		return err
	}
	archive, err := zip.OpenReader(baseline)
	if err != nil {
		return err
	}
	base, err := AppFiles(archive)
	archive.Close() // Windows cannot replace an open file.
	if err != nil {
		return err
	}
	if maps.Equal(base, next) {
		return nil
	}
	local, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer local.Close()
	current, err := AppFiles(local.FS())
	if err != nil {
		return err
	}
	// A file already at the new release is no edit: an earlier update may have
	// been interrupted before it saved the baseline.
	var edited []string
	all := maps.Clone(base)
	maps.Copy(all, next)
	maps.Copy(all, current)
	for _, path := range slices.Sorted(maps.Keys(all)) {
		now, here := current[path]
		old, before := base[path]
		new, after := next[path]
		if (here != before || now != old) && (here != after || now != new) {
			edited = append(edited, path)
		}
	}
	if len(edited) > 0 {
		release := releaseID(next)
		declined := map[string]string{}
		h.store.get(declinedKey, &declined)
		if ask == nil || declined[name] == release && !askAgain {
			fmt.Printf("%s 有新版，因为你改过它，没有更新。要更新请运行 moe zergit --update-apps\n", name)
			return nil
		}
		shown := strings.Join(edited[:min(len(edited), 5)], "、")
		if len(edited) > 5 {
			shown += " 等"
		}
		yes, answered := ask(fmt.Sprintf("%s 有新版，但你改过其中 %d 个文件：%s\n更新会覆盖这些改动（先备份）。输入 y 更新，回车保留你的版本：", name, len(edited), shown))
		if !yes {
			if !answered {
				return nil
			}
			declined[name] = release
			return h.store.put(declinedKey, declined)
		}
		backup := filepath.Join(root, "preinstalled-backup", name+"-"+time.Now().Format("20060102-150405.000"))
		if err := copyFiles(backup, local.FS(), current); err != nil {
			return fmt.Errorf("备份失败，未更新: %w", err)
		}
		fmt.Printf("你的版本已备份到 %s\n", backup)
	}
	// The baseline goes last, so an interrupted update simply runs again.
	fresh, err := writeBaseline(filepath.Dir(baseline), src)
	if err != nil {
		return err
	}
	defer os.Remove(fresh)
	for path, hash := range next {
		if now, ok := current[path]; ok && now == hash {
			continue
		}
		if err := replaceFile(local, src, path); err != nil {
			return err
		}
	}
	for path := range current {
		if _, ok := next[path]; ok {
			continue
		}
		path, err := filepath.Localize(path)
		if err != nil {
			return err
		}
		if err := local.Remove(path); err != nil {
			return err
		}
	}
	p, err := h.register(dir)
	if err != nil {
		return err
	}
	if err := h.update(p, false); err != nil {
		return err
	}
	if err := os.Rename(fresh, baseline); err != nil {
		return err
	}
	fmt.Printf("%s 已更新到新版\n", name)
	return nil
}

// Rename into place: a crash leaves the old file or the new one, never half.
func replaceFile(root *os.Root, src fs.FS, path string) error {
	data, err := fs.ReadFile(src, path)
	if err != nil {
		return err
	}
	path, err = filepath.Localize(path)
	if err != nil {
		return err
	}
	if err := root.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	const staged = ".moe-update"
	defer root.Remove(staged)
	if err := root.WriteFile(staged, data, 0600); err != nil {
		return err
	}
	return root.Rename(staged, path)
}

func copyFiles(dir string, src fs.FS, files map[string][32]byte) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	for path := range files {
		if err := replaceFile(root, src, path); err != nil {
			return err
		}
	}
	return nil
}

// writeBaseline returns a finished archive for the caller to rename or remove.
func writeBaseline(dir string, src fs.FS) (string, error) {
	f, err := os.CreateTemp(dir, ".base-")
	if err != nil {
		return "", err
	}
	archive := zip.NewWriter(f)
	if err := errors.Join(archive.AddFS(src), archive.Close(), f.Close()); err != nil {
		return "", errors.Join(err, os.Remove(f.Name()))
	}
	return f.Name(), nil
}
