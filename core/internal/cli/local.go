package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"moengine/core/internal/shell"
)

// LocalConfig never loads or modifies the user's Core credentials.
func LocalConfig() (Config, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Config{}, err
	}
	token, err := os.ReadFile(filepath.Join(home, ".moe", "zergit.token"))
	if err != nil {
		return Config{}, fmt.Errorf("请先启动 moe zergit: %w", err)
	}
	return Config{Server: "http://127.0.0.1:4533", Token: string(token)}, nil
}
func localSource(name string) (string, error) {
	if strings.ContainsAny(name, `/\`) || strings.EqualFold(filepath.Ext(name), ".html") || name == "." {
		return filepath.Abs(name)
	}
	return name, nil
}

// chatTurn names the browser page and the turn this process works for. Most
// agents get them at start; one that outlives its turns has to ask.
func (c *Client) chatTurn(ctx context.Context) (page, turn string, err error) {
	page, turn = os.Getenv("MOE_CHAT_PAGE"), os.Getenv("MOE_CHAT_TURN")
	session := os.Getenv("MOE_CHAT_SESSION")
	if turn != "" || session == "" {
		return page, turn, nil
	}
	var out struct{ Page, Turn string }
	err = c.call(ctx, "POST", "/api/lite/turn/"+url.PathEscape(session), nil, &out)
	return out.Page, out.Turn, err
}
func (c *Client) JavaScript(ctx context.Context, ref, code string) error {
	if len(code) > 256<<10 || strings.TrimSpace(code) == "" {
		return fmt.Errorf("expected JavaScript up to 256 KiB")
	}
	page, turn, err := c.chatTurn(ctx)
	if err != nil {
		return err
	}
	var out struct{ Result string }
	q := map[string]string{"session": os.Getenv("MOE_CHAT_SESSION"), "page": page, "turn": turn, "ref": ref, "code": code}
	if err := c.call(ctx, "POST", "/api/lite/js", q, &out); err != nil {
		return err
	}
	_, err = fmt.Fprintln(c.Out, out.Result)
	return err
}
func (c *Client) GetState(ctx context.Context, session, ref string) error {
	page, _, err := c.chatTurn(ctx)
	if err != nil {
		return err
	}
	var out struct{ Text string }
	if err := c.call(ctx, "POST", "/api/lite/state/get", map[string]string{"session": session, "page": page, "ref": ref}, &out); err != nil {
		return err
	}
	_, err = fmt.Fprintln(c.Out, out.Text)
	return err
}
func (c *Client) SetState(ctx context.Context, session, ref, patch string) error {
	if session == "" || !json.Valid([]byte(patch)) {
		return fmt.Errorf("A Lite conversation and a valid JSON patch are required.")
	}
	page, _, err := c.chatTurn(ctx)
	if err != nil {
		return err
	}
	if err := c.call(ctx, "POST", "/api/lite/state", map[string]any{"session": session, "ref": ref, "page": page, "patch": json.RawMessage(patch)}, nil); err != nil {
		return err
	}
	_, err = fmt.Fprintf(c.Out, "Applied | ref=%s\n", ref)
	return err
}
func (c *Client) ResolveLocal(ctx context.Context, name string) (string, error) {
	path, err := localSource(name)
	if err != nil || !filepath.IsAbs(path) {
		return path, err
	}
	var out struct{ Name string }
	err = c.call(ctx, "POST", "/api/lite/resolve", map[string]string{"source": path}, &out)
	return out.Name, err
}

// message runs a workspace command and prints its one-line result.
func (c *Client) message(ctx context.Context, path string, body any) error {
	var out struct{ Message string }
	if err := c.call(ctx, http.MethodPost, path, body, &out); err != nil {
		return err
	}
	_, err := fmt.Fprintln(c.Out, shell.Text(out.Message))
	return err
}
func (c *Client) Migrate(ctx context.Context, src, dst string) error {
	from, err := filepath.Abs(src)
	if err != nil {
		return err
	}
	to, err := filepath.Abs(dst)
	if err != nil {
		return err
	}
	return c.message(ctx, "/api/lite/migrate", map[string]string{"source": from, "destination": to})
}

// localSession tells the node which conversation is asking and, for one
// explicit read, which referenced use to look at.
type localSession struct{ session, from string }

func (s localSession) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	if s.session != "" {
		r.Header.Set("X-Moe-Session", s.session)
	}
	if s.from != "" {
		r.Header.Set("X-Moe-From", s.from)
	}
	return http.DefaultTransport.RoundTrip(r)
}
func (c *Client) SetLocalSession(session, from string) {
	c.local = true
	if session != "" || from != "" {
		c.SetTransport(localSession{session, from})
	}
}
func (c *Client) Use(ctx context.Context, source, session, mode, from string) error {
	if session == "" {
		return fmt.Errorf("请在 Lite 对话中执行或指定 --session")
	}
	path, err := localSource(source)
	if err != nil {
		return err
	}
	return c.message(ctx, "/api/lite/use", map[string]string{"session": session, "source": path, "mode": mode, "from": from})
}
func (c *Client) LocalContext(ctx context.Context, session string) error {
	var out struct{ Text string }
	q := map[string]string{"session": session}
	if session == os.Getenv("MOE_CHAT_SESSION") {
		page, _, err := c.chatTurn(ctx)
		if err != nil {
			return err
		}
		q["page"] = page
	}
	if err := c.call(ctx, "POST", "/api/lite/context", q, &out); err != nil {
		return err
	}
	fmt.Fprintln(c.Out, shell.Text(out.Text))
	return nil
}
func (c *Client) Show(ctx context.Context, name, session string, refresh bool, handler, state, description string, port int) error {
	name, err := localSource(name)
	if err != nil {
		return err
	}
	// A bare name can be a registered app or a file here. Lite knows which.
	path, err := filepath.Abs(name)
	if err != nil {
		return err
	}
	if session == "" {
		return fmt.Errorf("请在 Lite 会话中执行，或用 --session UUID 指定目标会话")
	}
	body := map[string]any{"name": name, "path": path, "session": session, "refresh": refresh, "with": handler}
	if port != 0 {
		body["port"] = port
	}
	if description != "" {
		if !utf8.ValidString(description) || len(description) > 16384 {
			return fmt.Errorf("--describe requires valid UTF-8, at most 16384 bytes")
		}
		body["describe"] = description
	}
	var result struct{ Message string }
	if session == os.Getenv("MOE_CHAT_SESSION") {
		page, _, err := c.chatTurn(ctx)
		if err != nil {
			return err
		}
		if page != "" {
			body["page"] = page
		}
	}
	if state != "" {
		if !json.Valid([]byte(state)) {
			return fmt.Errorf("--state requires a JSON object")
		}
		body["state"] = json.RawMessage(state)
	}
	if err := c.call(ctx, http.MethodPost, "/api/lite/show", body, &result); err != nil {
		return err
	}
	if refresh && result.Message == "" {
		result.Message = "Refresh requested. The user must accept it; a reload expires old state references. Do not patch the old instance."
	}
	if result.Message != "" {
		fmt.Fprintln(c.Out, shell.Text(result.Message))
		return nil
	}
	fmt.Fprintf(c.Out, "Requested presentation of %s in the conversation.\n", name)
	return nil
}

func (c *Client) Host(ctx context.Context, arg string, remove bool, showIn string) error {
	method := http.MethodPost
	body := map[string]string{}
	if remove {
		method = http.MethodDelete
		resolved, err := c.ResolveLocal(ctx, arg)
		if err != nil {
			return err
		}
		body["name"] = resolved
	} else {
		dir, err := filepath.Abs(arg)
		if err != nil {
			return err
		}
		body["dir"] = dir
	}
	var out struct {
		Name   string
		Reused bool
	}
	if err := c.call(ctx, method, "/api/lite/hosts", body, &out); err != nil {
		return err
	}
	if out.Reused {
		fmt.Fprintf(c.Out, "Existing resource restored. Run moe describe %s and reconcile any stale description or data assumptions with the current source before reuse.\n", out.Name)
	}
	if showIn != "" {
		return c.Show(ctx, out.Name, showIn, false, "", "", "", 0)
	}
	if remove {
		fmt.Fprintf(c.Out, "已取消托管 %s，保留本地数据。\n", out.Name)
	} else {
		fmt.Fprintf(c.Out, "已托管 %s，从 MoEngine Lite 的应用页打开。\n", out.Name)
	}
	return nil
}
func (c *Client) Invalidate(ctx context.Context, id string, scope DataScope, topic string) error {
	sc, err := scope.normalized()
	if err != nil {
		return err
	}
	if err = c.call(ctx, http.MethodPost, appPath(id, "/moe/events/invalidate")+sc.query(nil), map[string]string{"scope": sc.Scope, "topic": topic}, nil); err != nil {
		return err
	}
	_, err = fmt.Fprintf(c.Out, "Sent: %q to pages subscribed in %s\n", topic, sc.label())
	return err
}
