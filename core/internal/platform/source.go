package platform

import (
	"net/http"
	"os"
	"strconv"

	"moengine/core/internal/auth"
	"moengine/core/internal/deploy"
)

// sourceDownload 把 App 当前的代码打成 tar.gz 给 moe clone：用于上传部署和手动放的代码。
// git 来源的应用让客户端直接 clone 仓库；?all=1 连 .gitignore 里的文件一起给。
func (h *Handler) sourceDownload(w http.ResponseWriter, r *http.Request, _ *auth.User) {
	app := h.opts.Apps.Get(r.PathValue("id"))
	if app == nil || app.Manifest == nil || app.External != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown_app"})
		return
	}
	if info := h.opts.Deploys.Source(r.Context(), app.ID, true); info.Type == deploy.SourceGit {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "this app is deployed from git; clone the repository"})
		return
	}
	archive, count, err := h.opts.Deploys.SourceArchive(r.Context(), app.Dir, r.URL.Query().Get("all") == "1")
	if err != nil {
		h.deployError(w, err)
		return
	}
	defer os.Remove(archive)
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("X-Moe-Files", strconv.Itoa(count))
	serveFile(w, r, archive)
}
