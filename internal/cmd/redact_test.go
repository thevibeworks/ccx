package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/pflag"
	"github.com/spf13/viper"
)

// Made up, and put together from parts so that no scanner takes this
// file for a leak.
const (
	fakeBody = "q7Zt2LmX9vRb4KcWn8Hd3Js5TfYg6PuE1oAi"
	fakeKey  = "gh" + "p_" + fakeBody
)

// ccx runs the command line the way main does, against a store of its own.
func ccx(t *testing.T, args ...string) string {
	t.Helper()
	cmd, _, err := rootCmd.Find(args)
	if err != nil {
		t.Fatal(err)
	}
	reset := func() {
		cmd.Flags().VisitAll(func(f *pflag.Flag) {
			_ = f.Value.Set(f.DefValue)
			f.Changed = false
		})
	}
	reset()
	defer reset()
	rootCmd.SetArgs(args)
	out, err := os.Create(filepath.Join(t.TempDir(), "stdout")) // more than a pipe holds
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = out
	err = rootCmd.Execute()
	os.Stdout = stdout
	out.Close()
	if err != nil {
		t.Errorf("ccx %s: %v", strings.Join(args, " "), err)
	}
	text, err := os.ReadFile(out.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

// testStore points ccx at homes of its own and returns a Claude project
// directory in them.
func testStore(t *testing.T) (project string) {
	t.Helper()
	dir := t.TempDir()
	for name, value := range map[string]string{"HOME": dir, "XDG_DATA_HOME": dir + "/data", "XDG_CONFIG_HOME": dir + "/config",
		"CLAUDE_CODE_HOME": dir + "/claude", "CODEX_HOME": dir + "/codex", "GROK_HOME": dir + "/grok"} {
		t.Setenv(name, value)
	}
	viper.Reset()
	t.Cleanup(viper.Reset)
	project = filepath.Join(dir, "claude", "projects", "-work-app")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	return project
}

// secretStore holds a session with the key at every distance from the
// start of the text, so that wherever an output cuts, it cuts through one.
func secretStore(t *testing.T) (id string) {
	t.Helper()
	project := testStore(t)
	id = "feedc0de-0000-4000-8000-000000000001"
	var lines []string
	at := time.Now().Add(-time.Hour)
	add := func(kind, uuid string, content any) {
		at = at.Add(time.Second)
		message := map[string]any{"role": kind, "content": content}
		if kind == "assistant" {
			message["id"], message["model"] = "r"+uuid, "claude-opus-5"
		}
		line, err := json.Marshal(map[string]any{"type": kind, "uuid": uuid, "sessionId": id, "cwd": "/work/app",
			"timestamp": at.UTC().Format(time.RFC3339Nano), "message": message})
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, string(line))
	}
	for i := range 90 {
		pad := strings.Repeat("ab cd ", i*3)[:i*17]
		add("user", fmt.Sprintf("u%d", i), "needle "+pad+" "+fakeKey+" end")
		add("assistant", fmt.Sprintf("a%d", i), []any{
			map[string]any{"type": "text", "text": "needle " + pad + " " + fakeKey + " end"},
			map[string]any{"type": "thinking", "thinking": "needle " + pad + " " + fakeKey},
			map[string]any{"type": "tool_use", "id": fmt.Sprintf("t%d", i), "name": "Bash", "input": map[string]any{
				"command": "echo " + pad + " " + fakeKey + " > out.txt", "env": map[string]any{"API_KEY": fakeBody}}},
		})
		add("user", fmt.Sprintf("r%d", i), []any{map[string]any{"type": "tool_result", "tool_use_id": fmt.Sprintf("t%d", i),
			"is_error": i%2 == 0, "content": pad + "\n" + fakeKey + "\n" + strings.Repeat("x", 9000)}})
	}
	if err := os.WriteFile(filepath.Join(project, id+".jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return id
}

// secretScript is a Codex session in the same store: one script with the key
// in its source, in what it printed and in the record of what it ran.
func secretScript(t *testing.T) (id string) {
	t.Helper()
	id = "feedc0de-0000-7000-8000-000000000009"
	at := time.Now().Add(-time.Hour).UTC()
	dir := filepath.Join(os.Getenv("CODEX_HOME"), "sessions", at.Format("2006/01/02"))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var lines []string
	add := func(kind string, payload map[string]any) {
		at = at.Add(time.Second)
		line, err := json.Marshal(map[string]any{"timestamp": at.Format(time.RFC3339Nano), "type": kind, "payload": payload})
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, string(line))
	}
	script := func(call, source string) {
		add("response_item", map[string]any{"type": "custom_tool_call", "call_id": call, "name": "exec", "input": source})
		add("response_item", map[string]any{"type": "custom_tool_call_output", "call_id": call,
			"output": "Script completed\nWall time 0.1 seconds\nOutput:\n" + fakeKey + "\n"})
	}
	add("session_meta", map[string]any{"id": id, "timestamp": at.Format(time.RFC3339Nano), "cwd": "/work/app", "cli_version": "0.147.0"})
	add("event_msg", map[string]any{"type": "user_message", "message": "use " + fakeKey})
	script("c1", `text(await tools.exec_command({cmd: "curl -H '`+fakeKey+`' x"}))`)
	script("c2", "const k = `"+fakeKey+"`; text(await tools.exec_command({cmd: k}))")
	add("event_msg", map[string]any{"type": "agent_message", "message": "done with " + fakeKey})
	if err := os.WriteFile(filepath.Join(dir, "rollout-"+at.Format("2006-01-02T15-04-05")+"-"+id+".jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestDerivedOutputCarriesNoCredentials(t *testing.T) {
	id := secretStore(t)
	codex := secretScript(t)
	outputs := [][]string{
		{"trace", id, "--all"},
		{"trace", id, "--all", "--json"},
		{"trace", id, "--all", "--json", "--width", "0"},
		{"trace", id, "--all", "--turn", "11"},
		{"trace", id, "--all", "--full"},
		{"trace", id, "--all", "--turn", "11", "--tools"},
		{"trace", id, "--all", "--turn", "11", "--tools", "--json"},
		{"trace", codex, "--all"},
		{"trace", codex, "--all", "--full"},
		{"trace", codex, "--all", "--turn", "1", "--tools"},
		{"trace", codex, "--all", "--turn", "1", "--tools", "--json"},
		{"export", codex, "--all", "-f", "md", "-o", "-"},
		{"export", codex, "--all", "-f", "html", "-o", "-"},
		{"log", "--all", "--since", sinceYesterday(), "--json"},
		{"log", "--all", "--since", sinceYesterday(), "--json", "--raw"},
		{"log", "--all", "--since", sinceYesterday()},
		{"insight", "--all", "--since", sinceYesterday(), "--json", "--records"},
		{"insight", "--all", "--since", sinceYesterday(), "-o", "-"},
		{"search", "--hits", "needle", "-n", "0"},
		{"search", "--hits", "--raw", "--json", "needle", "-n", "0"},
		{"search", "--hits", "end", "--json", "-n", "0"},
		{"search", "--content", "--json", "needle"},
		{"sessions", "--all", "--json"},
		{"sessions", "--all"},
	}
	for _, format := range []string{"html", "md", "org", "exec"} {
		outputs = append(outputs, []string{"export", id, "--all", "-f", format, "-o", "-", "--include-thinking", "--include-agents"})
	}
	for _, shape := range []string{"brief", "trace", "exchange", "human"} {
		outputs = append(outputs, []string{"export", id, "--all", "-f", "md", "-o", "-", "--shape", shape})
	}
	for _, args := range outputs {
		name := strings.Join(args, " ")
		if args[len(args)-1] == "-" && args[0] == "insight" {
			file := filepath.Join(t.TempDir(), "report.html")
			args[len(args)-1] = file
			ccx(t, args...)
			page, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			checkRedacted(t, name, string(page))
			continue
		}
		checkRedacted(t, name, ccx(t, args...))
		if whole := ccx(t, append(args, "--no-redact")...); !strings.Contains(whole, fakeBody[len(fakeBody)-6:]) || strings.Contains(whole, "[redacted:") {
			t.Errorf("%s --no-redact does not show the text as it is", name)
		}
	}
	if doc := ccx(t, "export", id, "--all", "-f", "md", "-o", "-"); !strings.Contains(doc, "Redacted in this document: ") {
		t.Error("the export does not say that something is missing from it")
	}
}

func checkRedacted(t *testing.T, name, out string) {
	t.Helper()
	if !strings.Contains(out, "[redacted:") {
		t.Errorf("%s: nothing was redacted", name)
	}
	for i := 0; i+6 <= len(fakeBody); i++ {
		if at := strings.Index(out, fakeBody[i:i+6]); at >= 0 {
			t.Errorf("%s: a piece of the key is in the output: %q", name, out[max(0, at-60):min(len(out), at+40)])
			return
		}
	}
}
