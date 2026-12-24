package lite

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"moengine/core/internal/lite/claude"
)

// Snapshot values exist only during admission. A reference retains a route and
// an optimistic version, never a second copy of application state.
type stateSnapshot struct {
	invitation                               string
	tool                                     maintenanceTarget
	Reloaded                                 bool
	ControlVersion                           *int64
	Resource, Document, Fields               string
	Active, ActiveAtQuery                    bool
	Brief                                    bool // Nothing new: name the resource, omit its state.
	Page, Instance, Title, JSON, Description string
	Version                                  int64
	Writable                                 bool
}
type instanceRef struct {
	invitation                                         string
	tool                                               maintenanceTarget
	page, instance, session, resource, document, title string
	writable, readable                                 bool
	version                                            int64
	until                                              time.Time
}
type contextSnapshot struct {
	Resource string
	State    stateSnapshot
}
type patchReply struct {
	Missing     bool
	Result      string
	Snapshots   []contextSnapshot
	accepted    chan []string
	Staged      bool
	Snapshot    *stateSnapshot
	Page, Error string
	Version     int64
}
type stateRouter struct {
	mu      sync.Mutex
	refs    map[string]instanceRef
	pages   map[string]chan []byte
	replies map[string]chan patchReply
}

func newStateRouter() *stateRouter {
	return &stateRouter{refs: map[string]instanceRef{}, pages: map[string]chan []byte{}, replies: map[string]chan patchReply{}}
}
func (s *stateRouter) connect(page string) (<-chan []byte, func()) {
	if s == nil || !validID.MatchString(page) {
		return nil, func() {}
	}
	ch := make(chan []byte)
	s.mu.Lock()
	s.pages[page] = ch
	s.mu.Unlock()
	return ch, func() {
		s.mu.Lock()
		if s.pages[page] == ch {
			delete(s.pages, page)
			for key, r := range s.refs {
				if r.invitation != "" && r.page == page {
					delete(s.refs, key)
				}
			}
		}
		s.mu.Unlock()
	}
}

const stateTTL = 30 * time.Minute

// Compact validated JSON without decoding numbers or changing string values.
func promptJSON(raw string) string {
	var buf bytes.Buffer
	if err := json.Compact(&buf, []byte(raw)); err != nil {
		return raw
	}
	return buf.String()
}

// Successful tool results belong to the system temp directory, not chat storage.
func temporaryResult(pattern, data string) (string, error) {
	dir, err := filepath.Abs(os.TempDir())
	if err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", err
	}
	_, writeErr := f.WriteString(data)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

type snapshotBlock struct {
	ref             instanceRef
	key, meta, data string
	file            bool
}

// CLI and chat share validation and reference binding, not presentation.
func (s *stateRouter) receipt(session string, a stateSnapshot, handler string) (string, error) {
	blocks, err := s.admitSnapshots(session, []stateSnapshot{a}, &claude.Prompt{}, nil)
	if err != nil {
		return "", err
	}
	b := blocks[0]
	line := "ref=" + b.key
	if b.file {
		line += " | " + b.data
	} else if b.data != "" {
		line += " | state=" + b.data
	}
	return line + b.meta + " | Action: " + b.ref.cliActions(b.key, handler), nil
}

func (s *stateRouter) admit(session string, states []stateSnapshot, p *claude.Prompt, commit func(*claude.Prompt) error) error {
	snapshots, err := s.admitSnapshots(session, states, p, commit)
	if err != nil || len(snapshots) == 0 {
		return err
	}
	var blocks []string
	for _, b := range snapshots {
		block := "[" + b.ref.title + " | Instance: " + b.key + " (" + strings.Join(b.ref.actions(), ", ") + ")" + b.meta + "]"
		if b.file {
			block += "\n" + b.data
		} else if b.data != "" {
			block += "\n```json\n" + b.data + "\n```"
		}
		blocks = append(blocks, block)
	}
	prefix := strings.Join(blocks, "\n\n") + "\n\n"
	if !strings.Contains(p.Text, "\n\n---") || !(strings.HasPrefix(p.Text, ">") || strings.HasPrefix(p.Text, "[")) {
		prefix += "---\n\n"
	}
	p.Text = prefix + p.Text
	return nil
}

func (s *stateRouter) admitSnapshots(session string, states []stateSnapshot, p *claude.Prompt, commit func(*claude.Prompt) error) ([]snapshotBlock, error) {
	if len(states) == 0 {
		if commit != nil {
			return nil, commit(p)
		}
		return nil, nil
	}
	if s == nil || len(states) > 64 {
		return nil, errors.New("应用状态不可用或数量过多")
	}
	blocks := make([]snapshotBlock, 0, len(states))
	var paths []string
	defer func() {
		for _, path := range paths {
			_ = os.Remove(path)
		}
	}()
	for _, a := range states {
		script := validID.MatchString(a.Document) && a.Resource != ""
		readable := a.JSON != ""
		if !validID.MatchString(a.Page) || !validID.MatchString(a.Instance) || a.Version < 0 || len(a.JSON) > 4<<20 || (!readable && !script) || (readable && (!strings.HasPrefix(strings.TrimSpace(a.JSON), "{") || !json.Valid([]byte(a.JSON)))) {
			return nil, errors.New("应用状态无效或超过 4 MiB")
		}
		name := claude.Short(strings.Join(strings.Fields(a.Title), " "), 110)
		if !script {
			a.Document = ""
		}
		control := a.Version
		if a.ControlVersion != nil {
			control = *a.ControlVersion
			if control < 0 || control > a.Version {
				return nil, errors.New("无效的控制版本")
			}
		}
		ref := instanceRef{invitation: a.invitation, tool: a.tool, page: a.Page, instance: a.Instance, session: session, resource: a.Resource, document: a.Document, title: name, version: control, writable: readable && a.Writable, readable: readable, until: time.Now().Add(stateTTL)}
		title := ""
		if a.Writable && a.Fields != "" && !a.Brief {
			title += " | Writable: " + claude.Short(strings.Join(strings.Fields(a.Fields), " "), 160)
		}
		if a.Reloaded {
			title += " | Reloaded"
		}
		if a.ActiveAtQuery {
			title += " | Active resource at query time"
		} else if a.Active {
			title += " | Active resource at send time"
		}
		if a.Brief && readable {
			title += " | No new changes, state omitted"
		} else if a.Description != "" {
			title += " | Data: " + claude.Short(strings.Join(strings.Fields(a.Description), " "), 300)
		}
		block := snapshotBlock{ref: ref, meta: title, file: len(a.JSON) > 16<<10 && !a.Brief}
		if block.file {
			path, err := temporaryResult("moe-state-*.json", a.JSON)
			if err != nil {
				return nil, err
			}
			paths = append(paths, path)
			block.data = fmt.Sprintf("Local attachment: %q (temporary JSON snapshot, %d bytes)", path, len(a.JSON))
		} else if readable && !a.Brief {
			block.data = promptJSON(a.JSON)
		}
		blocks = append(blocks, block)
	}
	if commit != nil {
		if err := commit(p); err != nil {
			return nil, err
		}
	}
	paths = nil
	s.bind(blocks, p)
	return blocks, nil
}

// Bind only after successful admission. Concurrent reads of one document share a handle.
func (s *stateRouter) bind(blocks []snapshotBlock, p *claude.Prompt) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, r := range s.refs {
		if time.Now().After(r.until) {
			delete(s.refs, key)
		}
	}
	for i := range blocks {
		r := blocks[i].ref
		key := ""
		baseline := int64(-1)
		for id, old := range s.refs {
			if old.invitation == r.invitation && old.session == r.session && old.page == r.page && old.instance == r.instance && old.resource == r.resource && old.document == r.document {
				key = id
				baseline = old.version
				break
			}
		}
		if key == "" {
			key = s.newRef()
		}
		if p.CID != "" && r.writable {
			// Queuing a future observation must not authorize the running turn to overwrite it.
			if p.Controls == nil {
				p.Controls = map[string]int64{}
			}
			p.Controls[key] = r.version
			r.version = baseline
		} else {
			r.version = max(r.version, baseline)
		}
		s.refs[key] = r
		blocks[i].key = key
	}
}

// Short enough to repeat in every command. A ref is only a name: each use checks
// the conversation and page. Random, so an old one never names something new.
func (s *stateRouter) newRef() string {
	for {
		key := rand.Text()[:6]
		if _, taken := s.refs[key]; !taken {
			return key
		}
	}
}

func (r instanceRef) actions() []string {
	var actions []string
	if r.readable {
		actions = append(actions, "state get")
	}
	if r.writable {
		actions = append(actions, "state set")
	}
	if r.document != "" {
		actions = append(actions, "js")
	}
	return actions
}

func (r instanceRef) cliActions(key, handler string) string {
	commands := r.actions()
	for i, action := range commands {
		cmd := `"$MOE_CLI" ` + action + " " + key
		switch action {
		case "state set":
			switch handler {
			case markdownEditor:
				cmd += ` '{"find":"short phrase"}'`
			case textEditor:
				cmd += ` '{"line":N}'`
			case mediaPlayer:
				cmd += ` '{"currentTime":83.4}'`
			case pdfReader:
				cmd += ` '{"page":N}'`
			default:
				cmd += ` '<json>'`
			}
		case "js":
			cmd += ` '<javascript>'`
		}
		commands[i] = cmd
	}
	return strings.Join(commands, " | ")
}

func (s *stateRouter) activate(controls map[string]int64) {
	if len(controls) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, v := range controls {
		if ref, ok := s.refs[key]; ok {
			ref.version = max(ref.version, v)
			s.refs[key] = ref
		}
	}
}
func (s *stateRouter) reply(w http.ResponseWriter, r *http.Request) {
	var q patchReply
	if !decode(w, r, &q) {
		return
	}
	if q.Snapshots != nil {
		q.accepted = make(chan []string, 1)
	}
	s.mu.Lock()
	ch := s.replies[q.Page+":"+r.PathValue("id")]
	s.mu.Unlock()
	select {
	case ch <- q:
		if q.accepted == nil {
			w.WriteHeader(204)
			return
		}
		select {
		case ids := <-q.accepted:
			respond(w, ids)
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
			w.WriteHeader(410)
		}
	default:
		w.WriteHeader(410)
	}
}
func (h *hosts) setState(w http.ResponseWriter, r *http.Request) {
	s := h.states
	var q struct {
		Session, Ref, Page string
		Patch              json.RawMessage
	}
	if !decode(w, r, &q) {
		return
	}
	var fields map[string]json.RawMessage
	if len(q.Patch) > 4<<20 || json.Unmarshal(q.Patch, &fields) != nil || len(fields) == 0 || fields["__proto__"] != nil || fields["prototype"] != nil || fields["constructor"] != nil {
		commandError(w, "Expected a non-empty JSON patch with safe top-level keys (up to 4 MiB).", 400)
		return
	}
	s.mu.Lock()
	ref, ok := s.refs[q.Ref]
	stream := s.pages[ref.page]
	if !ok || !ref.writable || ref.version < 0 || ref.session != q.Session || q.Page != ref.page || time.Now().After(ref.until) {
		s.mu.Unlock()
		commandError(w, "Reference expired or not valid for this conversation. Do not retry it.", 409)
		return
	}
	if stream == nil {
		s.mu.Unlock()
		commandError(w, "The originating browser is offline. No patch delivered.", 409)
		return
	}
	id := rand.Text()
	key := ref.page + ":" + id
	reply := make(chan patchReply, 1)
	s.replies[key] = reply
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.replies, key); s.mu.Unlock() }()
	if h.store.db != nil && !h.workspaceAccess(ref) {
		commandError(w, "邀请已失效", 409)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	body, _ := json.Marshal(map[string]any{"id": id, "invitation": ref.invitation, "instance": ref.instance, "document": ref.document, "resource": ref.resource, "session": ref.session, "version": ref.version, "patch": q.Patch, "deadline": time.Now().Add(4 * time.Second).UnixMilli()})
	select {
	case stream <- body:
	case <-ctx.Done():
		commandError(w, "The originating browser did not receive the patch.", 409)
		return
	}
	select {
	case res := <-reply:
		if res.Missing {
			h.instanceGone(w, r, ref)
			return
		}
		if res.Error != "" {
			commandError(w, "Update not confirmed. Browser report (data): "+claude.Short(strings.Join(strings.Fields(res.Error), " "), 300), 409)
			return
		}
		if res.Version != ref.version+1 {
			commandError(w, "Unexpected state version. Do not retry the stale patch.", 409)
			return
		}
		s.mu.Lock()
		if latest, ok := s.refs[q.Ref]; ok {
			latest.version = max(latest.version, res.Version)
			if latest.invitation == "" {
				latest.until = time.Now().Add(stateTTL)
			}
			s.refs[q.Ref] = latest
		}
		s.mu.Unlock()
		w.WriteHeader(204)
	case <-ctx.Done():
		commandError(w, "Update not confirmed. Check the page before making further changes.", 409)
	}
}
