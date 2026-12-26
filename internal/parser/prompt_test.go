package parser

import (
	"reflect"
	"strings"
	"testing"
)

func TestSplitPrompt(t *testing.T) {
	const (
		typed, pasted, reminder = PromptTyped, PromptPasted, PromptReminder
	)
	for _, c := range []struct {
		name, text string
		parts      []PromptPart
		human      string
	}{
		{"plain", "Fix the login\nplease", []PromptPart{{typed, "Fix the login\nplease"}}, "Fix the login\nplease"},
		{"closing tag with the id", "Look:\n<pasted_content id=\"178d\">\nLet's go\ntwo\n</pasted_content id=\"178d\">\nthanks",
			[]PromptPart{{typed, "Look:"}, {pasted, "Let's go\ntwo"}, {typed, "thanks"}}, "Look:\nLet's go\ntwo\nthanks"},
		{"bare closing tag", "<pasted_content id=\"b7e4\">\nLet's go\n</pasted_content>", []PromptPart{{pasted, "Let's go"}}, "Let's go"},
		{"no attributes", "<pasted_content>\nLet's go\n</pasted_content>", []PromptPart{{pasted, "Let's go"}}, "Let's go"},
		{"an id that does not match", "<pasted_content id=\"1\">\na\n</pasted_content id=\"2\">\nb", []PromptPart{{pasted, "a"}, {typed, "b"}}, "a\nb"},
		{"never closed", "Look:\n<pasted_content id=\"178d\">\nLet's go", []PromptPart{{typed, "Look:"}, {pasted, "Let's go"}}, "Look:\nLet's go"},
		{"text on the line of the tag", "<pasted_content id=\"178d\"> Let's go", []PromptPart{{pasted, "Let's go"}}, "Let's go"},
		{"an indented first line", "\n  \n    a  1\n    b  2\n", []PromptPart{{typed, "    a  1\n    b  2"}}, "    a  1\n    b  2"},
		{"an indented first line in a paste", "<pasted_content id=\"1\">\n    a  1\n    b  2\n</pasted_content id=\"1\">", []PromptPart{{pasted, "    a  1\n    b  2"}}, "    a  1\n    b  2"},
		{"two pastes", "<pasted_content id=\"1\">\na\n</pasted_content id=\"1\">\n<pasted_content id=\"2\">\nb\n</pasted_content id=\"2\">",
			[]PromptPart{{pasted, "a"}, {pasted, "b"}}, "a\nb"},
		{"a paste about pastes", "<pasted_content id=\"1\">\n<pasted_content id=\"9\">\nx\n</pasted_content id=\"9\">\n</pasted_content id=\"1\">\nwhy?",
			[]PromptPart{{pasted, "<pasted_content id=\"9\">\nx\n</pasted_content id=\"9\">"}, {typed, "why?"}},
			"<pasted_content id=\"9\">\nx\n</pasted_content id=\"9\">\nwhy?"},
		{"a tag in a sentence", "Why does `<pasted_content id=\"178d\">` show?", []PromptPart{{typed, "Why does `<pasted_content id=\"178d\">` show?"}},
			"Why does `<pasted_content id=\"178d\">` show?"},
		{"reminder after", "Ship it\n<system-reminder>\nToday is Monday\n</system-reminder>", []PromptPart{{typed, "Ship it"}, {reminder, "Today is Monday"}}, "Ship it"},
		{"reminder before", "<system-reminder>note</system-reminder>\nShip it", []PromptPart{{reminder, "note"}, {typed, "Ship it"}}, "Ship it"},
		{"reminder never closed", "Ship it\n<system-reminder>\nnow", []PromptPart{{typed, "Ship it"}, {typed, "now"}}, "Ship it\nnow"},
		{"only a reminder", "<system-reminder>\nnote\n</system-reminder>\n", []PromptPart{{reminder, "note"}}, ""},
	} {
		if got := SplitPrompt(c.text); !reflect.DeepEqual(got, c.parts) {
			t.Errorf("%s: SplitPrompt = %q, want %q", c.name, got, c.parts)
		}
		if got := HumanText(c.text); got != c.human {
			t.Errorf("%s: HumanText = %q, want %q", c.name, got, c.human)
		}
	}
}

func TestClassifyUserText_LooksPastReminders(t *testing.T) {
	const note = "<system-reminder>\nnote\n</system-reminder>\n"
	for text, want := range map[string]MessageKind{
		note:                                     KindMeta,
		note + "Ship it":                         KindUnknown, // a prompt
		note + "<command-name>/x</command-name>": KindCommand,
		note + "<task-notification>\n<status>done</status>\n</task-notification>": KindNotification,
		"<system-reminder>\nnow": KindUnknown,
	} {
		if got, _ := ClassifyUserText(text); got != want {
			t.Errorf("ClassifyUserText(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestSaidAndShown(t *testing.T) {
	block := func(s string) []ContentBlock { return []ContentBlock{{Type: "text", Text: s}} }
	command := &Message{Kind: KindCommand, CommandName: "/model", CommandArgs: "opus", Content: block("<command-name>/model</command-name>")}
	if got := command.Said(); got != "/model opus" {
		t.Errorf("Said() = %q", got)
	}
	if got := command.Shown(); !reflect.DeepEqual(got, block("/model opus")) {
		t.Errorf("Shown() = %+v", got)
	}
	prompt := &Message{Kind: KindUserPrompt, Content: append(block("<system-reminder>x</system-reminder>"), block("<pasted_content>\nhey\n</pasted_content>")...)}
	if got := prompt.Shown(); !reflect.DeepEqual(got, block("hey")) || prompt.Said() != "hey" {
		t.Errorf("Shown() = %+v, Said() = %q", got, prompt.Said())
	}
	answer := &Message{Kind: KindAssistant, Content: block("<pasted_content>")}
	if got := answer.Shown(); !reflect.DeepEqual(got, answer.Content) {
		t.Errorf("an answer was changed: %+v", got)
	}
}

// The list (quick parse) and the page (full parse) name a session after
// the same prompt: the first one of the conversation as it stands.
func TestSummary_IsTheFirstPromptOfTheLivingBranch(t *testing.T) {
	user := func(uuid, parent, text string) string {
		p := `"` + parent + `"`
		if parent == "" {
			p = "null"
		}
		return `{"type":"user","timestamp":"2026-01-01T10:00:00Z","uuid":"` + uuid + `","parentUuid":` + p + `,"message":{"content":"` + text + `"}}`
	}
	reply := func(uuid, parent string) string {
		return strings.Replace(user(uuid, parent, "ok"), `"type":"user"`, `"type":"assistant"`, 1)
	}
	attachment := func(uuid, parent string) string {
		return strings.Replace(user(uuid, parent, ""), `"type":"user"`, `"type":"attachment"`, 1)
	}
	command := `<command-name>/init</command-name>`
	for _, c := range []struct {
		name           string
		lines          []string
		summary, title string
	}{
		{"one branch", []string{user("u1", "", "first"), reply("a1", "u1"), user("u2", "a1", "second")}, "first", ""},
		{"the first prompt was edited before an answer", []string{user("u1", "", "frist"), user("u2", "", "first, spelled right"), reply("a2", "u2")}, "first, spelled right", ""},
		{"and sat behind an attachment", []string{attachment("x", ""), user("u1", "x", "wrong"), reply("a1", "u1"), user("u2", "x", "right"), reply("a2", "u2"), user("u3", "a2", "more")}, "right", ""},
		{"a later prompt was edited", []string{user("u1", "", "first"), reply("a1", "u1"), user("u2", "a1", "no"), user("u3", "a1", "yes")}, "first", ""},
		{"a compaction joins two parts", []string{user("u1", "", "first"), reply("a1", "u1"),
			`{"type":"system","subtype":"compact_boundary","uuid":"b","parentUuid":null,"logicalParentUuid":"a1"}`,
			user("u2", "b", "second"), reply("a2", "u2")}, "first", ""},
		{"a link is missing", []string{user("u1", "", "first"), reply("a1", "u1"), user("u2", "gone", "second"), reply("a2", "u2")}, "first", ""},
		{"no links at all", []string{user("u1", "", "first"), reply("a1", ""), user("u2", "", "second")}, "first", ""},
		{"only a command is left on the branch", []string{user("u1", "", "taken back"), user("u2", "", command), reply("a2", "u2")}, "/init", ""},
		{"a command that led to nothing is left on the branch", []string{user("u1", "", "first"), reply("a1", "u1"), user("u2", "", command)}, "first", ""},
		{"a command before the prompt", []string{user("u1", "", command), reply("a1", "u1"), user("u2", "a1", "first")}, "first", ""},
		{"a new conversation after /clear", []string{user("c", "", "<command-name>/clear</command-name>"), user("u1", "c", command), reply("a1", "u1")}, "/init", ""},
		{"a command and nothing else", []string{user("u1", "", command)}, "(no summary)", ""},
		{"a prompt stopped and taken back", []string{user("u1", "", "first"), user("i", "u1", "[Request interrupted by user]"), user("i2", "", "[Request interrupted by user]"), user("u2", "i2", "second"), reply("a2", "u2")}, "second", ""},
		{"nobody spoke", []string{reply("a1", "u0")}, "(no summary)", ""},
		{"the title of another conversation", []string{`{"type":"summary","summary":"Not this one","leafUuid":"elsewhere"}`, user("u1", "", "first"), reply("a1", "u1")}, "first", ""},
		{"titles in the older form", []string{`{"type":"summary","summary":"Early","leafUuid":"a1"}`, `{"type":"summary","summary":"Late","leafUuid":"a1"}`,
			`{"type":"summary","summary":"Not this one","leafUuid":"elsewhere"}`, user("u1", "", "first"), reply("a1", "u1")}, "first", "Late"},
		{"a generated title is newer than that", []string{`{"type":"summary","summary":"Old form","leafUuid":"a1"}`, user("u1", "", "first"), reply("a1", "u1"), `{"type":"ai-title","aiTitle":"Generated"}`}, "first", "Generated"},
		{"a paste", []string{user("u1", "", `\n<pasted_content id=\"178d\">\nLet's go\nnow\n</pasted_content id=\"178d\">`), reply("a1", "u1")}, "Let's go", ""},
		{"a reminder in front", []string{user("u1", "", `<system-reminder>\nnote\n</system-reminder>\nShip it`), reply("a1", "u1")}, "Ship it", ""},
	} {
		path := writeTitleSession(t, c.lines...)
		full, err := ParseSession(path)
		if err != nil {
			t.Fatal(err)
		}
		quick, _, _, _, meta := quickParseSession(path)
		if full.Summary != c.summary || quick != c.summary {
			t.Errorf("%s: summary: full %q, quick %q, want %q", c.name, full.Summary, quick, c.summary)
		}
		if full.Title != c.title || meta.Title != c.title {
			t.Errorf("%s: title: full %q, quick %q, want %q", c.name, full.Title, meta.Title, c.title)
		}
	}
}
