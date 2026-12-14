package supervisor

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"moengine/core/internal/applog"
)

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func logFile(t *testing.T) (*applog.File, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "app.log")
	f, err := applog.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f, path
}

func waitState(t *testing.T, s *Supervisor, id string, want State, timeout time.Duration) Status {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		st := s.Status(id)
		if st.State == want {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("state = %s (last exit %q), want %s", st.State, st.LastExit, want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// markedPIDs 返回环境里带指定标记的进程。
func markedPIDs(marker string) []string {
	var pids []string
	entries, _ := os.ReadDir("/proc")
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join("/proc", e.Name(), "environ"))
		if err == nil && strings.Contains(string(data), MarkerEnv+"="+marker+"\x00") {
			pids = append(pids, e.Name())
		}
	}
	return pids
}

func TestStartHealthyAndStopKillsGroup(t *testing.T) {
	marker := "test-" + t.Name()
	s := New(marker)
	f, path := logFile(t)
	port := freePort(t)
	dir := t.TempDir()
	// 后台的 sleep 模拟 App 拉起的孙进程，停止时必须一起被清理。
	s.Start(Spec{
		AppID:   "web",
		Dir:     dir,
		Command: "sleep 300 & echo hello from $MOE_APP_ID; exec python3 -m http.server $PORT --bind 127.0.0.1",
		Port:    port,
		Env:     map[string]string{"DATA_DIR": dir},
		Log:     f,
	})
	st := waitState(t, s, "web", StateRunning, 15*time.Second)
	if st.Port != port || st.PID == 0 {
		t.Fatalf("status = %+v", st)
	}
	if n := len(markedPIDs(marker)); n < 2 {
		t.Fatalf("expected server and sleep to carry the marker, found %d", n)
	}
	s.Stop("web")
	if st := s.Status("web"); st.State != StateStopped {
		t.Fatalf("after stop: %+v", st)
	}
	time.Sleep(100 * time.Millisecond)
	if left := markedPIDs(marker); len(left) > 0 {
		t.Fatalf("processes left after stop: %v", left)
	}
	lines, _ := applog.Tail(path, 100)
	text := strings.Join(lines, "\n")
	for _, want := range []string{"out hello from web", "healthy", "stopping"} {
		if !strings.Contains(text, want) {
			t.Errorf("log missing %q:\n%s", want, text)
		}
	}
}

func TestEnvIsFiltered(t *testing.T) {
	t.Setenv("MOE_SECRET_FOR_TEST", "leak")
	s := New("test-env")
	env := strings.Join(s.env(Spec{AppID: "a", Port: 1234, Env: map[string]string{"DATA_DIR": "/d"}}), "\n")
	if strings.Contains(env, "leak") {
		t.Error("core environment leaked into app")
	}
	for _, want := range []string{"PORT=1234", "DATA_DIR=/d", "MOE_APP_ID=a", MarkerEnv + "=test-env"} {
		if !strings.Contains(env, want) {
			t.Errorf("env missing %s", want)
		}
	}
}

func TestCrashLoopBecomesFailed(t *testing.T) {
	backoffUnit, maxBackoff = 5*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { backoffUnit, maxBackoff = time.Second, 30*time.Second })
	s := New("test-crash")
	f, _ := logFile(t)
	s.Start(Spec{AppID: "crash", Dir: t.TempDir(), Command: "echo boom >&2; exit 3", Port: freePort(t), Log: f})
	st := waitState(t, s, "crash", StateFailed, 10*time.Second)
	if st.Restarts != maxFailures-1 {
		t.Errorf("restarts = %d, want %d", st.Restarts, maxFailures-1)
	}
	if !strings.Contains(st.LastExit, "exit status 3") {
		t.Errorf("last exit = %q", st.LastExit)
	}
	s.Stop("crash")
	if s.Status("crash").State != StateStopped {
		t.Error("failed app did not stop")
	}
}

func TestUnhealthyIsKilled(t *testing.T) {
	healthTimeout = 500 * time.Millisecond
	backoffUnit = time.Hour // 第一次失败后停在 backoff，便于检查
	t.Cleanup(func() { healthTimeout, backoffUnit = 30*time.Second, time.Second })
	s := New("test-unhealthy")
	f, path := logFile(t)
	s.Start(Spec{AppID: "slow", Dir: t.TempDir(), Command: "exec sleep 300", Port: freePort(t), Log: f})
	waitState(t, s, "slow", StateBackoff, 5*time.Second)
	lines, _ := applog.Tail(path, 50)
	if !strings.Contains(strings.Join(lines, "\n"), "not healthy") {
		t.Errorf("log does not mention health failure: %v", lines)
	}
	s.Stop("slow")
}

func TestKillStale(t *testing.T) {
	marker := "test-stale"
	s := New(marker)
	f, _ := logFile(t)
	s.Start(Spec{AppID: "x", Dir: t.TempDir(), Command: "exec sleep 300", Port: freePort(t), Log: f, HealthPath: "/"})
	time.Sleep(200 * time.Millisecond)
	if killed := KillStale(marker); len(killed) == 0 {
		t.Fatal("KillStale found nothing")
	}
	s.Stop("x")
}
