package codex

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

// found renders a scan: "tool:command", ? for an argument that is not
// known, and a trailing ~ for a call that ran any number of times.
func found(scan scriptScan) []string {
	out := []string{}
	for _, call := range scan.Calls {
		text := "?"
		if call.Known {
			switch args := call.Args.(type) {
			case string:
				text = args
			case map[string]any:
				if text = fmt.Sprint(args["cmd"]); args["cmd"] == nil {
					text = fmt.Sprint(args["session_id"])
				}
			}
		}
		if call.Loose {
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
		{name: "another field before the command", src: "const r = await tools.exec_command({workdir: \"/w\", timeout_ms: 1000, 'tty': true, cmd: 'ls'}); text(r.output)", want: []string{"exec_command:ls"}},
		{
			name: "every quote inside a template",
			src:  "await tools.exec_command({cmd: `rg -n \"it's|a\\`b\" src | sed 's/\"/'\"'\"'/g'`, workdir: \"/w\",})",
			want: []string{"exec_command:rg -n \"it's|a`b\" src | sed 's/\"/'\"'\"'/g'"},
		},
		{name: "escapes", src: `tools.exec_command({"cmd":"printf 'a\tb\n' \"$HOME\" \\d \
x"})`, want: []string{"exec_command:printf 'a\tb\n' \"$HOME\" \\d x"}},
		{
			name: "several calls in one script",
			src: "const [a, b] = await Promise.all([\n tools.exec_command({cmd:\"one\"}),\n tools.exec_command({cmd:'two'})\n]);\n" +
				"await tools.write_stdin({session_id: 41, chars: ''}); await tools.clock__curr_time()",
			want: []string{"exec_command:one", "exec_command:two", "write_stdin:41", "clock__curr_time:?"},
		},
		{name: "a patch as text", src: "text(await tools.apply_patch(\"*** Begin Patch\\n*** End Patch\"));", want: []string{"apply_patch:*** Begin Patch\n*** End Patch"}},
		{
			name: "calls in strings, comments and patterns are not calls",
			src:  "// tools.exec_command({cmd:'no'})\n/* tools.apply_patch('no') */\ntext(\"tools.exec_command({cmd:'no'})\".match(/tools\\.exec_command\\(\"/))",
			want: []string{},
		},
		{name: "a call inside a template", src: "text(`a ${(await tools.exec_command({cmd:'x'})).output} {`); tools.exec_command({cmd:'y'})", want: []string{"exec_command:x", "exec_command:y"}},
		{name: "a division is not a pattern", src: "text(a / 2); await tools.exec_command({cmd:'x'}); text(b / 2)", want: []string{"exec_command:x"}},

		// What a program computes is unknown, whatever it would come to.
		{name: "a constant", src: "const cmd = 'ls'; await tools.exec_command({cmd})", want: []string{"exec_command:?"}},
		{name: "a patch in a constant", src: "const p = '*** Begin Patch'; await tools.apply_patch(p)", want: []string{"apply_patch:?"}},
		{name: "one computed field", src: "await tools.exec_command({cmd: 'ls', workdir: dir})", want: []string{"exec_command:?"}},
		{name: "a spread", src: "await tools.exec_command({cmd: 'ls', ...base})", want: []string{"exec_command:?"}},
		{name: "an interpolation", src: "await tools.exec_command({cmd: `cat ${f}`}); tools.exec_command({cmd:'b'})", want: []string{"exec_command:?", "exec_command:b"}},
		{name: "a concatenation", src: "await tools.exec_command({cmd: 'cat ' + f}); tools.apply_patch('a' + b)", want: []string{"exec_command:?", "apply_patch:?"}},
		{name: "a rare escape", src: `await tools.exec_command({cmd: "\u0041"})`, want: []string{"exec_command:?"}},
		{name: "String.raw", src: "await tools.exec_command({cmd: String.raw`a`})", want: []string{"exec_command:?"}},

		// How often one of these ran is unknown.
		{name: "a list mapped to calls", src: "await Promise.all(['a','b'].map(cmd => tools.exec_command({cmd}))); await tools.exec_command({cmd:'c'})", want: []string{"exec_command:?~", "exec_command:c"}},
		{name: "a loop", src: "for (let i = 0; i < 3; i++) await tools.exec_command({cmd:'a'});\nfor (const c of cs) { tools.exec_command({cmd:c}) }\nawait tools.exec_command({cmd:'b'})", want: []string{"exec_command:a~", "exec_command:?~", "exec_command:b"}},
		{name: "a helper", src: "const run = async (cmd) => { const r = await tools.exec_command({cmd}); text(r.output) };\nawait run('ls'); await run('pwd')", want: []string{"exec_command:?~"}},
		{
			name: "branches",
			src:  "if (r.exit_code)\n  await tools.exec_command({cmd:'b'});\nr.session_id && await tools.write_stdin({session_id: 7});\nx ? tools.exec_command({cmd:'c'}) : tools.exec_command({cmd:'d'});\nawait tools.exec_command({cmd:a?.b}); tools.exec_command({cmd:'e'})",
			want: []string{"exec_command:b~", "write_stdin:7~", "exec_command:c~", "exec_command:d~", "exec_command:?", "exec_command:e"},
		},

		// Calls may be missing altogether.
		{name: "tools handed on", src: "const t = tools; await t.exec_command({cmd:'x'})", want: []string{}, opaque: true},
		{name: "eval", src: "await eval(load('run'))('ls')", want: []string{}, opaque: true},
		{name: "cut off in the middle", src: "await tools.exec_command({cmd:`ls -la", want: []string{"exec_command:?"}, opaque: true},
		{name: "a quote the reader took for an opening one", src: "text(s.match(/[/\"]/)); await tools.exec_command({cmd:`x`})", want: []string{}, opaque: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scan := scanScript(tt.src, map[string]bool{})
			if got := found(scan); !reflect.DeepEqual(got, tt.want) || scan.Opaque != tt.opaque {
				t.Errorf("got %q opaque=%v\nwant %q opaque=%v", got, scan.Opaque, tt.want, tt.opaque)
			}
		})
	}
}

// A transcript is not trusted input: whatever is in it, reading a script
// ends, and in time that grows with its length.
func TestScanScriptEndsOnHostileInput(t *testing.T) {
	for _, src := range []string{"", "`${`${", "({[(", ")]}", "/", "/*", "'\\", "\\u", "for (", "tools", "tools.", "tools.a", "tools.a(", "tools.a({", "tools.a({b", "tools.a({b:", "tools.a({b:'", "tools.a({b:1", "tools.a('x'", "eval(", "${", "}`"} {
		scanScript(src, map[string]bool{})
	}
	start := time.Now()
	for _, unit := range []string{"(", "{", "`${", "}", "tools.a(", "tools.a({b:", "tools.a({b:{", "tools.a({b:1,", "'", "\"", "`", "/", "/[", "/*", "//", "\\", "=>", "a?", "'\\", "x", " ", "\n"} {
		for _, closing := range []string{"", "'", "`"} {
			scanScript(strings.Repeat(unit, maxScriptBytes/16/len(unit))+closing, map[string]bool{})
		}
	}
	if !scanScript(strings.Repeat(" ", maxScriptBytes+1), map[string]bool{}).Opaque {
		t.Error("a script too long to read must be unknown, not empty")
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("66 scripts of 256 KB took %v", took)
	}
}

// A helper kept with store() and run with eval(load()) is judged by its text.
func TestScanScriptStoredHelpers(t *testing.T) {
	const poll = "store('po', `async () => text(await tools.write_stdin({session_id: 4}))`)"
	for _, tt := range []struct {
		name    string
		scripts []string
		opaque  bool
	}{
		{"it only polls", []string{poll, "await eval(load('po'))()"}, false},
		{"in one script", []string{poll + "; await eval(load(\"po\"))()"}, false},
		{"it runs commands", []string{"store('run', `c => tools.exec_command({cmd: c})`)", "await eval(load('run'))('ls')"}, true},
		{"it patches", []string{"store('p', 'p => tools.apply_patch(p)')", "eval(load('p'))(x)"}, true},
		{"it is handed the tools", []string{poll, "eval(load('po'))(tools)"}, true},
		{"it runs text itself", []string{"store('e', 's => eval(s)')", "eval(load('e'))('x')"}, true},
		{"never stored here", []string{"eval(load('po'))()"}, true},
		{"not a literal", []string{poll, "store('po', helper)", "eval(load('po'))()"}, true},
		{"replaced", []string{poll, "store('po', 'c => tools.exec_command({cmd: c})')", "eval(load('po'))()"}, true},
		{"perhaps replaced", []string{"store('po', 'c => tools.exec_command({cmd: c})')", "if (x) " + poll, "eval(load('po'))()"}, true},
		{"any name replaced", []string{poll, "store(name, text)", "eval(load('po'))()"}, true},
		{"another text", []string{poll, "eval(load('po') + more)()"}, true},
	} {
		harmless := map[string]bool{}
		var last scriptScan
		for _, src := range tt.scripts {
			last = scanScript(src, harmless)
		}
		if last.Opaque != tt.opaque {
			t.Errorf("%s: opaque = %v, want %v", tt.name, last.Opaque, tt.opaque)
		}
	}
}
