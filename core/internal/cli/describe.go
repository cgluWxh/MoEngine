package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"unicode/utf8"
)

func (c *Client) Describe(ctx context.Context, args []string, stdin io.Reader) error {
	var rest []string
	read, literal := false, false
	for _, s := range args {
		switch {
		case !literal && s == "--":
			literal = true
		case !literal && s == "--stdin":
			if read {
				return errors.New("duplicate --stdin")
			}
			read = true
		default:
			rest = append(rest, s)
		}
	}
	if len(rest) < 1 || len(rest) > 2 || read && len(rest) > 1 || rest[0] == "" {
		return errors.New("usage: moe describe <path|app|resourceId> [text|--stdin]")
	}
	path, err := filepath.Abs(rest[0])
	if err != nil {
		return err
	}
	q := map[string]string{"target": rest[0], "path": path}
	if read {
		b, e := io.ReadAll(io.LimitReader(stdin, 16385))
		if e != nil {
			return e
		}
		rest = append(rest, string(b))
	}
	if len(rest) == 2 {
		if !utf8.ValidString(rest[1]) || len(rest[1]) > 16384 {
			return errors.New("description must be valid UTF-8, at most 16384 bytes")
		}
		q["description"] = rest[1]
	}
	var out json.RawMessage
	if err = c.call(ctx, "POST", "/api/lite/describe", q, &out); err != nil {
		return err
	}
	return json.NewEncoder(c.Out).Encode(out)
}
