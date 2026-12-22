package guide

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"moengine/core/internal/manifest"
)

func TestLitePersistentTool(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	tools := []string{"psmux", "screen", "tmux"}
	for _, want := range append([]string{""}, tools...) {
		if want != "" {
			name := want
			if runtime.GOOS == "windows" {
				name += ".exe"
			}
			if err := os.WriteFile(filepath.Join(dir, name), nil, 0700); err != nil {
				t.Fatal(err)
			}
		}
		text, err := Read("lite")
		if err != nil || strings.Contains(text, "persistent-tool") || !strings.Contains(text, "state get") || !strings.Contains(text, "state set") {
			t.Fatalf("unexpected lite guide: %v", err)
		}
		for _, tool := range tools {
			if strings.Contains(text, "`"+tool+"`") != (tool == want) {
				t.Fatalf("wanted only %q, unexpected recommendation for %q", want, tool)
			}
		}
	}
}

// block 是 Markdown 里的一个围栏代码块。
type block struct {
	topic string
	info  []string // 围栏后面的说明，如 ["yaml", "moe.yaml"]
	text  string
}

func blocks(t *testing.T) []block {
	t.Helper()
	var list []block
	for topic, text := range All() {
		lines := strings.Split(text, "\n")
		for i := 0; i < len(lines); i++ {
			if !strings.HasPrefix(lines[i], "```") || strings.TrimSpace(lines[i]) == "```" {
				continue
			}
			info := strings.Fields(strings.TrimPrefix(lines[i], "```"))
			start := i + 1
			for i++; i < len(lines) && !strings.HasPrefix(lines[i], "```"); i++ {
			}
			list = append(list, block{topic, info, strings.Join(lines[start:i], "\n")})
		}
	}
	return list
}

func corpus() string {
	var all strings.Builder
	for _, text := range All() {
		all.WriteString(text)
		all.WriteString("\n")
	}
	return all.String()
}

func TestTopics(t *testing.T) {
	names := Names()
	want := append([]string{"index"}, Topics...)
	if len(names) != len(want) {
		t.Fatalf("files %v, want index and %v", names, Topics)
	}
	index, err := Read("")
	if err != nil {
		t.Fatal(err)
	}
	publish, err := Read("publish")
	if err != nil {
		t.Fatal(err)
	}
	for _, topic := range Topics {
		text, err := Read(topic)
		if err != nil || len(text) < 500 || strings.Contains(text, "待写") {
			t.Errorf("topic %s: %d bytes, %v", topic, len(text), err)
		}
		if !strings.Contains(index+publish, "`"+topic+"`") {
			t.Errorf("neither the entry nor the publishing guide lists topic %s", topic)
		}
		if !strings.HasPrefix(text, "# ") {
			t.Errorf("topic %s has no title", topic)
		}
	}
	if _, err := Read("nope"); err == nil || !strings.Contains(err.Error(), "talk") {
		t.Errorf("unknown topic: %v", err)
	}
}

// 文字里提到的 moe guide <主题> 都存在。
func TestGuideReferences(t *testing.T) {
	for _, m := range regexp.MustCompile("moe guide ([a-z]+)").FindAllStringSubmatch(corpus(), -1) {
		if !valid(m[1]) {
			t.Errorf("references the unknown topic %q", m[1])
		}
	}
}

// 示例里的 moe.yaml 和 moe_external.yaml 都能被解析器接受。
func TestYAMLExamples(t *testing.T) {
	moe, external := 0, 0
	for _, b := range blocks(t) {
		if len(b.info) < 2 || b.info[0] != "yaml" {
			continue
		}
		switch b.info[1] {
		case "moe.yaml":
			moe++
			if _, err := manifest.Parse([]byte(b.text)); err != nil {
				t.Errorf("%s: moe.yaml example does not parse: %v\n%s", b.topic, err, b.text)
			}
		case "moe_external.yaml":
			external++
			if _, err := manifest.ParseExternal([]byte(b.text), "demo"); err != nil {
				t.Errorf("%s: moe_external.yaml example does not parse: %v\n%s", b.topic, err, b.text)
			}
		}
	}
	if moe < 6 || external < 2 {
		t.Errorf("only %d moe.yaml and %d moe_external.yaml examples; did the tags change?", moe, external)
	}
}

// 配置结构体的每个字段都要在文字里讲到：加了字段忘了写文档，这里会失败。
func TestFieldsDocumented(t *testing.T) {
	check := func(typ reflect.Type, topic string) {
		text, _ := Read(topic)
		for i := 0; i < typ.NumField(); i++ {
			name, _, _ := strings.Cut(typ.Field(i).Tag.Get("yaml"), ",")
			if name != "" && name != "-" && !strings.Contains(text, "`"+name+"`") {
				t.Errorf("%s.%s is not documented in the %q topic", typ.Name(), name, topic)
			}
		}
	}
	check(reflect.TypeOf(manifest.Manifest{}), "platform")
	check(reflect.TypeOf(manifest.External{}), "admin")
}

// 检查通用命令的文档覆盖，以及示例里的 moe <命令> 都是真的命令。
func TestCommands(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "..", "cmd", "moe", "main.go"))
	if err != nil {
		t.Skip("cmd/moe/main.go not found")
	}
	// usage 里一行可能有几个命令：`moe restart | start | stop [app]`。
	known := map[string]bool{"help": true}
	for _, m := range regexp.MustCompile(`(?m)^  moe ([a-z]+(?: \| [a-z]+)*)`).FindAllStringSubmatch(string(source), -1) {
		for _, name := range strings.Split(m[1], "|") {
			known[strings.TrimSpace(name)] = true
		}
	}
	if len(known) < 15 {
		t.Fatalf("found only %d commands in usage", len(known))
	}
	all := strings.ReplaceAll(corpus(), `"$MOE_CLI" `, "moe ")
	for command := range known {
		if command != "help" && !strings.Contains(all, "moe "+command) {
			t.Errorf("the guide never mentions `moe %s`", command)
		}
	}
	for _, b := range blocks(t) {
		if len(b.info) == 0 || b.info[0] != "bash" {
			continue
		}
		for _, line := range strings.Split(b.text, "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 2 && fields[0] == "moe" && !known[fields[1]] {
				t.Errorf("%s: example uses an unknown command: %s", b.topic, line)
			}
		}
	}
	// 正文里写成 `moe <命令>` 的也一样。
	for _, m := range regexp.MustCompile("`moe ([a-z]+)[^`]*`").FindAllStringSubmatch(all, -1) {
		if !known[m[1]] && m[1] != "guide" {
			t.Errorf("text mentions an unknown command: `moe %s`", m[1])
		}
	}
}

// 示例里的 Python 至少是合法的语法。
func TestPythonExamples(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	count := 0
	for i, b := range blocks(t) {
		if len(b.info) == 0 || b.info[0] != "python" {
			continue
		}
		count++
		file := filepath.Join(t.TempDir(), "example.py")
		if err := os.WriteFile(file, []byte(b.text), 0o644); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(python, "-m", "py_compile", file).CombinedOutput(); err != nil {
			t.Errorf("%s: python example #%d does not compile: %v\n%s\n%s", b.topic, i, err, out, b.text)
		}
	}
	if count < 4 {
		t.Errorf("only %d Python examples", count)
	}
}
