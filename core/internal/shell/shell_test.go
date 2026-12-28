package shell

import "testing"

func TestText(t *testing.T) {
	in := `Open: "$MOE_CLI" show '/it'\''s.html' | "$MOE_CLI" sdk | grep -n -A 20 'function kv('`
	want := `Open: & $env:MOE_CLI show '/it''s.html' | & $env:MOE_CLI sdk | Select-String -SimpleMatch -Context 0,20 'function kv('`
	if Bash.text(in) != in || PowerShell.text(in) != want || Legacy.text(in) != want {
		t.Fatal(PowerShell.text(in))
	}
	in = "```bash\n\"$MOE_CLI\" js REF - <<'EOF'\na()\n\nb('$x')\nEOF\n```"
	want = "```powershell\n@'\na()\n\nb('$x')\n'@ | & $env:MOE_CLI js REF -\n```"
	if got := PowerShell.text(in); got != want {
		t.Fatal(got)
	}
}

func TestLostQuotes(t *testing.T) {
	const exe = `"C:\Program Files\moe.exe" `
	for line, want := range map[string]bool{
		// As Windows PowerShell passes '{"page":5}' and the like.
		`show a.pdf --state {"page":5}`:              true,
		`show a.pdf --state "{"find": "two words"}"`: true,
		`js REF show("total")`:                       true,
		`show a.html --describe "They said "yes" x"`: true,
		`kv set text "word"`:                         true,
		// Escaped by hand there, or by PowerShell 7.3 and Go.
		`show a.pdf --state "{\"page\":5}"`:           false,
		`show a.pdf --state {\"page\":5}`:             false,
		`js REF "show(\"a b\"); x()"`:                 false,
		`show "my file.html" --describe ""`:           false,
		`show "C:\my dir\\" --describe "plain words"`: false,
		`guide lite`: false,
		``:           false,
	} {
		for _, prefix := range []string{exe, `C:/bin/moe.exe `} {
			if got := lostQuotes(prefix + line); got != want {
				t.Errorf("%s: %v", line, got)
			}
		}
	}
}

func TestReplaced(t *testing.T) {
	for s, want := range map[string]bool{`x = "??"`: true, `x = "你好" ?? y`: false, `a ? b : c`: false} {
		if replaced(s) != want {
			t.Error(s)
		}
	}
}
