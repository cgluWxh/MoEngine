package claude

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"moengine/core/internal/lite/agent"
)

type packet struct {
	Type, Subtype, Status, Result, UUID string
	IsReplay                            bool
	Tasks                               []struct{}
	Parent                              string `json:"parent_tool_use_id"`
	IsError                             bool   `json:"is_error"`
	Event                               struct {
		Type    string
		Block   part `json:"content_block"`
		Message struct{ Usage usage }
		Usage   usage
		Delta   struct {
			Type, Text, Thinking string
			PartialJSON          string `json:"partial_json"`
		}
	}
	Message struct {
		Content []part
		Model   string
		Usage   usage
	}
	Rate struct {
		Windows *agent.Windows `json:"unifiedWindows"`
	} `json:"rate_limit_info"`
	ModelUsage map[string]struct{ ContextWindow int }
}

func input(p Prompt, id string) []byte {
	blocks := []any{}
	for _, im := range p.Images {
		kind, data, _ := strings.Cut(im, ";base64,")
		blocks = append(blocks, map[string]any{"type": "image", "source": map[string]string{"type": "base64", "media_type": strings.TrimPrefix(kind, "data:"), "data": data}})
	}
	if p.Text != "" {
		blocks = append(blocks, partInput{Type: "text", Text: p.Text})
	}
	record := map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": blocks}}
	if id != "" {
		record["uuid"] = id // Comes back when Claude reads the message.
	}
	b, _ := json.Marshal(record)
	return append(b, '\n')
}

type partInput struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// How long to keep accepting messages for background work, and for the turn
// that normally follows the end of the last task.
const (
	taskWait = 30 * time.Minute
	wakeWait = 5 * time.Second
)

// Run has the lifetime of the local service, not the POST or event subscription.
// The input already holds p; later messages join the run while it accepts them.
func Run(ctx context.Context, s Session, p Prompt, in *Input, publish func(Progress), quota func(Windows), window func(string, int)) error {
	defer in.Close()
	args := []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--include-partial-messages", "--replay-user-messages", "--permission-mode", "auto", "--model", p.Model, "--effort", p.Effort}
	if p.AutoCompact > 0 {
		args = append(args, "--autocompact", fmt.Sprint(p.AutoCompact))
	}
	// Let Claude preserve the original prompt snapshot, including for CLI sessions.
	if p.Fork != nil {
		args = append(args, "--resume", p.Fork.Parent, "--fork-session", "--session-id", s.ID, "--resume-session-at", p.Fork.Boundary)
	} else if s.Path == "" {
		args = append(args, "--append-system-prompt", agent.Instructions(), "--session-id", s.ID)
	} else {
		args = append(args, "--resume", s.ID)
	}
	cmd, err := claudeCommand(ctx, args)
	if err != nil {
		return err
	}
	cmd.Dir = s.Cwd
	cmd.Stdin = in
	cmd.WaitDelay = 3 * time.Second
	if cmd.Env, err = agent.Environ(cmd.Environ(), s, p); err != nil {
		return err
	}
	cmd.Env = append(cmd.Env, "CLAUDE_CODE_PRINT_BG_WAIT_CEILING_MS=1800000")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cleanup, err := agent.Start(cmd)
	if err != nil {
		return err
	}
	defer cleanup()
	state := p.Initial("Claude")
	state.Status = "正在思考"
	publish(state)
	scan := bufio.NewScanner(stdout)
	scan.Buffer(make([]byte, 65536), 32<<20)
	newText := true
	partial := false
	var completed, streamedBytes, reported int
	var completedEstimated bool
	var failure error
	var result bool
	var tasks int
	idle := false
	expire := time.AfterFunc(taskWait, in.Close)
	expire.Stop()
	defer expire.Stop()
	for scan.Scan() {
		var d packet
		if json.Unmarshal(scan.Bytes(), &d) != nil || d.Parent != "" {
			continue
		}
		if d.Status == "requesting" || d.Event.Type == "message_start" {
			idle = false
			expire.Stop()
		}
		switch d.Type {
		case "stream_event":
			e := d.Event
			switch e.Type {
			case "message_start":
				completedEstimated = state.Estimated
				completed, streamedBytes, reported = state.Output, 0, e.Message.Usage.Output
				state.Status, state.ActiveTool = "正在思考", false
			case "message_delta":
				reported = max(reported, e.Usage.Output)
				if e.Usage.Output > 0 {
					streamedBytes = 0
				}
			case "content_block_start":
				state.ActiveTool = false
				switch e.Block.Type {
				case "text":
					newText = true
					state.Status = "正在撰写"
				case "thinking", "redacted_thinking":
					state.Status = "正在思考"
				case "tool_use", "server_tool_use":
					state.Status = e.Block.tool()
				}
			case "content_block_delta":
				n := len(e.Delta.Text) + len(e.Delta.Thinking) + len(e.Delta.PartialJSON)
				if n == 0 {
					continue
				}
				streamedBytes += n
				if e.Delta.Type == "text_delta" && e.Delta.Text != "" {
					if newText {
						state.Items = append(state.Items, Block{Kind: "assistant"})
						newText = false
					}
					partial = true
					state.Items[len(state.Items)-1].Text += e.Delta.Text
				}
			default:
				continue
			}
		case "assistant":
			reported = max(reported, d.Message.Usage.Output)
			if d.Message.Model != "" {
				state.Model = d.Message.Model
			}
			if n := d.Message.Usage.tokens(); n > 0 {
				state.Used = n
			}
			for _, b := range d.Message.Content {
				switch b.Type {
				case "tool_use", "server_tool_use":
					state.Status = b.tool()
					state.ActiveTool = true
					state.Items = append(state.Items, Block{Kind: "tool", ToolID: b.ID, Text: state.Status})
					newText = true
				case "text":
					state.Status, state.ActiveTool = "正在撰写", false
					if !partial && b.Text != "" {
						state.Items = append(state.Items, Block{Kind: "assistant", Text: b.Text})
					}
					newText = true
				}
			}
			partial = false
		case "user":
			if d.IsReplay {
				sent, ok := in.take(d.UUID)
				if !ok {
					continue
				}
				state.Items = append(state.Items, sent.Block())
				state.Status, state.ActiveTool = "正在思考", false
				newText, partial = true, false
				break
			}
			for _, result := range d.Message.Content {
				if result.ToolID == "" || !result.Failed {
					continue
				}
				state.Items = slices.Clone(state.Items)
				for i := range state.Items {
					if state.Items[i].ToolID == result.ToolID {
						state.Items[i].Failed = true
					}
				}
			}
		case "system":
			if d.Status == "compacting" {
				state.ActiveTool = false
				state.Status = "正在压缩上下文"
			} else if d.Subtype == "compact_boundary" {
				state.Items = append(state.Items, Block{Kind: "compact", Text: "已压缩上下文"})
				state.Status, state.ActiveTool = "正在思考", false
				state.Used = 0
				newText = true
			} else {
				if d.Subtype == "background_tasks_changed" {
					if tasks = len(d.Tasks); idle && tasks == 0 {
						expire.Reset(wakeWait)
					}
				}
				continue
			}
		case "rate_limit_event":
			if q := d.Rate.Windows; q != nil {
				q.At = time.Now().UnixMilli()
				quota(*q)
			}
			continue
		case "result":
			result = true
			for m, u := range d.ModelUsage {
				if u.ContextWindow > 0 {
					window(m, u.ContextWindow)
				}
			}
			idle = true
			if tasks == 0 {
				in.Close()
			} else {
				expire.Reset(taskWait)
			}
			failure = nil
			if d.IsError {
				failure = fmt.Errorf("Claude: %s %s", d.Subtype, d.Result)
			}
			continue
		default:
			continue
		}
		// Usage is cumulative within one model message, not per content block.
		// Estimate only until the CLI reports the final output count.
		estimate := (streamedBytes + 3) / 4
		state.Output = completed + max(reported, estimate)
		state.Estimated = completedEstimated || estimate > reported
		copyState := state
		copyState.Items = slices.Clone(state.Items)
		publish(copyState)
	}
	if scan.Err() != nil {
		_ = cmd.Cancel()
	}
	in.Close()
	err = cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if scan.Err() != nil {
		return scan.Err()
	}
	if failure != nil {
		return failure
	}
	if err != nil {
		return fmt.Errorf("%w: %s", err, agent.Short(stderr.String(), 1200))
	}
	if !result {
		return errors.New("Claude 在返回结果前结束，请检查 CLI 登录和版本")
	}
	return nil
}
