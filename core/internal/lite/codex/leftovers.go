package codex

import (
	"os"
	"path/filepath"
)

// Codex's sandbox mounts over these names so that commands cannot create them.
// A command stopped halfway leaves the empty mount points behind, and an empty
// .git makes a plain folder look like a repository.
func leftovers(dir string) (remove func()) {
	var absent []string
	for _, root := range []string{dir, os.TempDir(), "/tmp"} {
		for _, name := range []string{".git", ".agents", ".codex", ".aws"} {
			path := filepath.Join(root, name)
			if _, err := os.Lstat(path); os.IsNotExist(err) {
				absent = append(absent, path)
			}
		}
	}
	return func() {
		for _, path := range absent {
			// Only directories, and Remove refuses one that holds anything.
			if st, err := os.Lstat(path); err == nil && st.IsDir() {
				_ = os.Remove(path)
			}
		}
	}
}
