package lite

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
)

// Which data an app uses in a conversation. Only an actual binding of the work
// changes it; references carried by messages never do.
type dataRoute struct {
	data, root string
	bound      bool
}

func (h *hosts) route(session string, p project) (dataRoute, error) {
	d := dataRoute{data: p.id()}
	if session == "" {
		return d, nil
	}
	if !validID.MatchString(session) {
		return d, errors.New("无效的 Lite 会话")
	}
	scope, err := memberScope(h.store.db, session)
	if errors.Is(err, errNotMember) {
		return d, nil
	}
	if err != nil {
		return d, err
	}
	err = h.store.db.QueryRow(`SELECT data_id,root FROM workspace_resources WHERE scope=? AND project=? ORDER BY rowid DESC LIMIT 1`, scope, p.id()).Scan(&d.data, &d.root)
	if errors.Is(err, sql.ErrNoRows) {
		return d, nil
	}
	d.bound = err == nil
	return d, err
}
func dataSite(p project, root, data string) string {
	if data != "" && data != p.id() {
		p.Stable = data
	}
	return siteID(p, root)
}

// Resolve an explicitly named source. It must have been referenced in this
// conversation, belong to this app and still be the same registration and data.
func (h *hosts) referencedData(session string, p project, usage string) (string, error) {
	var raw string
	err := h.store.db.QueryRow(`SELECT facts FROM message_resources WHERE session=? AND usage=? ORDER BY rowid DESC LIMIT 1`, session, usage).Scan(&raw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	var ref frozenReference
	if err != nil || json.Unmarshal([]byte(raw), &ref) != nil || ref.Data == "" {
		return "", errors.New("当前对话没有引用该来源，请用 & 选择具体使用来源")
	}
	if t, ok := h.findTab(usage); !ok || t.project != p.id() {
		return "", errors.New("该来源不属于此应用或已失效")
	}
	if _, err = h.freezeReferences([]resourceTarget{{ref.ID, usage, ref.Version}}); err != nil {
		return "", err
	}
	return ref.Data, nil
}

func (h *hosts) useCommand(w http.ResponseWriter, r *http.Request) {
	var q struct{ Session, Source, Mode, From string }
	if !decode(w, r, &q) {
		return
	}
	if err := h.use(r.Context(), q.Session, q.Source, q.Mode, q.From); err != nil {
		commandError(w, err.Error(), 409)
		return
	}
	h.mu.Lock()
	p, ok := h.projects[q.Source]
	if !ok {
		p, _ = h.bySource(q.Source)
	}
	h.mu.Unlock()
	data := map[string]string{"fresh": "new and empty", "share": "shared with " + q.From, "copy": "copied from " + q.From}[q.Mode]
	respond(w, map[string]string{"message": fmt.Sprintf(`Bound and shown: %s | Data: %s | Live state: "$MOE_CLI" context`, strings.Join(strings.Fields(p.Title), " "), data)})
}

func (h *hosts) use(ctx context.Context, session, source, mode, from string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	p, ok := h.projects[source]
	if filepath.IsAbs(source) {
		p, ok = h.bySource(source)
	}
	if !ok {
		return errors.New("应用未登记")
	}
	scope, err := memberScope(h.store.db, session)
	if err != nil {
		return err
	}
	// Resolve again after a copy, which runs without the lock.
	resolve := func() (string, error) {
		d, err := h.route(session, p)
		if err != nil {
			return "", err
		}
		if d.bound {
			return "", errors.New("当前任务已绑定，请使用 show，不可重复分配数据空间")
		}
		if mode == "fresh" {
			return "", nil
		}
		return h.referencedData(session, p, from)
	}
	if mode != "fresh" && mode != "share" && mode != "copy" {
		return errors.New("请选择 --fresh、--share 或 --copy")
	}
	if mode != "fresh" && from == "" {
		return errors.New("请用 --from <usageId> 指定来源。使用应用的默认数据时直接 show 即可")
	}
	original, err := resolve()
	if err != nil {
		return err
	}
	if h.workspace == nil {
		return errors.New("无法确定当前工作目录")
	}
	root := h.workspace(session)
	if root == "" {
		return errors.New("无法确定当前工作目录")
	}
	t, err := h.presentation(root, p.Name)
	if err != nil {
		return err
	}
	data := original
	if mode != "share" {
		var key [12]byte
		rand.Read(key[:])
		data = fmt.Sprintf("d-%x", key)
	}
	if mode == "copy" {
		// Avoid blocking other apps on a large copy; revalidate before publishing.
		h.mu.Unlock()
		err = h.api.Files.CloneData(ctx, original, data)
		h.mu.Lock()
		if err != nil {
			return err
		}
		defer func() {
			if err != nil {
				_ = h.stores.Drop(data)
			}
		}()
		var current string
		if current, err = resolve(); err != nil {
			return err
		}
		if current != original || h.projects[p.Name] != p {
			err = errors.New("来源或绑定已变化")
			return err
		}
	}
	t.dataID = data
	t.AppID = dataSite(p, t.Root, data)
	tx, err := h.store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = h.recordUse(tx, scope, session, t, false); err != nil {
		return err
	}
	if err = tx.Commit(); err == nil {
		h.revision++
	}
	return err
}
