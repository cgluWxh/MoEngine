package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"sync"
	"time"
)

// Process exchanges one JSON value per line with an agent's own server mode.
type Process struct {
	Lines  <-chan []byte // Closed when the process stops writing.
	cmd    *exec.Cmd
	kill   context.CancelFunc
	in     chan []byte
	quit   chan struct{}
	once   sync.Once
	stderr tail
	err    error // Valid after Lines is closed.
}

// tail keeps the end of the diagnostics, which names the failure.
type tail struct {
	mu sync.Mutex
	b  []byte
}

func (t *tail) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, b...)
	if len(t.b) > 4096 {
		t.b = append([]byte(nil), t.b[len(t.b)-2048:]...)
	}
	return len(b), nil
}

// StartProcess outlives a cancelled run long enough for the agent to stop its tools.
func StartProcess(command []string, dir string, env []string) (*Process, error) {
	ctx, kill := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, command[0], command[1:]...)
	cmd.Dir, cmd.Env = dir, env
	cmd.WaitDelay = 3 * time.Second
	lines := make(chan []byte, 64)
	p := &Process{Lines: lines, cmd: cmd, kill: kill, in: make(chan []byte, 64), quit: make(chan struct{})}
	cmd.Stderr = &p.stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		kill()
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		kill()
		return nil, err
	}
	cleanup, err := Start(cmd)
	if err != nil {
		kill()
		return nil, err
	}
	go func() {
		defer stdin.Close()
		for {
			select {
			case b := <-p.in:
				if _, err := stdin.Write(b); err != nil {
					return
				}
			case <-p.quit:
				return
			}
		}
	}()
	go func() {
		defer close(lines)
		scan := bufio.NewScanner(stdout)
		scan.Buffer(make([]byte, 65536), 64<<20)
		for scan.Scan() {
			lines <- append([]byte(nil), scan.Bytes()...)
		}
		if p.err = scan.Err(); p.err != nil {
			kill()
		}
		p.err = errors.Join(p.err, cmd.Wait())
		cleanup()
	}()
	return p, nil
}

func (p *Process) Send(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	select {
	case p.in <- append(b, '\n'):
	case <-p.quit:
	case <-time.After(10 * time.Second): // It stopped reading. Closing will end it.
	}
}

// Close asks the agent to exit, then ends whatever is left of its group.
func (p *Process) Close() {
	p.once.Do(func() {
		close(p.quit)
		timer := time.AfterFunc(4*time.Second, p.kill)
		defer timer.Stop()
		for range p.Lines {
		}
		p.kill()
	})
}

// Exit explains a process that stopped by itself. Call it after Lines closes.
func (p *Process) Exit(name string) error {
	p.stderr.mu.Lock()
	defer p.stderr.mu.Unlock()
	detail := string(p.stderr.b)
	if len(detail) > 1200 {
		detail = detail[len(detail)-1200:]
	}
	return fmt.Errorf("%s 在返回结果前结束，请检查 CLI 登录和版本：%w %s", name, errors.Join(errors.New("进程已退出"), p.err), detail)
}
