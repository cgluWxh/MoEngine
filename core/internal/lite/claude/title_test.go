package claude

import (
	"strings"
	"testing"

	"moengine/core/internal/lite/agent"
)

func TestTitle(t *testing.T) {
	state := "[Report.pdf | Instance: ABC (state get, state set, js) | Writable: page | Data: x]\n```json\n{\"page\":1}\n```"
	long := strings.Repeat("长", 60)
	for input, want := range map[string]string{
		"  修改\n 标题 ":                "修改 标题",
		state + "\n\n---\n\n检查我的报告": "检查我的报告",
		state + "\n\n[File: a.md]\n> 引用\n> \n> ---\n\n---\n\n正文\n\n---\n\n后文": "正文 --- 后文",
		"> 引用\n→ 回复\n\n---\n\n为什么？":                                           "为什么？",
		state + "\n\n---":                  "Report.pdf",
		"[Resource: PID]\n> {}\n\n---\n\n": "Resource: PID",
		"前文\n\n---\n\n后文":                  "前文 --- 后文",
		"[图片]\n看看这个":                       "[图片] 看看这个",
		long:                               strings.Repeat("长", 48) + "…",
		"":                                 "",
	} {
		if got := agent.Title(input); got != want {
			t.Errorf("Title(%q) = %q, want %q", input, got, want)
		}
	}
}
