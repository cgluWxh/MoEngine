package platform

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"strconv"

	"moengine/core/internal/auth"
	"moengine/core/internal/deploy"
)

// maxUploadBytes 是上传包（压缩后）的上限。反向代理的 client_max_body_size 要不小于它。
const maxUploadBytes = 200 << 20

// deployApp 开始一次部署：JSON {source: "git"|"pull", repo, branch, commit, force}，
// 或 Content-Type: application/gzip 的项目 tar.gz。部署在后台进行，返回记录 ID。
func (h *Handler) deployApp(w http.ResponseWriter, r *http.Request, user *auth.User) {
	req := deploy.Request{}
	switch kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); kind {
	case "application/gzip":
		archive, err := h.saveUpload(w, r)
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "the upload is larger than 200 MiB"})
				return
			}
			h.fail(w, err)
			return
		}
		req.Source, req.Archive = deploy.SourceUpload, archive
	default:
		if !readJSON(w, r, &req) {
			return
		}
		if req.Source == deploy.SourceUpload {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "upload needs an application/gzip body"})
			return
		}
	}
	req.AppID, req.UserID = r.PathValue("id"), user.ID
	id, err := h.opts.Deploys.Start(r.Context(), req)
	if err != nil {
		if req.Archive != "" {
			os.Remove(req.Archive)
		}
		h.deployError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]int64{"deploy_id": id})
}

func (h *Handler) saveUpload(w http.ResponseWriter, r *http.Request) (string, error) {
	file, err := h.opts.Deploys.TempFile()
	if err != nil {
		return "", err
	}
	_, err = io.Copy(file, http.MaxBytesReader(w, r.Body, maxUploadBytes))
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(file.Name())
		return "", err
	}
	return file.Name(), nil
}

// deployStatus 返回部署状态和日志从 ?offset= 开始的部分；客户端用返回的 offset 继续取。
func (h *Handler) deployStatus(w http.ResponseWriter, r *http.Request, _ *auth.User) {
	id, err := strconv.ParseInt(r.PathValue("deploy"), 10, 64)
	if err != nil {
		h.deployError(w, deploy.ErrNotFound)
		return
	}
	// 先读状态再读日志：状态是结束时，日志一定已经写完。
	v, err := h.opts.Deploys.Get(r.Context(), id)
	if err != nil {
		h.deployError(w, err)
		return
	}
	offset, _ := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
	text, next, err := h.opts.Deploys.ReadLog(v, offset)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deploy": v, "log": text, "offset": next})
}

func (h *Handler) deployList(w http.ResponseWriter, r *http.Request, _ *auth.User) {
	list, err := h.opts.Deploys.List(r.Context(), r.PathValue("id"))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deploys": list})
}

func (h *Handler) gitKey(w http.ResponseWriter, _ *http.Request, _ *auth.User) {
	key, err := deploy.PublicKey()
	if err != nil {
		h.deployError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"public_key": key})
}

func (h *Handler) deployError(w http.ResponseWriter, err error) {
	var invalid deploy.InvalidError
	switch {
	case errors.As(err, &invalid):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	case errors.Is(err, deploy.ErrBusy):
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
	case errors.Is(err, deploy.ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
	default:
		h.fail(w, err)
	}
}
