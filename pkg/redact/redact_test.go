package redact

import (
	"strings"
	"testing"
)

func TestTextRemovesCredentials(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{`curl -H "Authorization: Bearer abc.def" https://x`, `curl -H "Authorization: Bearer [redacted]" https://x`},
		{`Authorization: Basic dXNlcjpwYXNz`, `Authorization: Basic [redacted]`},
		{`Cookie: session=abc; other=def`, `Cookie: [redacted]`},
		{`MY_CUSTOM_TOKEN=abc cmd`, `MY_CUSTOM_TOKEN=[redacted] cmd`},
		{`DB_PASSWORD='two words' cmd`, `DB_PASSWORD=[redacted] cmd`},
		{`api_key="a\"b" path=main.go`, `api_key=[redacted] path=main.go`},
		{`{"clientSecret": "abc", "name": "x"}`, `{"clientSecret": [redacted], "name": "x"}`},
		{`{\"api_key\":\"a\\\"b\",\"path\":\"main.go\"}`, `{\"api_key\":[redacted],\"path\":\"main.go\"}`},
		{`password: hunter2`, `password: [redacted]`},
		{"private_key: |\n  AAAA\n  BBBB\nnext: safe", "private_key: [redacted]\nnext: safe"},
		{`mysql --password hunter2 -u root`, `mysql --password [redacted] -u root`},
		{`https://user:pw@host/a?access_token=abc&x=1`, `https://[redacted]@host/a?access_token=[redacted]&x=1`},
		{`echo ghp_0123456789abcdef`, `echo [redacted]`},
		{`key sk-ant-0123456789abcdef ok`, `key [redacted] ok`},
		{`jwt eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.c2ln end`, `jwt [redacted] end`},
		{"a\n-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\nb", "a\n[redacted]\nb"},
		{"a\n-----BEGIN PRIVATE KEY-----\nAAAA", "a\n[redacted]"},
	} {
		got := Redactor{}.Text(tc.in)
		if got != tc.want {
			t.Errorf("Text(%q)\n got %q\nwant %q", tc.in, got, tc.want)
		}
		if again := (Redactor{}).Text(got); again != got {
			t.Errorf("not stable: %q became %q", got, again)
		}
	}
}

func TestTextKeepsOrdinaryText(t *testing.T) {
	for _, text := range []string{
		"git log --author=ana",
		"Co-Authored-By: X",
		"auth.go:12: msg",
		"max_tokens=4096 tokens=4096 maxTokens=4096",
		"a basic understanding of the tokenizer",
		"commit 0123456789abcdef0123456789abcdef01234567",
		"https://github.com/org/repo/pull/1",
		"user@example.com",
	} {
		if got := (Redactor{}).Text(text); got != text {
			t.Errorf("Text(%q) = %q", text, got)
		}
	}
}

func TestNewRemovesKnownValues(t *testing.T) {
	r := New("plain-value-1", "plain-value-1-longer", "", "true", " padded-value ")
	got := r.Text("a plain-value-1-longer b plain-value-1 c padded-value true")
	if want := "a [redacted] b [redacted] c [redacted] true"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestIsSecretName(t *testing.T) {
	for name, want := range map[string]bool{
		"GH_TOKEN": true, "OPENAI_API_KEY": true, "AWS_SECRET_ACCESS_KEY": true, "ELASTICCLAW_GATEWAY_PASSWORD": true,
		"PATH": false, "SSH_AUTH_SOCK": false, "MAX_TOKENS": false, "GITHUB_TOKEN_URL": false,
	} {
		if got := IsSecretName(name); got != want {
			t.Errorf("IsSecretName(%s) = %v", name, got)
		}
	}
}

func BenchmarkText(b *testing.B) {
	text := strings.Repeat("line of ordinary tool output with token=abc and more text\n", 35)
	r := New("plain-value-1")
	for range b.N {
		r.Text(text)
	}
}
