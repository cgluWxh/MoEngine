package lite

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
)

const imageViewer = "image-viewer"
const mediaPlayer = "media-player"

var mediaTypes = map[string]string{
	".mp3": "audio/mpeg", ".wav": "audio/wav", ".m4a": "audio/mp4", ".aac": "audio/aac", ".ogg": "audio/ogg", ".oga": "audio/ogg", ".opus": "audio/ogg", ".flac": "audio/flac", ".weba": "audio/webm",
	".mp4": "video/mp4", ".m4v": "video/mp4", ".webm": "video/webm", ".ogv": "video/ogg", ".mov": "video/quicktime",
}

func binaryViewer(handler string) bool {
	return handler == pdfReader || handler == imageViewer || handler == mediaPlayer
}

// Links are resolved by the message session, never by the active tab or a client-supplied root.
func (c *chat) openLink(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Session, Path string
		Probe         bool
	}
	if !decode(w, r, &q) {
		return
	}
	name, ok := strings.CutPrefix(q.Path, "/_moe/localfiles/")
	if !ok || !validID.MatchString(q.Session) {
		http.NotFound(w, r)
		return
	}
	root, err := filepath.EvalSymlinks(c.sessionDir(q.Session))
	if err != nil || !c.hosts.readableRoot(root) {
		http.NotFound(w, r)
		return
	}
	f, err := openLocal(root, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	handler := fileHandler(name)
	if handler == "" && !htmlSource(name) {
		handler = textEditor
	}
	if q.Probe {
		if handler == textEditor || handler == markdownEditor {
			if _, err = readText(f); err != nil {
				handler = ""
			}
		}
		respond(w, map[string]string{"handler": handler})
		return
	}
	if handler == "" {
		http.Error(w, "此文件仅支持下载", 400)
		return
	}
	h := c.hosts
	h.mu.Lock()
	defer h.mu.Unlock()
	t, err := h.presentationWith(root, name, handler)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	h.bindFile(w, q.Session, t)
}

// Caller holds h.mu. A file opened from a member conversation belongs to its
// work even if another one already has the path open. From a draft or external
// history it is only an independent record; viewing is not joining.
func (h *hosts) bindFile(w http.ResponseWriter, session string, t presentation) {
	scope, err := memberScope(h.store.db, session)
	if errors.Is(err, errNotMember) {
		scope, session, err = "", "", nil
	}
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	h.openUse(w, scope, session, t)
}

func (h *hosts) openUse(w http.ResponseWriter, scope, origin string, t presentation) {
	tx, err := h.store.db.Begin()
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	defer tx.Rollback()
	usage, err := h.recordUse(tx, scope, origin, t, false)
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	h.markDirected(usage, t.ID)
	h.revision++
	respond(w, map[string]string{"resource": usage})
}

// Only call after openLocal has admitted this relative path.
func unsupportedViewer(name string, cause error) error {
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".txt", ".csv", ".json", ".xml", ".typ", ".go", ".js", ".ts", ".py", ".css", ".yaml", ".yml":
		return cause
	}
	label := strings.NewReplacer("[", "\\[", "]", "\\]", "\n", " ", "\r", " ", "`", "\\`").Replace(filepath.Base(name))
	path := strings.NewReplacer("(", "%28", ")", "%29").Replace((&url.URL{Path: name}).EscapedPath())
	if len(ext) > 20 || strings.ContainsAny(ext, "\r\n") {
		ext = ""
	}
	if ext == "" {
		ext = "this file"
	}
	return fmt.Errorf("No built-in viewer for %s. Explain this and offer the download first: [%s](/_moe/localfiles/%s) | If viewing the file is the main goal and an existing library makes a simple web viewer easy to build, offer to make one if the user can't open it locally. Wait for their go-ahead.", ext, label, path)
}
