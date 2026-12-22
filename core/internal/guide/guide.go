// Package guide 是 moe guide 的内容：给 AI 编码助手看的开发指南，嵌在 moe 命令行里。
// 入口（index）讲流程和最重要的规则，主题讲具体的部分；单独成文件，按需读取。
package guide

import (
	"embed"
	"fmt"
	"os/exec"
	"sort"
	"strings"
)

//go:embed text/*.md
var files embed.FS

// Topics 按展示顺序列出主题名（不含入口）。
var Topics = []string{"lite", "storage", "app", "reuse", "publish", "talk", "platform", "auth", "data", "background", "deploy", "recipes", "check", "admin"}

// Read 返回入口（topic 为空）或某个主题的文字。
func Read(topic string) (string, error) {
	name := "index"
	if topic != "" {
		name = topic
		if !valid(topic) {
			return "", fmt.Errorf("unknown topic %q; available: %s", topic, strings.Join(Topics, ", "))
		}
	}
	data, err := files.ReadFile("text/" + name + ".md")
	if err != nil {
		return "", err
	}
	text := string(data)
	if name == "lite" {
		text = strings.Replace(text, "<!-- persistent-tool -->\n", persistentToolHint(), 1)
	}
	return text, nil
}

func persistentToolHint() string {
	for _, tool := range []string{"tmux", "screen", "psmux"} {
		if _, err := exec.LookPath(tool); err == nil {
			return fmt.Sprintf("Your agent process may exit between turns. For ongoing work, consider a named, detached `%s` session on this node. For example, `typst watch` can rebuild the PDF whenever either of you saves the source. MoEngine does not clean up these sessions on exit. Tell the user what is running and how to stop it. Run one-off builds directly.\n\n", tool)
		}
	}
	return ""
}

func valid(topic string) bool {
	for _, t := range Topics {
		if t == topic {
			return true
		}
	}
	return false
}

// All 返回全部文字（入口在前，主题按 Topics 的顺序），测试和检查用。
func All() map[string]string {
	all := map[string]string{}
	names, _ := files.ReadDir("text")
	for _, entry := range names {
		data, _ := files.ReadFile("text/" + entry.Name())
		all[strings.TrimSuffix(entry.Name(), ".md")] = string(data)
	}
	return all
}

// Names 返回实际存在的文件名（不含扩展名），排序后。
func Names() []string {
	var names []string
	for name := range All() {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
