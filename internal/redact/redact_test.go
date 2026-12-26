package redact

import (
	"reflect"
	"strings"
	"testing"
)

// Every credential here is made up. They are put together from parts so
// that no scanner takes this file for a leak.
const (
	r16 = "q7Zt2LmX9vRb4KcW"
	r36 = "q7Zt2LmX9vRb4KcWn8Hd3Js5TfYg6PuE1oAi"
	hex = "9f3c1e7ab2d84056e1f07c93ba5d2846"
)

var (
	ghp   = "gh" + "p_" + r36
	pat   = "github" + "_pat_" + r16 + r16 + "_" + r36
	ant   = "sk" + "-ant-api03-" + r36 + "-" + r16 + "AA"
	oai   = "sk" + "-proj-" + r36 + "_" + r36
	npm   = "np" + "m_" + r36
	aws   = "AK" + "IA" + "Q7ZT2LMX9VRB4KCW"
	slk   = "xo" + "xb-2394829384-" + r16
	goog  = "AI" + "za" + r36[:35]
	jwtok = "ey" + "J" + r16 + ".ey" + "J" + r36 + "." + r36
	pem   = "-----BEGIN RSA " + "PRIVATE KEY-----\nMIIE" + r36 + r16 + "\n" + r36 + r16 + "\n-----END RSA " + "PRIVATE KEY-----"
)

func TestText_ReplacesCredentials(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"export GH_TOKEN=" + ghp + " && gh pr list", "export GH_TOKEN=[redacted:github-token] && gh pr list"},
		{"use " + pat + ".", "use [redacted:github-token]."},
		{"key " + ant + "\nnext", "key [redacted:anthropic-key]\nnext"},
		{"OPENAI_API_KEY=\"" + oai + "\"", "OPENAI_API_KEY=\"[redacted:openai-key]\""},
		{"//registry.npmjs.org/:_authToken=" + npm, "//registry.npmjs.org/:_authToken=[redacted:npm-token]"},
		{"id " + aws + ", go", "id [redacted:aws-key], go"},
		{"aws_secret_access_key = " + r36 + "+/ab", "aws_secret_access_key = [redacted:api-key]"},
		{"slack " + slk, "slack [redacted:slack-token]"},
		{"?key=" + goog + "&x=1", "?key=[redacted:google-key]&x=1"},
		{"jwt " + jwtok + " end", "jwt [redacted:jwt] end"},
		{"cat id_rsa\n" + pem + "\ndone", "cat id_rsa\n[redacted:private-key]\ndone"},
		{"curl -H 'Authorization: Bearer " + r36 + "' x", "curl -H 'Authorization: Bearer [redacted:authorization]' x"},
		{`curl -H "authorization: basic dXNlcjpoN3h4OTJr" x`, `curl -H "authorization: basic [redacted:authorization]" x`},
		{"Authorization: token " + hex, "Authorization: token [redacted:authorization]"},
		{"x-api-key: " + hex, "x-api-key: [redacted:api-key]"},
		{`{"X-Api-Key":"` + hex + `"}`, `{"X-Api-Key":"[redacted:api-key]"}`},
		{"postgres://app:s3cr-pw@db.internal:5432/x", "postgres://app:[redacted:url-password]@db.internal:5432/x"},
		{"git clone https://" + hex + "@git.example.com/a.git", "git clone https://[redacted:url-password]@git.example.com/a.git"},
		{"DB_PASSWORD=hunter2!", "DB_PASSWORD=[redacted:password]"},
		{"deploy --password Tr0ub4dor --user x", "deploy --password [redacted:password] --user x"},
		{`{"clientSecret": "` + r36 + `"}`, `{"clientSecret": "[redacted:secret]"}`},
		{`"args": "{\"api_key\": \"` + r36 + `\"}"`, `"args": "{\"api_key\": \"[redacted:api-key]\"}"`}, // JSON in JSON
		{`"text":"first\n` + ghp + `\nlast"`, `"text":"first\n[redacted:github-token]\nlast"`},
		{"token := \"" + r36 + "\"", "token := \"[redacted:token]\""},
		{ghp + ghp[:0] + " " + aws, "[redacted:github-token] [redacted:aws-key]"},
	} {
		if got := Text(c.in); got != c.want {
			t.Errorf("Text(%q)\n got %q\nwant %q", c.in, got, c.want)
		}
		if again := Text(c.want); again != c.want {
			t.Errorf("a second pass changed %q to %q", c.want, again)
		}
	}
}

func TestText_LeavesOrdinaryTextAlone(t *testing.T) {
	for _, s := range []string{
		"The token is refreshed every hour; the secret: never log a password.",
		"max_tokens: 4096, input_tokens=183922, \"output_tokens\": 5120, token_count=88213345",
		"commit 9f3c1e7ab2d84056e1f07c93ba5d2846aa01bb2c touched 3 files",
		"session 0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d, message 5e6f7a8b-0000-4a7b-9c11-1f2e3d4c5b6a",
		"toolu_01A9bCdEfGhJkLmNpQrStUvW and msg_01XyZ9aBcDeFgHjKmNpQrStU and req_011CQ7Zt2LmX9vRb4KcW",
		"token = access_token_v2; secret = my_secret_2024_name",
		"const token = await getToken2(ctx1)",
		"apiKey: process.env.ANTHROPIC_API_KEY2,",
		"password: string; password: z.string().min(8)",
		"Password: required field, at least 8 characters",
		"export GITHUB_TOKEN=$GH_TOKEN2 API_KEY=${KEY1:-none} TOKEN=$(cat t1)",
		"Authorization: Bearer $TOKEN1234567 and Authorization: Bearer <your-token-123>",
		"Authorization: Bearer YOUR_API_KEY_1234567890",
		"API_KEY=your-api-key-1234567890ab OPENAI_API_KEY=sk-xxxxxxxxxxxxxxxxxxxx1234",
		"https://example.com:8080/path@2x.png and https://medium.com/@someone/post-1",
		"ssh://git@github.com/x/y.git and postgres://user:$PGPASSWORD@db/x and http://u:<password>@h",
		"class=\"sk-loading-spinner-container-wide sk-circle-12\" task-12345678901234567890abcdef",
		"npm_config_registry npm_package_json npm_lifecycle_event",
		"-----BEGIN PRIVATE KEY----- marks the start and -----END PRIVATE KEY----- the end",
		"TOKEN_FILE=/run/secrets/token1 --token-file ./x secret_name=prod-db-7",
		"if token == \"abc123def456ghi\" { return }",
		"data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJeyJhbGciOiJIUzI1NiJ9AAAA",
		"PWD=/home/me/x1 password=hunter pass: ok",
		"PASSWORD: 0x0002000, publicKeyToken=\"b03f5f7f11d50a3a\" NEXT_PUBLIC_API_KEY=pk" + r16,
	} {
		if got := Text(s); got != s {
			t.Errorf("Text(%q)\n   = %q", s, got)
		}
	}
}

func TestMarks_CountWhatIsInTheDocument(t *testing.T) {
	s := ghp + " " + ghp + " DB_PASSWORD=hunter2!"
	doc := Text(s) + " [redacted:nothing] [redacted:"
	want := Counts{"github-token": 2, "password": 1}
	if got := Marks(doc); !reflect.DeepEqual(got, want) || got.Total() != 3 || got.String() != "github-token 2, password 1" {
		t.Errorf("Marks = %v (%s)", got, got)
	}
	for size := 1; size < 40; size += 3 { // however the output is cut into writes
		var out strings.Builder
		m := NewMeter(&out)
		for i := 0; i < len(doc); i += size {
			_, _ = m.Write([]byte(doc[i:min(len(doc), i+size)]))
		}
		if out.String() != doc || !reflect.DeepEqual(m.Counts, want) {
			t.Fatalf("writes of %d bytes: counts %v, output intact %v", size, m.Counts, out.String() == doc)
		}
	}
	if got := (Redactor{Off: true}).Text(s); got != s {
		t.Errorf("Off changed the text")
	}
}

// A quote cut out of a text must not carry the half of a key that fell
// inside it.
func TestWindow_ReplacesWhatItsEdgeCuts(t *testing.T) {
	s := "before " + ghp + " after"
	mid := strings.Index(s, ghp) + 12
	for _, c := range []struct {
		from, to int
		want     string
	}{
		{0, len(s), "before [redacted:github-token] after"},
		{0, mid, "before [redacted:github-token]..."},
		{mid, len(s), "...[redacted:github-token] after"},
		{mid, mid + 4, "...[redacted:github-token]..."},
		{0, 6, "before..."},
		{len(s) - 5, len(s), "...after"},
	} {
		if got := (Redactor{}).Window(s, c.from, c.to, "...", "..."); got != c.want {
			t.Errorf("Window(%d, %d) = %q, want %q", c.from, c.to, got, c.want)
		}
	}
	if got := (Redactor{Off: true}).Window("abcdef", 1, 3, "<", ">"); got != "<bc>" {
		t.Errorf("Window with Off = %q", got)
	}
}

func TestValue_JudgesAValueWithItsName(t *testing.T) {
	in := map[string]any{
		"command": "echo " + ghp,
		"env":     map[string]any{"API_KEY": r36, "MODE": "fast", "password": "hunter2!"},
		"headers": []any{"a", map[string]any{"Authorization": "Bearer " + r36}},
		"n":       float64(3),
		"token":   "next",
	}
	got := Redactor{}.Value(in)
	want := map[string]any{
		"command": "echo [redacted:github-token]",
		"env":     map[string]any{"API_KEY": "[redacted:api-key]", "MODE": "fast", "password": "[redacted:password]"},
		"headers": []any{"a", map[string]any{"Authorization": "Bearer [redacted:authorization]"}},
		"n":       float64(3),
		"token":   "next",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Value = %v\nwant    %v", got, want)
	}
	if in["command"] != "echo "+ghp || in["env"].(map[string]any)["API_KEY"] != r36 {
		t.Error("Value changed its argument")
	}
}

func FuzzText(f *testing.F) {
	for _, s := range []string{ghp, ant, pem, "a://b:c@d", "--token \"", "password=", "\\\"token\\\": \\\"" + r36, "Bearer ", "eyJ" + r16 + "."} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		once := Text(s)
		if Text(once) != once {
			t.Errorf("not stable: %q -> %q -> %q", s, once, Text(once))
		}
		for i := 0; i < len(s); i += 7 {
			Redactor{}.Window(s, i, i+5, "", "")
		}
	})
}

func BenchmarkText(b *testing.B) {
	line := strings.Repeat(`func handle(w http.ResponseWriter, r *http.Request) { token := r.Header.Get("X"); return } // the key is read from the store `, 80)
	b.SetBytes(int64(len(line)))
	for b.Loop() {
		Text(line)
	}
}
