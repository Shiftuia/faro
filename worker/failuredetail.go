package worker

import (
	"os"
	"strconv"
	"strings"
	"unicode"

	"github.com/Shiftuia/faro/contract"
)

const (
	// maxDetailRunes is the longest failure detail an end may report (event.v1).
	maxDetailRunes = 1000
	// minTokenRun is the shortest run of token characters, holding a letter and a digit, read as a secret.
	minTokenRun = 24
	redacted    = "[redacted]"
)

// ExitDetail is why a turn failed where its CLI gave no words for it: the check that failed and the
// process's exit status.
func ExitDetail(check string, exit int) *string {
	detail := check + ", exit " + strconv.Itoa(exit)
	return &detail
}

// withStderr adds the last line of a process's standard error to a failure's detail, unless the
// detail already says it.
func withStderr(detail *string, line string) *string {
	line = strings.TrimSpace(line)
	switch {
	case line == "" || (detail != nil && strings.Contains(*detail, line)):
		return detail
	case detail == nil:
		return &line
	}
	both := *detail + "; stderr: " + line
	return &both
}

// redactFailure makes f's detail fit to be kept: redacted, then bounded. It is applied to every
// end a unit's run directory reports, before that report is held against its contract, so that a
// long or raw text never costs the run its typed failure.
func redactFailure(job contract.Job, f *contract.EventPayloadStageRunEndedFailure) {
	if f == nil || f.Detail == nil {
		return
	}
	detail := redactDetail(job, *f.Detail)
	if detail == "" {
		f.Detail = nil
		return
	}
	f.Detail = &detail
}

// redactDetail is text as a run may keep it: control characters and line breaks become spaces; the
// job's MCP bearer tokens, the word after "bearer", a word with an @ and a long run of token
// characters become [redacted]; then it is cut to the bound. The input is a CLI's error text, never
// agent output, so secrets are recognised by shape alone.
func redactDetail(job contract.Job, text string) string {
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp) {
			return ' '
		}
		return r
	}, text)
	if agent := job.Spec.Agent; agent != nil {
		for _, server := range agent.McpServers {
			if server.TokenFile == nil {
				continue
			}
			// A token file that is gone leaves the shape rules below.
			raw, err := os.ReadFile(string(*server.TokenFile))
			if token := strings.TrimSpace(string(raw)); err == nil && token != "" {
				text = strings.ReplaceAll(text, token, redacted)
			}
		}
	}
	words := strings.Split(text, " ")
	bearer := false
	for i, word := range words {
		if word == "" {
			continue
		}
		if bearer || strings.Contains(word, "@") {
			words[i] = redacted
		} else {
			words[i] = maskTokens(word)
		}
		bearer = strings.EqualFold(strings.TrimFunc(word, func(r rune) bool { return !unicode.IsLetter(r) }), "bearer")
	}
	runes := []rune(strings.TrimSpace(strings.Join(words, " ")))
	return string(runes[:min(len(runes), maxDetailRunes)])
}

// maskTokens replaces each run of token characters of word that is long enough to be a secret and
// holds both a letter and a digit.
func maskTokens(word string) string {
	var out strings.Builder
	start, letter, digit := 0, false, false
	flush := func(end int) {
		if end-start >= minTokenRun && letter && digit {
			out.WriteString(redacted)
		} else {
			out.WriteString(word[start:end])
		}
		letter, digit = false, false
	}
	for i := range len(word) {
		switch c := word[i]; {
		case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
			letter = true
		case c >= '0' && c <= '9':
			digit = true
		case c == '_' || c == '-' || c == '+' || c == '=' || c == '~':
		default:
			// Every other byte, those of a multi-byte rune among them, ends a run.
			flush(i)
			out.WriteByte(c)
			start = i + 1
		}
	}
	flush(len(word))
	return out.String()
}
