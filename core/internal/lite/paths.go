package lite

import (
	"io/fs"
	"net/http"
	"os"
	"path"
	"strings"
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
	prefix, term := path.Split(q.Get("q"))
	dir := path.Clean(prefix)
	if !fs.ValidPath(dir) {
		http.Error(w, "无效路径", 400)
		return
	}
	// 空查询只列当前层；有关键词时优先匹配浅层文件。
	term = strings.ToLower(term)
	matches := []string{}
	dirs := []string{dir}
	for i := 0; i < len(dirs) && i < 512 && len(matches) < 50; i++ {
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
			if strings.Contains(strings.ToLower(name), term) {
				matches = append(matches, p)
				if len(matches) == 50 {
					break
				}
			}
		}
	}
	respond(w, matches)
}
