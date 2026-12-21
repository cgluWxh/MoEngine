package claude

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
)

// ForkPoint refers only to a completed response in the original transcript.
// End is for reading its prefix; Claude itself resumes by message UUID.
type ForkPoint struct {
	Parent, Boundary string
	End              int64
}

type forkRecord struct {
	Type, UUID                             string
	IsSidechain, IsMeta, IsApiErrorMessage bool
	Message                                struct {
		Stop  string `json:"stop_reason"`
		Model string
	}
}

func LastTurn(s Session, end int64) (ForkPoint, error) {
	f, err := os.Open(s.Path)
	if err != nil {
		return ForkPoint{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return ForkPoint{}, err
	}
	if end < 0 {
		end = st.Size()
	}
	if end > st.Size() {
		return ForkPoint{}, errors.New("分叉点所在历史已变化")
	}
	for end > 0 {
		data, start, err := window(f, end, 6<<20)
		if err != nil {
			return ForkPoint{}, err
		}
		if start >= end {
			break
		}
		for len(data) > 0 {
			chunk := bytes.TrimSuffix(data, []byte{'\n'})
			pos := bytes.LastIndexByte(chunk, '\n') + 1
			line := chunk[pos:]
			limit := start + int64(len(data))
			data = data[:pos]
			if !bytes.Contains(line, []byte(`"end_turn"`)) {
				continue
			}
			var r forkRecord
			if json.Unmarshal(line, &r) == nil && r.Type == "assistant" && r.Message.Stop == "end_turn" && r.UUID != "" && !r.IsMeta && !r.IsSidechain && !r.IsApiErrorMessage && r.Message.Model != "<synthetic>" {
				return ForkPoint{s.ID, r.UUID, limit}, nil
			}
		}
		end = start
	}
	return ForkPoint{}, errors.New("还没有已完成的对话轮次，暂时不能分叉")
}

// Do not switch away from the pending branch merely because the CLI created
// a file: initialization or cancellation may leave only metadata behind.
func (p ForkPoint) Materialized(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	scan := bufio.NewScanner(f)
	scan.Buffer(nil, 32<<20)
	found := false
	for scan.Scan() {
		var r forkRecord
		if json.Unmarshal(scan.Bytes(), &r) != nil || r.IsSidechain || r.IsMeta {
			continue
		}
		if found && r.Type == "user" {
			return true
		}
		if r.Type == "assistant" && r.UUID == p.Boundary {
			found = true
		}
	}
	return false
}

// The pending branch must not expose tools executed by the parent after End.
func toolReader(f *os.File, end int64) io.Reader {
	if end >= 0 {
		return io.LimitReader(f, end)
	}
	return f
}
