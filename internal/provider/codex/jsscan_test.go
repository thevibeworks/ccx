package codex

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// cmds renders what a scan found: "tool:command", with ? for a command
// the script computes and a trailing ~ for a call in a branch.
func cmds(scan scriptScan) []string {
	out := []string{}
	for _, call := range scan.Calls {
		text := "?"
		switch args := call.Args.(type) {
		case string:
			text = args
		case map[string]any:
			if s, ok := args["cmd"].(string); ok {
				text = s
			} else if n, ok := args["session_id"].(float64); ok {
				text = fmt.Sprint(n)
			}
		}
		if call.Maybe {
			text += "~"
		}
		out = append(out, call.Tool+":"+text)
	}
	return out
}

func TestScanScript(t *testing.T) {
	tests := []struct {
		name, src string
		want      []string
		opaque    bool
	}{
		{
			name: "every quote inside a template",
			src:  "const r = await tools.exec_command({cmd: `rg -n \"it's|a\\`b\" src | sed 's/\"/'\"'\"'/g'`, workdir: \"/w\"}); text(r.output)",
			want: []string{"exec_command:rg -n \"it's|a`b\" src | sed 's/\"/'\"'\"'/g'"},
		},
		{
			name: "escapes in quoted strings",
			src:  `tools.exec_command({"cmd":"printf 'a\tb\n' \"$HOME\" \\d \u0041 \x42 \u{1F600}"})`,
			want: []string{"exec_command:printf 'a\tb\n' \"$HOME\" \\d A B \U0001F600"},
		},
		{
			name: "String.raw keeps its backslashes",
			src:  "tools.exec_command({cmd: String.raw`grep '\\d\\n' x`})",
			want: []string{`exec_command:grep '\d\n' x`},
		},
		{
			name: "a constant, a concatenation and an interpolation",
			src:  "const dir = '/w/a';\nconst cmd = `cd ${dir} && ` + \"ls\"\nawait tools.exec_command({cmd})",
			want: []string{"exec_command:cd /w/a && ls"},
		},
		{
			name: "several calls in one script",
			src: "const [a, b] = await Promise.all([\n tools.exec_command({cmd:\"one\"}),\n tools.exec_command({cmd:'two'})\n]);\n" +
				"await tools.write_stdin({session_id: 41, chars: ''})",
			want: []string{"exec_command:one", "exec_command:two", "write_stdin:41"},
		},
		{
			name: "a list mapped to calls",
			src:  "const base = {workdir:'/w'};\nconst cs = ['a', 'b'];\nawait Promise.all(cs.map(async (cmd, i) => { return tools.exec_command({...base, cmd}) }))",
			want: []string{"exec_command:a", "exec_command:b"},
		},
		{
			name: "pairs in a for loop without braces",
			src:  "for (const [name, cmd] of [['x','ls x'],['y','ls y']]) text(await tools.exec_command({cmd: `${cmd} # ${name}`}))\ntext('done')",
			want: []string{"exec_command:ls x # x", "exec_command:ls y # y"},
		},
		{
			name: "entries of an object, in the order written",
			src:  "await Promise.all(Object.entries({z:'1', a:'2'}).map(([k, cmd]) => tools.exec_command({cmd})))",
			want: []string{"exec_command:1", "exec_command:2"},
		},
		{
			name: "a local helper with a default",
			src:  "const run = async (cmd, dir = '/w') => { const r = await tools.exec_command({cmd: `cd ${dir}; ${cmd}`}); text(r.output) };\nawait run('ls'); await run('pwd', '/x')",
			want: []string{"exec_command:cd /w; ls", "exec_command:cd /x; pwd"},
		},
		{
			name: "a patch in a constant",
			src:  "const patch = \"*** Begin Patch\\n*** Update File: a.go\\n*** End Patch\";\ntext(await tools.apply_patch(patch));",
			want: []string{"apply_patch:*** Begin Patch\n*** Update File: a.go\n*** End Patch"},
		},
		{
			name: "a computed command is unknown, not guessed",
			src:  "const r = await tools.exec_command({cmd: 'ls'});\nconst f = r.output.split('\\n')[0];\nawait tools.exec_command({cmd: `cat ${f}`})",
			want: []string{"exec_command:ls", "exec_command:?"},
		},
		{
			name: "a variable assigned in a branch is unknown",
			src:  "let cmd = 'a'; if (Math.random() > 0.5) { cmd = 'b' }\nawait tools.exec_command({cmd})",
			want: []string{"exec_command:?"},
		},
		{
			name: "a counting loop has no known index",
			src:  "for (let i = 0; i < 3; i++) await tools.exec_command({cmd: `echo ${i}`})",
			want: []string{"exec_command:?"},
		},
		{
			name: "a call in a branch may not have run",
			src:  "const r = await tools.exec_command({cmd:'a'});\nif (r.exit_code) await tools.exec_command({cmd:'b'});\nr.session_id && await tools.write_stdin({session_id: 7});\nawait tools.exec_command({cmd:'c'})",
			want: []string{"exec_command:a", "exec_command:b~", "write_stdin:7~", "exec_command:c"},
		},
		{
			name: "calls in strings, comments and patterns are not calls",
			src:  "// tools.exec_command({cmd:'no'})\n/* tools.apply_patch('no') */\ntext(\"tools.exec_command({cmd:'no'})\".match(/tools\\.exec_command\\(\"/))",
			want: []string{},
		},
		{
			name: "a callback's parameter hides the constant of its name",
			src:  "const cmd = 'outer'; other.then(cmd => tools.exec_command({cmd}))",
			want: []string{"exec_command:?"},
		},
		{name: "tools handed on", src: "const t = tools; await t.exec_command({cmd:'x'})", want: []string{}, opaque: true},
		{name: "eval of a text it does not know", src: "await eval(load('run'))('ls')", want: []string{}, opaque: true},
		{name: "cut off in the middle", src: "await tools.exec_command({cmd:`ls -la", want: []string{"exec_command:ls -la"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scan := scanScript(tt.src, map[string]any{})
			if got := cmds(scan); !reflect.DeepEqual(got, tt.want) || scan.Opaque != tt.opaque {
				t.Errorf("got %q opaque=%v\nwant %q opaque=%v", got, scan.Opaque, tt.want, tt.opaque)
			}
		})
	}
}

// A session keeps helpers with store() and runs them with eval(load()).
func TestScanScriptStoredHelpers(t *testing.T) {
	stored := map[string]any{}
	scan := scanScript("store('d', '/w');store('run', `async (cmd, ...more) => { const r = await tools.exec_command({cmd, workdir: load('d')}); text(r.output) }`)\n"+
		"store('all', `async (list) => { for (const c of list) await (${load('run')})(c) }`)", stored)
	if len(scan.Calls) != 0 || scan.Opaque {
		t.Fatalf("storing a helper runs nothing: %+v", scan)
	}
	scan = scanScript("await eval(load('run'))(`ls ${load('d')}`); const all = eval(load(\"all\")); await all(['a','b'])", stored)
	if got, want := cmds(scan), []string{"exec_command:ls /w", "exec_command:a", "exec_command:b"}; !reflect.DeepEqual(got, want) || scan.Opaque {
		t.Fatalf("got %q opaque=%v, want %q", got, scan.Opaque, want)
	}
	if dir := scan.Calls[0].Args.(map[string]any)["workdir"]; dir != "/w" {
		t.Fatalf("workdir = %v, want the stored /w", dir)
	}
}

func TestScanScriptEndsOnBadInput(t *testing.T) {
	for _, src := range []string{"", "`${`${", "({[(", ")]}", "/", "'\\", "\\u", "const", "for (", "tools", "tools.", "tools[", "x => x => ", "a.map(", strings.Repeat("(", 5000),
		"const f = () => f(); f()", "for (const x of", "async", "if", "store(", "eval(", "`\\u{", "...", "{...", "function", "function f("} {
		scanScript(src, map[string]any{})
	}
}
