package agent

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// npmScript finds the script a global npm command runs, given the shim's directory.
func npmScript(dir, name, pkg string) (string, error) {
	root := filepath.Join(dir, "node_modules", filepath.FromSlash(pkg))
	data, err := os.ReadFile(filepath.Join(root, "package.json"))
	if err != nil {
		return "", err
	}
	var p struct{ Bin map[string]string }
	if err = json.Unmarshal(data, &p); err != nil {
		return "", err
	}
	if p.Bin[name] == "" {
		return "", errors.New(pkg + " has no command " + name)
	}
	return filepath.Join(root, filepath.FromSlash(p.Bin[name])), nil
}
