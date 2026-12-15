package platform

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"strconv"

	"moengine/core/internal/auth"
	"moengine/core/internal/deploy"
	"moengine/core/internal/manifest"
)

// maxUploadBytes 是上传包（压缩后）的上限。反向代理的 client_max_body_size 要不小于它。
const maxUploadBytes = 200 << 20

// deployApp 开始一次部署：JSON {source: "git"|"pull", repo, branch, commit, force}，
// 或 Content-Type: application/gzip 的项目 tar.gz。部署在后台进行，返回记录 ID。
func (h *Handler) deployApp(w http.ResponseWriter, r *http.Request, user *auth.User) {
	id := r.PathValue("id")
	if !manifest.ValidName(id) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid app name"})
		return
	}
	// 先判断权限再读上传的内容。还不存在的名字，认领给部署的人（管理员也一样，owner 之后可以用 moe owner 改）；
	// 已经存在的，自己的 App 或管理员直接通过，别人的名字不能覆盖。
	canDeploy, err := h.canManage(r.Context(), id, user)
	if err != nil {
		h.fail(w, err)
		return
	}
	claimed := false
	owner, err := h.opts.Access.Owner(r.Context(), id)
	if err == nil && owner == 0 && h.opts.Apps.Get(id) == nil && !h.opts.Apps.AppDirExists(id) {
		claimed, err = h.opts.Access.Claim(r.Context(), id, user.ID)
	}
	if err != nil {
		h.fail(w, err)
		return
	}
	if !canDeploy && !claimed {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "the name " + id + " is already taken"})
		return
	}
	// 认领后又失败（参数不对、有部署在进行）时，把名字放回去。
	released := false
	release := func() {
		if claimed && !released {
			released = true
			h.opts.Access.SetOwner(context.WithoutCancel(r.Context()), id, 0)
		}
	}
	req := deploy.Request{}
	switch kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); kind {
	case "application/gzip":
		archive, err := h.saveUpload(w, r)
		if err != nil {
			release()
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
			release()
			return
		}
		if req.Source == deploy.SourceUpload {
			release()
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "upload needs an application/gzip body"})
			return
		}
	}
	req.AppID, req.UserID = id, user.ID
	deployID, err := h.opts.Deploys.Start(r.Context(), req)
	if err != nil {
		release()
		if req.Archive != "" {
			os.Remove(req.Archive)
		}
		h.deployError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]int64{"deploy_id": deployID})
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
func (h *Handler) deployStatus(w http.ResponseWriter, r *http.Request, user *auth.User) {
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
	if ok, err := h.canManage(r.Context(), v.AppID, user); err != nil {
		h.fail(w, err)
		return
	} else if !ok {
		h.deployError(w, deploy.ErrNotFound)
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
