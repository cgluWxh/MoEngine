package lite

import (
	"cmp"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func (m metadata) paths(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	cwd, err := m.directory(q.Get("cwd"))
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	root, err := os.OpenRoot(cwd)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	defer root.Close()
	prefix, term := path.Split(filepath.ToSlash(q.Get("q")))
	dir := path.Clean(prefix)
	if !fs.ValidPath(dir) {
		http.Error(w, "无效路径", 400)
		return
	}
	// 空查询只列当前层；搜索时先比较匹配程度，再比较深度。
	term = strings.ToLower(term)
	type candidate struct {
		path        string
		rank, depth int
		file        bool
		modified    time.Time
	}
	var matches []candidate
	dirs := []string{dir}
	for i := 0; i < len(dirs) && i < 512; i++ {
		if r.Context().Err() != nil {
			return
		}
		entries, err := fs.ReadDir(root.FS(), dirs[i])
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if strings.HasPrefix(name, ".") || entry.Type()&fs.ModeSymlink != 0 {
				continue
			}
			p := path.Join(dirs[i], name)
			if entry.IsDir() {
				if name == "node_modules" || name == "dist" || name == "build" {
					continue
				}
				if term != "" && len(dirs) < 512 {
					dirs = append(dirs, p)
				}
				p += "/"
			}
			lower := strings.ToLower(name)
			rank := 0
			switch {
			case term == "" || lower == term:
			case strings.HasPrefix(lower, term):
				rank = 1
			case strings.Contains(lower, term):
				rank = 2
			default:
				continue
			}
			info, err := entry.Info()
			if err == nil {
				matches = append(matches, candidate{p, rank, strings.Count(strings.TrimSuffix(p, "/"), "/"), !entry.IsDir(), info.ModTime()})
			}
		}
	}
	slices.SortFunc(matches, func(a, b candidate) int {
		if order := cmp.Or(cmp.Compare(a.rank, b.rank), cmp.Compare(a.depth, b.depth)); order != 0 {
			return order
		}
		if a.file != b.file {
			if a.file {
				return 1
			}
			return -1
		}
		return cmp.Or(b.modified.Compare(a.modified), strings.Compare(a.path, b.path))
	})
	paths := make([]string, min(50, len(matches)))
	for i := range paths {
		paths[i] = matches[i].path
	}
	respond(w, paths)
}
