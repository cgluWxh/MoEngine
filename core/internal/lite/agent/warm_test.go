//go:build unix

package agent

import (
	"os"
	"testing"
	"time"
)

func TestWarm(t *testing.T) {
	var w Warm[int]
	parked := map[string]*Process{}
	keep := func(line []byte) bool { return string(line) != `"leave"` }
	for i, key := range []string{"a", "b", "c", "d"} {
		p, err := StartProcess([]string{"cat"}, "", os.Environ())
		if err != nil {
			t.Fatal(err)
		}
		parked[key] = p
		w.Park(key, p, i, keep)
	}
	ended := func(key string) {
		t.Helper()
		select {
		case <-parked[key].quit:
		case <-time.After(3 * time.Second):
			t.Fatal(key, " still runs")
		}
	}
	ended("a")
	if _, _, ok := w.Take("a"); ok {
		t.Fatal("kept more than the limit")
	}
	p, n, ok := w.Take("b")
	if !ok || n != 1 {
		t.Fatal(n, ok)
	}
	p.Send("still here")
	if got := string(<-p.Lines); got != `"still here"` {
		t.Fatal(got)
	}
	parked["c"].Send("leave")
	ended("c")
	if _, _, ok = w.Take("c"); ok {
		t.Fatal("returned a process that was given up")
	}
	w.Close()
	ended("d")
	w.Park("b", p, 1, keep)
	ended("b")
}
