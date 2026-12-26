package parser

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestShapeKeepsShortSessionsWhole(t *testing.T) {
	var b ShapeBuilder
	b.Ask()
	b.Did(Said)
	b.Did(Looked)
	b.Ask()
	b.Did(Ran)
	b.Did(Changed)
	if got := b.Shape(); got != "u03u69" {
		t.Errorf("shape = %q, want one cell per act", got)
	}
}

func TestShapeWithoutWorkIsEmpty(t *testing.T) {
	var b ShapeBuilder
	if b.Shape() != "" {
		t.Error("nothing recorded must draw nothing")
	}
	b.Ask()
	if b.Shape() != "" {
		t.Error("a prompt nobody answered has no shape")
	}
}

func TestShapeFoldsLongSessions(t *testing.T) {
	for _, asks := range []int{1, 2, 7, 13, 14, 40, 500} {
		for _, per := range []int{1, 3, 60, 900} {
			var b ShapeBuilder
			for range asks {
				b.Ask()
				for i := range per {
					b.Did(Weight(1 + i%4))
				}
			}
			got := b.Shape()
			if len(got) == 0 || len(got) > ShapeCells {
				t.Errorf("%d asks of %d acts: %d cells", asks, per, len(got))
			}
			if asks <= ShapeCells/3 && strings.Count(got, "u") != asks {
				t.Errorf("%d asks of %d acts: %d ask cells in %q", asks, per, strings.Count(got, "u"), got)
			}
			if got[0] != 'u' {
				t.Errorf("a session starts with its prompt, got %q", got)
			}
		}
	}
}

func TestShapeCellIsTheMeanOfItsActs(t *testing.T) {
	var b ShapeBuilder
	b.Ask()
	for range 200 {
		b.Did(Looked)
	}
	for range 200 {
		b.Did(Changed)
	}
	got := b.Shape()
	if !strings.HasPrefix(got, "u3333") || !strings.HasSuffix(got, "9999") {
		t.Errorf("reading then editing must read low then high, got %q", got)
	}
}

func TestShellWeight(t *testing.T) {
	for cmd, want := range map[string]Weight{
		"ls -la && git status | head":                         Looked,
		"grep -rn 'a > b' src 2>/dev/null | wc -l":            Looked,
		"git -C repo log --oneline -3; cat x.go":              Looked,
		"FOO=1 BAR='a b' cat x":                               Looked,
		"go test ./... 2>&1 | tail -5":                        Ran,
		"cd web && npm run build":                             Ran,
		"python3 - <<'E'\nopen('x','w').write('rm y > z')\nE": Ran,
		"node x.js > /tmp/out.txt":                            Ran,
		"cat > app/x.ts <<'EOF'\nls\nEOF":                     Changed,
		"echo hi >> notes.md":                                 Changed,
		"sed -i 's/a/b/' x.go":                                Changed,
		"ls && rm -rf dist":                                   Changed,
		"git add -A && git commit -m x":                       Changed,
		"/usr/bin/git push":                                   Changed,
		"":                                                    Looked,
	} {
		if got := ShellWeight(cmd); got != want {
			t.Errorf("%q weighs %d, want %d", cmd, got, want)
		}
	}
}

func TestQuickParseShape(t *testing.T) {
	lines := []string{
		`{"type":"user","uuid":"u1","timestamp":"2026-01-01T10:00:00Z","message":{"content":"Fix it"}}`,
		`{"type":"assistant","uuid":"a1","timestamp":"2026-01-01T10:00:01Z","message":{"id":"r1","content":[{"type":"thinking","thinking":"hm"}]}}`,
		`{"type":"assistant","uuid":"a2","timestamp":"2026-01-01T10:00:02Z","message":{"id":"r1","content":[{"type":"text","text":"Looking."},{"type":"tool_use","id":"t1","name":"Read","input":{}}]}}`,
		`{"type":"user","uuid":"u2","timestamp":"2026-01-01T10:00:03Z","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"x"}]}}`,
		`{"type":"assistant","uuid":"a3","timestamp":"2026-01-01T10:00:04Z","message":{"id":"r2","content":[{"type":"tool_use","id":"t2","name":"Edit","input":{}},{"type":"tool_use","id":"t3","name":"Bash","input":{}}]}}`,
		`{"type":"user","uuid":"u3","isMeta":true,"timestamp":"2026-01-01T10:00:05Z","message":{"content":"harness"}}`,
		`{"type":"user","uuid":"u4","timestamp":"2026-01-01T10:00:06Z","message":{"content":"Thanks"}}`,
		`{"type":"assistant","uuid":"a4","timestamp":"2026-01-01T10:00:07Z","message":{"id":"r3","content":[{"type":"text","text":"Done."}]}}`,
	}
	path := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, meta := quickParseSession(path); meta.Shape != "u0396u0" {
		t.Errorf("shape = %q, want u0396u0", meta.Shape)
	}
}

// The same cases as cctrace's tests/shape.test.ts.
func TestScriptWeight(t *testing.T) {
	for src, want := range map[string]Weight{
		"await tools.apply_patch(`*** Begin Patch`)":                                                                 Changed,
		"const r = await tools.exec_command({cmd: \"ls -la\\nrg foo src\"}); text(r)":                                Looked,
		"await Promise.all([tools.exec_command({cmd:'cat a'}), tools.exec_command({cmd:`make test`, workdir:'x'})])": Ran,
		"await tools.exec_command({\"cmd\":\"sed -i \\\"s/a/b/\\\" x.go\"})":                                         Changed,
		"for (const f of files) await tools.exec_command({cmd: \"cat \" + f})":                                       Looked,
		"await tools.exec_command({cmd: build})":                                                                     Ran,
		"await tools.exec_command({cmd:\"ls\"}); await tools.exec_command(opts)":                                     Ran,
		"await tools.write_stdin({session_id: 3})":                                                                   Looked,
		"text(\"hi\")": Ran,
	} {
		if got := ScriptWeight(src); got != want {
			t.Errorf("ScriptWeight(%q) = %d, want %d", src, got, want)
		}
		if got := ToolWeight("exec", map[string]any{"input": src}); got != want {
			t.Errorf("ToolWeight(exec, %q) = %d, want %d", src, got, want)
		}
	}
}
