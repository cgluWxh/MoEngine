package supervisor

import "testing"

func TestNormalizeCommand(t *testing.T) {
	dir := "/srv/moe/apps/notekit/current"
	for in, want := range map[string]string{
		"../../../.venv/bin/python -m backend":     "/srv/moe/.venv/bin/python -m backend",
		"  ../../../.venv/bin/python":              "/srv/moe/.venv/bin/python",
		"./run.sh --port $PORT":                    "./run.sh --port $PORT", // 没有 ".."：不动
		"python -m backend":                        "python -m backend",
		"/usr/bin/python ../x":                     "/usr/bin/python ../x",
		"cd frontend && ../../../.venv/bin/python": "cd frontend && ../../../.venv/bin/python", // 第一个词不是路径：不动
		"\"../a b/python\" x":                      "\"../a b/python\" x",                      // 带引号：不动
		"../../../bin/$TOOL":                       "../../../bin/$TOOL",
		"":                                         "",
	} {
		if got := NormalizeCommand(dir, in); got != want {
			t.Errorf("NormalizeCommand(%q) = %q, want %q", in, got, want)
		}
	}
}
