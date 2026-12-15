package cli

import (
	"slices"
	"strings"
	"testing"
)

func TestNewLines(t *testing.T) {
	for _, c := range []struct{ previous, current, want string }{
		{"", "a b", "a b"},
		{"c d", "a b c d", ""},        // 这次取得更多，没有新行
		{"c d", "a b c d e f", "e f"}, // 这次取得更多
		{"a b c", "b c d", "d"},       // 窗口后移
		{"a b c", "c", ""},
		{"a b", "x y", "x y"}, // 完全滚过去了
	} {
		got := newLines(strings.Fields(c.previous), strings.Fields(c.current))
		if !slices.Equal(got, strings.Fields(c.want)) {
			t.Errorf("newLines(%q, %q) = %q, want %q", c.previous, c.current, got, c.want)
		}
	}
}
