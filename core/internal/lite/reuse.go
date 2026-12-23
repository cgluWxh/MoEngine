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
)

// A reference names an existing data space, but grants no write access.
// A bound workspace_resource supersedes it. No lifecycle or migration job.
type dataRoute struct {
	scope, data, root string
	pending, bound    bool
}

func (h *hosts) route(session string, p project) (dataRoute, error) {
	d := dataRoute{data: p.id()}
	if session == "" {
		return d, nil
	}
	if !validID.MatchString(session) {
		return d, errors.New("无效的 Lite 会话")
	}
	db := h.store.db
	d.scope = session
	err := db.QueryRow(`SELECT workspace FROM workspace_sessions WHERE session=?`, session).Scan(&d.scope)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return d, err
	}
	err = db.QueryRow(`SELECT data_id,root FROM workspace_resources WHERE scope=? AND project=? ORDER BY rowid DESC LIMIT 1`, d.scope, p.id()).Scan(&d.data, &d.root)
	if err == nil {
		d.bound = true
		return d, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return d, err
	}
	err = db.QueryRow(`SELECT r.data_id,w.cwd FROM reuse_refs r JOIN workspaces w ON w.id=r.scope WHERE r.scope=? AND r.project=?`, d.scope, p.id()).Scan(&d.data, &d.root)
	if errors.Is(err, sql.ErrNoRows) {
		return d, nil
	}
	d.pending = err == nil
	return d, err
}
func dataSite(p project, root, data string) string {
	if data != "" && data != p.id() {
		p.Stable = data
	}
	return siteID(p, root)
}

var needUse = errors.New("当前仅参考来源应用，数据只读。请先用 moe use <应用> --fresh、--share 或 --copy 绑定数据空间")

func (h *hosts) useCommand(w http.ResponseWriter, r *http.Request) {
	var q struct{ Session, Source, Mode, From string }
	if !decode(w, r, &q) {
		return
	}
	if err := h.useFrom(r.Context(), q.Session, q.Source, q.Mode, q.From); err != nil {
		commandError(w, err.Error(), 409)
		return
	}
	w.WriteHeader(204)
}
func (h *hosts) use(ctx context.Context, session, source, mode string) error {
	return h.useFrom(ctx, session, source, mode, "")
}

func (h *hosts) useRoute(session string, p project, from string) (dataRoute, error) {
	d, err := h.route(session, p)
	if err != nil || d.bound || session == "" {
		return d, err
	}
	if from == "" {
		if d.pending {
			return d, nil
		}
		var count int
		if err = h.store.db.QueryRow(`SELECT count(DISTINCT usage),coalesce(min(usage),'') FROM message_resources WHERE session=? AND resource_id=? AND usage<>''`, session, "res_"+p.id()).Scan(&count, &from); err != nil {
			return d, err
		}
		if count == 0 {
			return d, nil
		}
		if count > 1 {
			return d, errors.New("有多个引用来源，请使用 moe use <应用> --from <usageId> --fresh|--share|--copy 明确选择")
		}
	}
	var raw string
	err = h.store.db.QueryRow(`SELECT facts FROM message_resources WHERE session=? AND resource_id=? AND usage=? ORDER BY rowid DESC LIMIT 1`, session, "res_"+p.id(), from).Scan(&raw)
	var ref frozenReference
	if err != nil || json.Unmarshal([]byte(raw), &ref) != nil || ref.Data == "" {
		return d, errors.New("当前对话没有引用该应用来源，请用 & 重新选择")
	}
	if _, err = h.freezeReferences([]resourceTarget{{ref.ID, from, ref.Version}}); err != nil {
		return d, err
	}
	if h.workspace == nil {
		return d, errors.New("无法确定当前工作目录")
	}
	d.root = h.workspace(session)
	if d.root == "" {
		return d, errors.New("无法确定当前工作目录")
	}
	d.data = ref.Data
	d.pending = true
	return d, nil
}
func (h *hosts) useFrom(ctx context.Context, session, source, mode, from string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	p, ok := h.projects[source]
	if filepath.IsAbs(source) {
		p, ok = h.bySource(source)
	}
	if !ok {
		return errors.New("应用未登记")
	}
	d, err := h.useRoute(session, p, from)
	if err != nil {
		return err
	}
	if d.bound {
		return errors.New("当前任务已绑定，请使用 show，不可重复分配数据空间")
	}
	if !d.pending {
		return errors.New("请先从应用选择「在新任务中使用」")
	}
	t, err := h.presentation(d.root, p.Name)
	if err != nil {
		return err
	}
	data := d.data
	switch mode {
	case "share":
	case "copy", "fresh":
		var key [12]byte
		rand.Read(key[:])
		data = fmt.Sprintf("d-%x", key)
	default:
		return errors.New("请选择 --fresh、--share 或 --copy")
	}
	if mode == "copy" {
		// Avoid blocking other apps on a large copy; revalidate before publishing.
		h.mu.Unlock()
		err = h.api.Files.CloneData(ctx, d.data, data)
		h.mu.Lock()
		if err != nil {
			return err
		}
		defer func() {
			if err != nil {
				_ = h.stores.Drop(data)
			}
		}()
		var current dataRoute
		current, err = h.useRoute(session, p, from)
		if err != nil {
			return err
		}
		if current != d || h.projects[p.Name] != p {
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
	if err = recordShow(tx, session, p.id(), t, false); err != nil {
		return err
	}
	if _, err = tx.Exec(`DELETE FROM reuse_refs WHERE scope=? AND project=?`, d.scope, p.id()); err != nil {
		return err
	}
	if err = tx.Commit(); err == nil {
		h.revision++
	}
	return err
}
