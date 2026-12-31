// Package redact removes credentials from text that leaves a sandbox or is
// kept on disk, such as activity details and captured logs. It keeps the text
// around a credential, and prefers removing too much over too little.
package redact

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
)

const placeholder = "[redacted]"

// minValueLen keeps short configured values, such as "true", from being
// removed everywhere they appear as ordinary words.
const minValueLen = 8

const (
	secretName = `(?:token|secret|passwd|password|api[_-]?key|access[_-]?key|private[_-]?key|credentials?)`
	// A value may be already redacted, quoted (closed or cut off), quoted
	// inside an escaped string, a YAML block, or bare.
	secretValue = `(?:\[redacted\]|[|>][+-]?(?:\r?\n[ \t]+[^\r\n]+)+|"(?:\\.|[^"\\])*"?|'(?:\\.|[^'\\])*'?|\\+["'][^\s,}]*|[^\s&"']+)`
)

var rules = []struct {
	pattern     *regexp.Regexp
	replacement string
}{
	{regexp.MustCompile(`(?s)-----BEGIN [^-\n]*-----.*?(?:-----END [^-\n]*-----|\z)`), placeholder},
	{regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)[^/\s?#@"']+@`), "${1}" + placeholder + "@"},
	{regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_-]{12,}|gh[pousr]_[A-Za-z0-9_]{12,}|github_pat_[A-Za-z0-9_]{12,}|glpat-[A-Za-z0-9_-]{12,}|xox[abeprs]-[A-Za-z0-9-]{10,}|xapp-[A-Za-z0-9-]{10,}|lin_(?:api|oauth)_[A-Za-z0-9]{12,}|(?:AKIA|ASIA)[A-Z0-9]{16}|ec[ft](?:_|1\.)[A-Za-z0-9._-]{12,}|eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]+(?:\.[A-Za-z0-9_-]+)*)`), placeholder},
	{regexp.MustCompile(`(?i)\b(bearer[ \t]+)` + secretValue), "${1}" + placeholder},
	{regexp.MustCompile(`(?i)(authorization["']?[ \t]*[:=][ \t]*["']?basic[ \t]+)[^\s"']+`), "${1}" + placeholder},
	{regexp.MustCompile(`(?i)(\b(?:set-)?cookie["']?[ \t]*:[ \t]*["']?)[^\r\n"']+`), "${1}" + placeholder},
	// NAME=value, "name": "value", name: value.
	{regexp.MustCompile(`(?i)(` + secretName + `\\*["']?[ \t]*(?:=|:)[ \t]*)` + secretValue), "${1}" + placeholder},
	// --password value.
	{regexp.MustCompile(`(?i)(--[a-z0-9-]*` + secretName + `[ \t]+)` + secretValue), "${1}" + placeholder},
}

var secretNameEnd = regexp.MustCompile(`(?i)` + secretName + `$`)

// IsSecretName reports whether a variable with this name holds a credential.
func IsSecretName(name string) bool { return secretNameEnd.MatchString(name) }

// Redactor removes credentials that match a known format, plus a fixed set of
// known values. The zero value handles formats only.
type Redactor struct {
	values []string
}

// New returns a Redactor that also removes the given values wherever they
// appear. Values too short to be told from ordinary text are ignored.
func New(values ...string) Redactor {
	kept := make([]string, 0, len(values))
	for _, value := range values {
		if value = strings.TrimSpace(value); len(value) >= minValueLen {
			kept = append(kept, value)
		}
	}
	// Longest first, so a value that contains another is removed whole.
	slices.SortFunc(kept, func(a, b string) int {
		return cmp.Or(cmp.Compare(len(b), len(a)), strings.Compare(a, b))
	})
	return Redactor{values: slices.Compact(kept)}
}

// Text returns text with credentials replaced by a placeholder.
func (r Redactor) Text(text string) string {
	for _, value := range r.values {
		text = strings.ReplaceAll(text, value, placeholder)
	}
	for _, rule := range rules {
		text = rule.pattern.ReplaceAllString(text, rule.replacement)
	}
	return text
}
