package vault

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
)

// maxRefRunes bounds a rendered note path so path@sha always fits
// outcome.delivery_ref (512: path + "@" + 40-char git_sha).
const maxRefRunes = 512 - 1 - 40

// frontMatterOrder is the fixed order the vault lane writes front matter in,
// independent of a repo contract's own required_front_matter order.
var frontMatterOrder = []string{"title", "created", "updated", "type", "status", "review", "source"}

// notePath is the repo-relative path a delivery renders to:
// <notes_dir>/<created date>-<slug(task title)>-<task_seq>.md.
func notePath(notesDir string, spec contract.DeliverSpec) string {
	return notesDir + "/" + createdDate(spec.Created) + "-" + slug(spec.Title) + "-" + strconv.Itoa(int(spec.TaskSeq)) + ".md"
}

func createdDate(ts contract.Timestamp) string {
	s := string(ts)
	if len(s) < 10 {
		return s
	}
	return s[:10]
}

// validRelPath reports a clean, rooted-nowhere relative path: no leading
// slash, no "." or ".." segment.
func validRelPath(p string) bool {
	if p == "" || strings.HasPrefix(p, "/") {
		return false
	}
	for part := range strings.SplitSeq(p, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

// renderNote builds a vault note's bytes from research and spec, and the
// front-matter problems of vaultCfg against them. A non-empty problems list
// means note is empty: the delivery is rejected, nothing built.
func renderNote(
	research contract.ResultResearch,
	spec contract.DeliverSpec,
	vaultCfg contract.RepoContractVault,
) ([]byte, []contract.DeliveryResultFrontMatterErrorsElem) {
	date := createdDate(spec.Created)
	fields := map[string]string{
		"title":   yamlDoubleQuoted(spec.Title),
		"created": date,
		"updated": date,
		"type":    "research",
		"status":  "draft",
		"review":  "unreviewed",
		"source":  "faro task " + strconv.Itoa(int(spec.TaskSeq)),
	}
	var problems []contract.DeliveryResultFrontMatterErrorsElem
	for _, key := range vaultCfg.RequiredFrontMatter {
		k := string(key)
		if _, ok := fields[k]; !ok {
			problems = append(problems, contract.DeliveryResultFrontMatterErrorsElem{
				Field: key, Problem: contract.DeliveryResultFrontMatterErrorsElemProblemMissing,
			})
			continue
		}
		if k == "status" && !slicesContainsString(vaultCfg.StatusValues, "draft") {
			problems = append(problems, contract.DeliveryResultFrontMatterErrorsElem{
				Field: key, Problem: contract.DeliveryResultFrontMatterErrorsElemProblemInvalidValue,
			})
		}
	}
	if len(problems) > 0 {
		return nil, problems
	}

	var b strings.Builder
	b.WriteString("---\n")
	for _, key := range frontMatterOrder {
		b.WriteString(key)
		b.WriteString(": ")
		b.WriteString(fields[key])
		b.WriteByte('\n')
	}
	b.WriteString("---\n\n")
	b.WriteString(research.DocumentMD)
	if lines := renderSources(research.Sources); lines != "" {
		b.WriteString("\n## Sources\n\n")
		b.WriteString(lines)
		b.WriteByte('\n')
	}
	return []byte(b.String()), nil
}

func renderSources(sources []contract.ResultResearchSourcesElem) string {
	lines := make([]string, 0, len(sources))
	for _, s := range sources {
		lines = append(lines, "- "+string(s.Kind)+": "+s.Ref+" — "+s.Note)
	}
	return strings.Join(lines, "\n")
}

func slicesContainsString(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

// yamlDoubleQuoted renders s as a YAML double-quoted scalar: besides the two
// bytes that form must always escape, a control rune would otherwise break
// out of the scalar (a newline) or the front matter it sits in (a lone
// run of "-" read back as a block end), so every C0 control and DEL is
// escaped too.
func yamlDoubleQuoted(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\t':
			b.WriteString(`\t`)
		case '\r':
			b.WriteString(`\r`)
		default:
			if r <= 0x1f || r == 0x7f {
				fmt.Fprintf(&b, `\x%02X`, r)
				continue
			}
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// cyrillicToLatin transliterates a lowercase Cyrillic letter to its Latin
// slug spelling; ъ and ь drop silently rather than leaving a stray "-".
var cyrillicToLatin = map[rune]string{
	'а': "a", 'б': "b", 'в': "v", 'г': "g", 'д': "d", 'е': "e", 'ё': "e",
	'ж': "zh", 'з': "z", 'и': "i", 'й': "y", 'к': "k", 'л': "l", 'м': "m",
	'н': "n", 'о': "o", 'п': "p", 'р': "r", 'с': "s", 'т': "t", 'у': "u",
	'ф': "f", 'х': "kh", 'ц': "ts", 'ч': "ch", 'ш': "sh", 'щ': "shch",
	'ъ': "", 'ы': "y", 'ь': "", 'э': "e", 'ю': "yu", 'я': "ya",
}

// slug is the vault lane's zero-regex note-name rule: lowercase, Cyrillic
// transliterated, [a-z0-9] kept, every other rune a "-", runs of "-"
// collapsed and trimmed, capped at 64 runes, "note" when that leaves nothing.
func slug(title string) string {
	var raw strings.Builder
	for _, r := range title {
		r = unicode.ToLower(r)
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			raw.WriteRune(r)
			continue
		}
		if lat, ok := cyrillicToLatin[r]; ok {
			raw.WriteString(lat)
			continue
		}
		raw.WriteByte('-')
	}
	var collapsed strings.Builder
	prevDash := false
	for _, r := range raw.String() {
		if r == '-' {
			if !prevDash {
				collapsed.WriteByte('-')
			}
			prevDash = true
			continue
		}
		collapsed.WriteRune(r)
		prevDash = false
	}
	out := strings.Trim(collapsed.String(), "-")
	if n := utf8.RuneCountInString(out); n > 64 {
		out = string([]rune(out)[:64])
	}
	if out == "" {
		return "note"
	}
	return out
}
