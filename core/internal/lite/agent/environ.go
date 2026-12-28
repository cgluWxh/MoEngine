package agent

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Environ lets the agent's commands reach this conversation through $MOE_CLI.
// It drops markers that make an agent believe it runs inside another one.
func Environ(base []string, s Session, p Prompt) ([]string, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	env := slices.DeleteFunc(base, func(v string) bool {
		for _, k := range []string{"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_SSE_PORT", "CLAUDE_AGENT_SDK"} {
			if strings.HasPrefix(v, k) {
				return true
			}
		}
		return false
	})
	return append(env, "MOE_CHAT_SESSION="+s.ID, "MOE_CHAT_PAGE="+p.Page, "MOE_CHAT_TURN="+p.CID, "MOE_CLI="+filepath.ToSlash(exe)), nil
}
