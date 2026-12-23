package lite

import (
	"archive/zip"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

//go:embed preinstalled
var bundledApps embed.FS

// A manifest's `open` names a kind of file. Each kind has a default app of the
// same name as its handler; any registered app can declare the same kind.
var openKinds = map[string]string{"text": textEditor, "image": imageViewer, "media": mediaPlayer, "pdf": pdfReader, "markdown": markdownEditor}

// Files produced by `yarn build`, not kept in git.
var bundledVendor = map[string]string{textEditor: "web/vendor/codemirror.js", imageViewer: "", mediaPlayer: "", pdfReader: "web/vendor/pdf.min.mjs", markdownEditor: "web/vendor/milkdown.js"}

// Resolve a requested opener to its file handler and app. Caller holds h.mu.
func (h *hosts) opener(name string) (handler, editor string) {
	if kind := openKinds[h.projects[name].Open]; kind != "" {
		return kind, name
	}
	return name, ""
}

func (h *hosts) installApps() error {
	var failed error
	for name, vendor := range bundledVendor {
		src, err := fs.Sub(bundledApps, "preinstalled/"+name)
		if err == nil && vendor != "" {
			if _, e := fs.Stat(src, vendor); e != nil {
				err = errors.New("缺少依赖，请在 web/ 运行 yarn build 后重新构建 moe")
			}
		}
		if err == nil {
			err = h.installApp(name, src)
		}
		if err != nil {
			failed = errors.Join(failed, fmt.Errorf("%s: %w", name, err))
		}
	}
	return failed
}

// A baseline is also the first-install marker. Never overwrite a working copy
// or silently recreate an app the user has removed.
func (h *hosts) installApp(name string, src fs.FS) error {
	root := filepath.Join(h.store.home, ".moe")
	dir := filepath.Join(root, "preinstalled", name)
	baseline := filepath.Join(root, "preinstalled-base", name+".zip")
	if _, err := os.Lstat(baseline); err == nil {
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if _, exists := h.projects[name]; exists {
		return fmt.Errorf("%s 已登记，未替换", name)
	}
	if _, err := os.Lstat(dir); err == nil {
		return fmt.Errorf("%s 已存在，未覆盖", dir)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(baseline), 0700); err != nil {
		return err
	}
	staging, err := os.MkdirTemp(filepath.Dir(dir), ".install-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	if err := os.CopyFS(staging, src); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(baseline), ".base-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	archive := zip.NewWriter(f)
	if err := errors.Join(archive.AddFS(src), archive.Close(), f.Close()); err != nil {
		return err
	}
	if err := os.Rename(staging, dir); err != nil {
		return err
	}
	p, err := h.register(dir)
	if err == nil && p.Name != name {
		err = fmt.Errorf("预装应用名称不匹配: %s", p.Name)
	}
	if err == nil {
		err = os.Rename(f.Name(), baseline)
	}
	if err == nil {
		if err = h.update(p, false); err == nil {
			return nil
		}
		err = errors.Join(err, os.Remove(baseline))
	}
	return errors.Join(err, os.Rename(dir, staging))
}
