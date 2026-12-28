package codex

import (
	"cmp"
	"encoding/json"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"moengine/core/internal/lite/agent"
)

// call is one tool use, whichever of Codex's several records described it.
type call struct {
	name, label, value  string
	path, input, output string
	image               bool
}

func (c call) status() string {
	if c.name == "" {
		return ""
	}
	return agent.ToolStatus(c.label, c.value)
}

func (c call) detail() agent.ToolDetail {
	return agent.ToolDetail{Name: c.name, Path: c.path, Input: c.input, Output: c.output, Image: c.image}
}

// shell shows a command without the shell that Codex wraps around it.
func shell(command, raw string) call {
	name := "Bash"
	if pwsh.MatchString(raw) {
		name, command = "PowerShell", utf8Output.ReplaceAllString(command, "")
	}
	return call{name: name, label: "执行", value: command, input: command}
}

var (
	pwsh       = regexp.MustCompile(`(?is)^(?:'[^'\n]*|"[^"\n]*|\S*)(?:pwsh|powershell)(?:\.exe)?['"]? (?:-No\w+ )*-Command (.+)$`)
	utf8Output = regexp.MustCompile(`^\[Console\]::OutputEncoding\s*=[^;\n]*;\s*`)
)

func script(argv []string) call {
	raw := strings.Join(argv, " ")
	if n := len(argv); n >= 3 && (pwsh.MatchString(raw) || n == 3 && strings.HasPrefix(argv[1], "-") && strings.HasSuffix(argv[1], "c")) {
		return shell(argv[n-1], raw)
	}
	return shell(raw, raw)
}

var wrapped = regexp.MustCompile(`(?s)^\S*/?(?:ba|z|da)?sh -l?c (.+)$`)

func unwrap(command string) string {
	m := wrapped.FindStringSubmatch(command)
	if m == nil {
		m = pwsh.FindStringSubmatch(command)
	}
	if m == nil {
		return command
	}
	s := m[1]
	if len(s) > 1 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return strings.ReplaceAll(s[1:len(s)-1], `'\''`, "'")
	}
	if len(s) > 1 && s[0] == '"' && s[len(s)-1] == '"' {
		return regexp.MustCompile("\\\\([\"\\\\$`])").ReplaceAllString(s[1:len(s)-1], "$1")
	}
	return s
}

func patch(paths []string, diff string) call {
	names := make([]string, len(paths))
	for i, p := range paths {
		names[i] = filepath.Base(p)
	}
	return call{name: "Diff", label: "编辑", value: strings.Join(names, " "), path: strings.Join(paths, "\n"), input: diff}
}

func view(path string) call {
	return call{name: "Read", label: "读取", value: filepath.Base(path), path: path, image: true}
}

func other(label, value string, input any) call {
	raw, _ := json.Marshal(input)
	return call{name: cmp.Or(label, "Tool"), label: cmp.Or(label, "Tool"), value: value, input: string(raw)}
}

// liveItem is an app-server ThreadItem.
type liveItem struct {
	Type, ID, ClientID, Text, Status string
	Command, Path, Query             string
	Server, Tool, Prompt             string
	Changes                          []struct{ Path, Diff string }
}

func (it liveItem) tool() call {
	switch it.Type {
	case "commandExecution":
		return shell(unwrap(it.Command), it.Command)
	case "fileChange":
		var paths []string
		for _, c := range it.Changes {
			paths = append(paths, c.Path)
		}
		return patch(paths, "")
	case "webSearch":
		return other("网页搜索", it.Query, nil)
	case "imageView":
		return view(it.Path)
	case "mcpToolCall":
		return other(it.Server+"."+it.Tool, "", nil)
	case "dynamicToolCall":
		return other(it.Tool, "", nil)
	case "collabAgentToolCall":
		return other("子任务", it.Prompt, nil)
	case "imageGeneration":
		return other("生成图片", "", nil)
	}
	return call{}
}

// item is the same thing as saved in a rollout.
type item struct {
	Type, ID, Kind, Text, Status, Query, Path string
	ClientID                                  string `json:"client_id"`
	Command                                   []string
	Aggregated                                string `json:"aggregated_output"`
	ExitCode                                  int    `json:"exit_code"`
	Stdout                                    string
	Server, Tool, Prompt                      string
	Arguments                                 json.RawMessage
	Result                                    json.RawMessage
	Results                                   json.RawMessage
	Content                                   []content
	Changes                                   map[string]struct {
		Type, Content string
		Diff          string `json:"unified_diff"`
	}
}

type content struct {
	Type, Text string
	URL        string `json:"url"`
	ImageURL   string `json:"image_url"`
}

func (it item) failed() bool {
	return it.Status == "failed" || it.Status == "declined" || it.ExitCode != 0
}

func (it item) tool() call {
	switch it.Type {
	case "CommandExecution":
		c := script(it.Command)
		c.output = it.Aggregated
		return c
	case "FileChange":
		var paths []string
		for p := range it.Changes {
			paths = append(paths, p)
		}
		slices.Sort(paths)
		var diff strings.Builder
		for _, p := range paths {
			c := it.Changes[p]
			diff.WriteString(map[string]string{"add": "新增 ", "delete": "删除 "}[c.Type] + p + "\n")
			sign := map[string]string{"add": "+", "delete": "-"}[c.Type]
			if sign == "" {
				diff.WriteString(c.Diff)
			} else if c.Content != "" {
				for line := range strings.SplitSeq(strings.TrimSuffix(c.Content, "\n"), "\n") {
					diff.WriteString(sign + line + "\n")
				}
			}
			diff.WriteByte('\n')
		}
		c := patch(paths, diff.String())
		c.output = it.Stdout
		return c
	case "WebSearch":
		return other("网页搜索", it.Query, nil)
	case "Extension":
		if strings.HasPrefix(it.Kind, "web") {
			c := other("网页搜索", it.Query, it.Query)
			c.output = string(it.Results)
			return c
		}
		return other(it.Kind, it.Query, nil)
	case "ImageView":
		return view(it.Path)
	case "McpToolCall", "DynamicToolCall":
		name := it.Tool
		if it.Server != "" {
			name = it.Server + "." + name
		}
		c := other(name, "", it.Arguments)
		c.output = string(it.Result)
		return c
	case "CollabAgentToolCall":
		return other("子任务", it.Prompt, it.Prompt)
	case "ImageGeneration":
		return other("生成图片", "", nil)
	}
	return call{}
}

var nested = regexp.MustCompile(`(?s)exec_command\(\s*(\{.*?\})\s*\)`)
var nestedCmd = regexp.MustCompile(`["']?cmd["']?\s*:\s*("(?:[^"\\]|\\.)*")`)
var patched = regexp.MustCompile(`(?m)^\*\*\* (?:Add|Update|Delete) File: (.+)$`)

// tool reads the model's own call, for versions that saved nothing better.
func (p payload) tool() call {
	var args struct {
		Cmd, Path, Query string
		Command          []string
		Chars            string
	}
	text := p.Arguments
	_ = json.Unmarshal([]byte(text), &args)
	switch p.Name {
	case "exec_command":
		return shell(args.Cmd, "")
	case "shell":
		return script(args.Command)
	case "write_stdin":
		c := other("终端输入", args.Chars, nil)
		c.input = text
		return c
	case "view_image":
		return view(args.Path)
	case "apply_patch":
		var paths []string
		for _, m := range patched.FindAllStringSubmatch(p.Input, -1) {
			paths = append(paths, m[1])
		}
		return patch(paths, p.Input)
	case "exec":
		c := call{name: "exec", label: "执行", value: p.Input, input: p.Input}
		if m := nested.FindStringSubmatch(p.Input); m != nil {
			if m = nestedCmd.FindStringSubmatch(m[1]); m != nil {
				var cmd string
				if json.Unmarshal([]byte(m[1]), &cmd) == nil {
					c.value = cmd
				}
			}
		}
		return c
	}
	if p.Type == "web_search_call" {
		return other("网页搜索", p.Action.Query, p.Action)
	}
	return call{name: p.Name, label: p.Name, input: cmp.Or(text, p.Input)}
}

// outputText accepts both the plain and the content-block form.
func outputText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		var wrapped struct{ Output *string }
		if strings.HasPrefix(s, "{") && json.Unmarshal([]byte(s), &wrapped) == nil && wrapped.Output != nil {
			return *wrapped.Output
		}
		return s
	}
	var blocks []content
	_ = json.Unmarshal(raw, &blocks)
	var out []string
	for _, b := range blocks {
		if b.Text != "" {
			out = append(out, b.Text)
		}
	}
	return strings.Join(out, "\n")
}

var exitCode = regexp.MustCompile(`(?m)^(?:Process exited with code|Exit code:) (-?\d+)`)

func outputFailed(text string) bool {
	if len(text) > 300 {
		text = text[:300]
	}
	m := exitCode.FindStringSubmatch(text)
	return m != nil && m[1] != "0"
}
