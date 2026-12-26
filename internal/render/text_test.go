package render

import (
	"strings"
	"testing"

	"github.com/thevibeworks/ccx/internal/trace"
)

func TestResultTextIsNeverAGoValue(t *testing.T) {
	block := func(s string) any { return map[string]any{"type": "text", "text": s} }
	for name, tt := range map[string]struct {
		in   any
		want string
	}{
		"text":         {"a", "a"},
		"nothing":      {nil, ""},
		"blocks":       {[]any{block("a"), block("b")}, "a\nb"},
		"an image":     {[]any{block("a"), map[string]any{"type": "image", "source": map[string]any{"data": "xxxx"}}}, "a\n[image]"},
		"shell event":  {map[string]any{"stdout": "o", "stderr": "e", "output": "o\ne", "exit_code": 0}, "o\ne"},
		"stderr only":  {map[string]any{"stdout": "", "stderr": "e", "output": ""}, "e"},
		"other object": {map[string]any{"b": 1, "a": "x"}, "{\n  \"a\": \"x\",\n  \"b\": 1\n}"},
	} {
		if got := ResultText(tt.in); got != tt.want {
			t.Errorf("%s: %q, want %q", name, got, tt.want)
		}
	}
}

// The calls come first; the program that made them follows, and what it
// printed only when that is not one of their outputs.
func TestCallsTextOfAScript(t *testing.T) {
	report := &trace.CallsReport{
		Turn: 1,
		Calls: []trace.CallDetail{
			{Address: "1.1", Index: 1, Name: "Bash", ToolID: "e1", Script: "c1", Input: map[string]any{"cwd": "/w", "command": "ls\npwd"}, Output: "a.go"},
			{Address: "1.1", Index: 2, Name: "Bash", ToolID: "e2", Script: "c2", Input: map[string]any{"command": "id"}, NoResult: true},
		},
		Scripts: []trace.ScriptDetail{{ToolID: "c1", Tool: "exec", Source: "run()", Output: "a.go\n"}, {ToolID: "c2", Tool: "exec", Source: "run2()", Output: "2 files"}},
	}
	want := strings.TrimLeft(`
=== 1.1 [1/2] Bash  e1
command:
ls
pwd
cwd: /w
--- output
a.go
=== 1.1 the script that made the calls above (exec)  c1
run()
=== 1.1 [2/2] Bash  e2
command: id
--- no result in the transcript
=== 1.1 the script that made the calls above (exec)  c2
run2()
--- it printed
2 files
`, "\n")
	if got := CallsText(report); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}
