package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestLoginConfigLocation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("MOE_SERVER", "")
	t.Setenv("MOE_TOKEN", "")
	path := filepath.Join(home, ".moe", "config.json")
	for _, file := range []string{filepath.Join(home, ".config", "moe", "config.json"), path} {
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(`{"server":"https://old.example","token":"old"}`), 0600); err != nil {
			t.Fatal(err)
		}
		if got, err := LoadConfig(); err != nil || got != (Config{}) {
			t.Fatalf("unexpected legacy login: %v", err)
		}
	}
	want := Config{Server: "https://new.example", Username: "test", Token: "new"}
	if err := saveConfig(want); err != nil {
		t.Fatal(err)
	}
	if got, err := LoadConfig(); err != nil || got != want {
		t.Fatalf("login not restored: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatal("missing or insecure config", err)
	}
}
