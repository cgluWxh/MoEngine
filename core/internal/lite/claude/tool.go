package claude

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

type toolInput struct {
	FilePath                          string `json:"file_path"`
	Description, Pattern, Path, Query string
	Command                           any
	Offset, Limit                     any
}

func (p part) tool() string {
	in := p.Input
	name := map[string]string{"Read": "读取", "Write": "写入", "Edit": "编辑", "Bash": "执行", "Grep": "搜索", "Glob": "查找", "WebSearch": "网页搜索", "Agent": "子任务"}[p.Name]
	value := cmp.Or(in.Description, in.Pattern, in.Path, in.Query)
	if in.FilePath != "" {
		value = filepath.Base(in.FilePath)
	}
	if p.Name == "Read" {
		start, _ := in.Offset.(float64)
		limit, _ := in.Limit.(float64)
		if limit > 0 {
			start = max(1, start)
			value += fmt.Sprintf(":%.0f-%.0f", start, start+limit-1)
		} else if start > 0 {
			value += fmt.Sprintf(":%.0f-", start)
		}
	}
	if cmd, ok := in.Command.(string); ok && p.Name == "Bash" {
		value = cmd
	}
	return strings.TrimSpace(cmp.Or(name, p.Name) + " " + Short(strings.Join(strings.Fields(value), " "), 180))
}

type ToolDetail struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Path        string `json:"path,omitempty"`
	Input       string `json:"input,omitempty"`
	Old         string `json:"old,omitempty"`
	Output      string `json:"output,omitempty"`
	Image       bool   `json:"image,omitempty"`
	Done        bool   `json:"done"`
	Failed      bool   `json:"failed"`
	Truncated   bool   `json:"truncated"`
}

// Read only records mentioning this call. Never open a path from the tool input.
func ReadTool(ctx context.Context, path, id string, full bool) (*ToolDetail, error) {
	return ReadToolAt(ctx, path, id, full, -1)
}

func ReadToolAt(ctx context.Context, path, id string, full bool, end int64) (*ToolDetail, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	scan := bufio.NewScanner(toolReader(f, end))
	scan.Buffer(nil, 32<<20)
	needle := []byte(id)
	var d ToolDetail
	for scan.Scan() {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !bytes.Contains(scan.Bytes(), needle) {
			continue
		}
		var r record
		if json.Unmarshal(scan.Bytes(), &r) != nil || r.IsSidechain {
			continue
		}
		var parts []struct {
			Type, ID, Name string
			Input          json.RawMessage
			ToolID         string `json:"tool_use_id"`
			Failed         bool   `json:"is_error"`
			Content        json.RawMessage
		}
		if json.Unmarshal(r.Message.Content, &parts) != nil {
			continue
		}
		for _, p := range parts {
			if r.Type == "assistant" && (p.Type == "tool_use" || p.Type == "server_tool_use") && p.ID == id {
				var in struct {
					toolInput
					Content string
					Old     string `json:"old_string"`
					New     string `json:"new_string"`
				}
				_ = json.Unmarshal(p.Input, &in)
				cmd, _ := in.Command.(string)
				d.Name = p.Name
				d.Description = in.Description
				d.Path = cmp.Or(in.FilePath, in.Path)
				switch p.Name {
				case "Bash", "Read", "Write", "Edit":
					d.Input = cmp.Or(cmd, in.Content, in.New)
				default:
					d.Input = string(p.Input)
				}
				d.Old = in.Old
			}
			if r.Type == "user" && p.Type == "tool_result" && p.ToolID == id && d.Name != "" {
				d.Done = true
				d.Failed = p.Failed
				if json.Unmarshal(p.Content, &d.Output) != nil {
					var blocks []struct{ Type, Text string }
					_ = json.Unmarshal(p.Content, &blocks)
					var out strings.Builder
					for _, b := range blocks {
						if b.Type == "image" && d.Name == "Read" && !d.Failed {
							d.Image = true
						}
						if b.Text != "" {
							out.WriteString(b.Text)
							out.WriteByte('\n')
						}
					}
					d.Output = out.String()
				}
			}
		}
		if d.Done {
			break
		}
	}
	if err := scan.Err(); err != nil {
		return nil, err
	}
	if d.Name == "" {
		return nil, os.ErrNotExist
	}
	if !full {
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
	return &d, nil
}
