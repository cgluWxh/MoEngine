package lite

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

type resourceTarget struct{ ResourceID, UsageID, Version string }
type frozenReference struct {
	Version string `json:"version,omitempty"`
	ID      string `json:"resourceId"`
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Path    string `json:"path"`
	Usage   string `json:"usageId,omitempty"`
	Cwd     string `json:"cwd,omitempty"`
	Data    string `json:"dataId,omitempty"`
}

func referenceVersion(p project, usage presentation) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join([]string{p.id(), p.Registration, p.Dir, p.File, usage.Resource, usage.Root, usage.dataID}, "\x00"))))
}

// Called under hosts.mu, before admitting the message. Never infer targets from text.
func (h *hosts) freezeReferences(targets []resourceTarget) ([]frozenReference, error) {
	if len(targets) > 32 {
		return nil, errors.New("每条消息最多引用 32 项资源")
	}
	var out []frozenReference
	seen := map[[2]string]bool{}
	for _, target := range targets {
		f, err := h.resourceFact(target.ResourceID)
		if err != nil || !f.Available {
			return nil, errors.New("引用资源不可用，请重新选择")
		}
		ref := frozenReference{Version: target.Version, ID: f.ID, Kind: f.Kind, Name: f.Name, Path: f.Path, Usage: target.UsageID}
		var t presentation
		if target.UsageID != "" {
			t, err = scanResource(h.store.db.QueryRow(resourceSQL+`WHERE r.id=? ORDER BY i.seq DESC LIMIT 1`, target.UsageID))
			if err != nil || t.ResourceID != f.ID || !h.matches(t) || f.Kind != "app" {
				return nil, errors.New("引用来源已失效，请重新选择")
			}
			ref.Data, ref.Cwd = t.dataID, t.Root
		}
		if f.Kind == "app" && referenceVersion(h.projects[f.Name], t) != target.Version {
			return nil, errors.New("应用登记或数据来源已变化，请重新选择")
		}
		key := [2]string{ref.ID, ref.Usage}
		if !seen[key] {
			out = append(out, ref)
			seen[key] = true
		}
	}
	return out, nil
}
func storeReferences(tx *sql.Tx, session, cid string, refs []frozenReference) error {
	for _, ref := range refs {
		raw, err := json.Marshal(ref)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(`INSERT INTO message_resources(session,cid,resource_id,usage,facts) VALUES(?,?,?,?,?)`, session, cid, ref.ID, ref.Usage, string(raw)); err != nil {
			return err
		}
	}
	return nil
}
func referenceBlocks(refs []frozenReference) string {
	var blocks []string
	for _, ref := range refs {
		ref.Version = ""
		raw, _ := json.Marshal(ref)
		blocks = append(blocks, "[Resource: "+strings.Join(strings.Fields(ref.Name), " ")+"]\n> "+string(raw)+"\n> Details: moe describe "+ref.ID)
	}
	return strings.Join(blocks, "\n\n")
}
