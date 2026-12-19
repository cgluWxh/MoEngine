package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"moengine/core/internal/lite"
)

func TestWindowsLite(t *testing.T) {
	// Serve binds the real Zergit port. Only run on a dedicated test host.
	if os.Getenv("MOE_TEST_ZERGIT") != "1" {
		t.Skip("set MOE_TEST_ZERGIT=1 to use port 4533")
	}
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("MOE_CHAT_SESSION", "")
	dir := filepath.Join(home, "测试 project")
	if err := os.MkdirAll(filepath.Join(dir, "web"), 0700); err != nil {
		t.Fatal(err)
	}
	for file, text := range map[string]string{"moe.yaml": "name: demo\nstatic: web\n", "web/index.html": "hello"} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	links := make(chan string, 1)
	done := make(chan error, 1)
	go func() { done <- lite.Serve(ctx, func(link string) { links <- link }, "--local") }()
	select {
	case err := <-done:
		t.Fatalf("Zergit exited early: %v", err)
	case link := <-links:
		if !strings.HasPrefix(link, "http://app.localhost:4533/login#") {
			t.Error("missing local login link")
		}
		for _, args := range [][]string{
			{"host", dir},
			{"kv", "set", "key", "42", "--local", "--app", "demo"},
			{"kv", "get", "key", "--local", "--app", "demo"},
			{"unhost", "demo"},
		} {
			if err := run(args); err != nil {
				t.Errorf("%s: %v", args[0], err)
			}
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}
