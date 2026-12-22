package claude

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
)

// Match the resume picker's Ctrl+R. Never rewrite existing transcript bytes
// or rename the agent. The JSONL record is authoritative over the sidecar.
func (s Session) Rename(title string) error {
	root, err := os.OpenRoot(filepath.Dir(s.Path))
	if err != nil {
		return err
	}
	defer root.Close()
	name := s.ID + ".jsonl"
	st, err := root.Lstat(name)
	if err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
		return errors.New("原生对话文件不可用")
	}
	f, err := root.OpenFile(name, os.O_RDWR|os.O_APPEND, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	var last [1]byte
	if _, err = f.ReadAt(last[:], st.Size()-1); err != nil {
		return err
	}
	if last[0] != '\n' {
		return errors.New("原生对话文件尚未写完，请稍后重试")
	}
	if err = root.Mkdir(s.ID, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	if dir, e := root.Lstat(s.ID); e != nil || !dir.IsDir() {
		return errors.New("标题目录不可用")
	}
	tmp := filepath.Join(s.ID, ".title-"+rand.Text())
	side, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	data, _ := json.Marshal(map[string]string{"customTitle": title, "by": "user", "at": time.Now().UTC().Format("2006-01-02T15:04:05.000Z")})
	_, err = side.Write(data)
	if err = errors.Join(err, side.Close()); err != nil {
		return err
	}
	row, _ := json.Marshal(map[string]string{"type": "custom-title", "customTitle": title, "sessionId": s.ID})
	if _, err = f.Write(append(row, '\n')); err != nil {
		return err
	}
	if err = root.Rename(tmp, filepath.Join(s.ID, "custom-title.json")); err != nil {
		return errors.New("标题已写入对话，但独立标题文件更新失败")
	}
	return nil
}

func sideTitle(path, id string) string {
	f, err := os.Open(filepath.Join(filepath.Dir(path), id, "custom-title.json"))
	if err != nil {
		return ""
	}
	defer f.Close()
	var side struct{ CustomTitle string }
	if json.NewDecoder(io.LimitReader(f, 64<<10)).Decode(&side) != nil {
		return ""
	}
	return side.CustomTitle
}
