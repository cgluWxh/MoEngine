package agent

import (
	"strings"
	"unicode/utf8"
)

func Short(s string, n int) string {
	s = strings.TrimSpace(s)
	for i := range s {
		if s[i] == '\n' || i >= n {
			return s[:i] + "…"
		}
	}
	return s
}

const titleRunes = 48

// Title previews a conversation by what the person wrote. Cards precede the
// message body. If nothing follows them, the first card's own name is used.
func Title(text string) string {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if cards, body, ok := strings.Cut(text+"\n", "\n\n---\n"); ok && onlyCards(cards) {
		text = body
		if strings.TrimSpace(body) == "" {
			text, _, _ = strings.Cut(cards, "\n")
			text = strings.TrimPrefix(text, "> ")
			if strings.HasPrefix(text, "[") {
				text = strings.TrimSuffix(text[1:], "]")
				text, _, _ = strings.Cut(text, " | ")
			}
		}
	}
	title := []rune(strings.Join(strings.Fields(text), " "))
	if len(title) > titleRunes {
		return strings.TrimSpace(string(title[:titleRunes])) + "…"
	}
	return string(title)
}

// A separator the person typed in ordinary prose does not end a card group.
func onlyCards(text string) bool {
	for block := range strings.SplitSeq(text, "\n\n") {
		first, _, _ := strings.Cut(block, "\n")
		if !strings.HasPrefix(first, "> ") && !(strings.HasPrefix(first, "[") && strings.HasSuffix(first, "]")) {
			return false
		}
	}
	return true
}

func ImageType(s string) bool {
	return s == "image/png" || s == "image/jpeg" || s == "image/gif" || s == "image/webp"
}

// Truncate keeps enough of a call to recognise it.
func (d *ToolDetail) Truncate() {
	left := 2048
	for _, v := range []*string{&d.Path, &d.Description, &d.Old, &d.Input, &d.Output} {
		if len(*v) > left {
			for left > 0 && !utf8.RuneStart((*v)[left]) {
				left--
			}
			*v = (*v)[:left]
			d.Truncated = true
		}
		left -= len(*v)
	}
}

// ToolStatus is the one-line form of a call: what it does, then to what.
func ToolStatus(name, value string) string {
	return strings.TrimSpace(name + " " + Short(strings.Join(strings.Fields(value), " "), 180))
}
