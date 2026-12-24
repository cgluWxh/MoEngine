package lite

import (
	"log/slog"
	"net/http"
)

const pinsKey = "pinnedResources"

// Pins belong to the resource itself, so a file and an app are pinned alike and
// every use of one resource agrees.
func (h *hosts) pins() map[string]bool {
	pins := map[string]bool{}
	h.store.get(pinsKey, &pins)
	return pins
}

// Earlier versions pinned registered apps only, by project.
func (h *hosts) convertPins() {
	var pins, apps map[string]bool
	if h.store.get(pinsKey, &pins); pins != nil {
		return
	}
	h.store.get("favoriteApps", &apps)
	pins = map[string]bool{}
	for _, p := range h.projects {
		if !apps[p.id()] {
			continue
		}
		id, err := h.projectResource(p)
		if err != nil {
			slog.Warn("转换应用固定状态失败", "app", p.Name, "error", err)
			continue
		}
		pins[id] = true
	}
	if err := h.store.put(pinsKey, pins); err != nil {
		slog.Warn("保存固定状态失败", "error", err)
	}
}

func (h *hosts) pinResource(w http.ResponseWriter, r *http.Request) {
	var q struct{ Pinned *bool }
	if !decode(w, r, &q) {
		return
	}
	if q.Pinned == nil {
		commandError(w, "缺少固定状态", 400)
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	t, err := h.target(r.PathValue("id"))
	if err != nil {
		commandError(w, err.Error(), 409)
		return
	}
	id := t.ResourceID
	if t.Standalone {
		if id, err = h.projectResource(h.projects[t.Name]); err != nil {
			commandError(w, err.Error(), 500)
			return
		}
	}
	pins := h.pins()
	if *q.Pinned {
		pins[id] = true
	} else {
		delete(pins, id)
	}
	if err := h.store.put(pinsKey, pins); err != nil {
		commandError(w, "保存固定状态失败", 500)
		return
	}
	h.revision++
	w.WriteHeader(http.StatusNoContent)
}
