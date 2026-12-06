package step12_test

import (
	"html"
	"strings"
	"testing"
)

// htmlTag is one start or end tag of a page: its lower-case name, its
// attributes (values unescaped, a bare attribute as "") and its byte span.
type htmlTag struct {
	name       string
	closing    bool
	attrs      map[string]string
	start, end int
}

func (k htmlTag) classes() []string { return strings.Fields(k.attrs["class"]) }

func (k htmlTag) hasClass(class string) bool {
	for _, c := range k.classes() {
		if c == class {
			return true
		}
	}
	return false
}

// tokens scans markup for its tags in order, skipping comments and the
// doctype. html/template output is well formed, so a small scanner does.
func tokens(markup string) []htmlTag {
	var out []htmlTag
	for i := 0; i < len(markup); {
		at := strings.IndexByte(markup[i:], '<')
		if at < 0 {
			break
		}
		i += at
		if strings.HasPrefix(markup[i:], "<!") {
			end := strings.IndexByte(markup[i:], '>')
			if end < 0 {
				break
			}
			i += end + 1
			continue
		}
		k, next := scanTag(markup, i)
		if next <= i {
			i++
			continue
		}
		out = append(out, k)
		i = next
	}
	return out
}

// scanTag reads the tag starting at markup[at] == '<'.
func scanTag(markup string, at int) (htmlTag, int) {
	k := htmlTag{start: at, attrs: map[string]string{}}
	i := at + 1
	if i < len(markup) && markup[i] == '/' {
		k.closing = true
		i++
	}
	nameStart := i
	for i < len(markup) && isNameByte(markup[i]) {
		i++
	}
	if i == nameStart {
		return k, at
	}
	k.name = strings.ToLower(markup[nameStart:i])
	for i < len(markup) {
		for i < len(markup) && isSpace(markup[i]) {
			i++
		}
		if i >= len(markup) {
			break
		}
		if markup[i] == '>' {
			k.end = i + 1
			return k, i + 1
		}
		if markup[i] == '/' {
			i++
			continue
		}
		start := i
		for i < len(markup) && !isSpace(markup[i]) && markup[i] != '=' && markup[i] != '>' && markup[i] != '/' {
			i++
		}
		name := strings.ToLower(markup[start:i])
		value := ""
		if i < len(markup) && markup[i] == '=' {
			i++
			value, i = scanValue(markup, i)
		}
		k.attrs[name] = html.UnescapeString(value)
	}
	k.end = len(markup)
	return k, len(markup)
}

func scanValue(markup string, i int) (string, int) {
	if i < len(markup) && (markup[i] == '"' || markup[i] == '\'') {
		quote := markup[i]
		end := strings.IndexByte(markup[i+1:], quote)
		if end < 0 {
			return markup[i+1:], len(markup)
		}
		return markup[i+1 : i+1+end], i + end + 2
	}
	start := i
	for i < len(markup) && !isSpace(markup[i]) && markup[i] != '>' {
		i++
	}
	return markup[start:i], i
}

func isNameByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '-'
}

func isSpace(b byte) bool { return b == ' ' || b == '\n' || b == '\t' || b == '\r' || b == '\f' }

// outer is the markup of the element k opens, through its matching end tag;
// an element that is never closed (a void element) is its start tag alone.
func outer(markup string, all []htmlTag, k htmlTag) string {
	depth := 0
	for _, o := range all {
		if o.start < k.start || o.name != k.name {
			continue
		}
		if !o.closing {
			depth++
			continue
		}
		depth--
		if depth == 0 {
			return markup[k.start:o.end]
		}
	}
	return markup[k.start:k.end]
}

// byID is the element of markup carrying id.
func byID(t *testing.T, markup, id string) string {
	t.Helper()
	all := tokens(markup)
	for _, k := range all {
		if !k.closing && k.attrs["id"] == id {
			return outer(markup, all, k)
		}
	}
	t.Fatalf("no element with id %q in\n%s", id, markup)
	return ""
}

// startOf is the start tag of the element whose markup is el.
func startOf(t *testing.T, el string) htmlTag {
	t.Helper()
	all := tokens(el)
	if len(all) == 0 || all[0].closing {
		t.Fatalf("no element in %q", el)
	}
	return all[0]
}

// withClass is every element of markup with the class token, in order.
func withClass(markup, class string) []string {
	all := tokens(markup)
	var out []string
	for _, k := range all {
		if !k.closing && k.hasClass(class) {
			out = append(out, outer(markup, all, k))
		}
	}
	return out
}

// named is every element of markup with the tag name, in order.
func named(markup, name string) []string {
	all := tokens(markup)
	var out []string
	for _, k := range all {
		if !k.closing && k.name == name {
			out = append(out, outer(markup, all, k))
		}
	}
	return out
}

// visible is the text of markup with every tag, attributes included, left
// out and character references resolved.
func visible(markup string) string {
	var b strings.Builder
	inTag := false
	for _, r := range markup {
		switch {
		case r == '<':
			inTag = true
		case r == '>':
			inTag = false
			b.WriteByte(' ')
		case !inTag:
			b.WriteRune(r)
		}
	}
	return html.UnescapeString(strings.Join(strings.Fields(b.String()), " "))
}

// titles are the values of every title attribute in markup.
func titles(markup string) []string {
	var out []string
	for _, k := range tokens(markup) {
		if v, ok := k.attrs["title"]; ok && !k.closing {
			out = append(out, v)
		}
	}
	return out
}

// shows expects each text in markup, character references resolved.
func shows(t *testing.T, markup string, texts ...string) {
	t.Helper()
	plain := html.UnescapeString(markup)
	for _, text := range texts {
		if !strings.Contains(plain, text) {
			t.Errorf("lacks %q:\n%s", text, markup)
		}
	}
}

func hides(t *testing.T, markup string, texts ...string) {
	t.Helper()
	plain := html.UnescapeString(markup)
	for _, text := range texts {
		if strings.Contains(plain, text) {
			t.Errorf("shows %q:\n%s", text, markup)
		}
	}
}

// itemWith is the one element named name in markup that holds text: a
// table row, a Now lane.
func itemWith(t *testing.T, markup, name, text string) string {
	t.Helper()
	var found []string
	for _, el := range named(markup, name) {
		if strings.Contains(html.UnescapeString(el), text) {
			found = append(found, el)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d <%s> elements hold %q, want 1, in\n%s", len(found), name, text, markup)
	}
	return found[0]
}

// rowWith is the table row of markup that holds text.
func rowWith(t *testing.T, markup, text string) string {
	t.Helper()
	return itemWith(t, markup, "tr", text)
}

// laneWith is the Now row of markup that holds text: Now is a table, one
// row per task, like Queue and Recent.
func laneWith(t *testing.T, markup, text string) string {
	t.Helper()
	return itemWith(t, markup, "tr", text)
}

// nodeStates are the circle states of markup in order: the node-<state>
// class token of every element with the node class token.
func nodeStates(markup string) []string {
	var out []string
	for _, k := range tokens(markup) {
		if k.closing || !k.hasClass("node") {
			continue
		}
		state := ""
		for _, c := range k.classes() {
			if s, ok := strings.CutPrefix(c, "node-"); ok {
				state = s
			}
		}
		out = append(out, state)
	}
	return out
}

// nodeTitles are the title attributes of markup's circles in order.
func nodeTitles(markup string) []string {
	var out []string
	for _, k := range tokens(markup) {
		if !k.closing && k.hasClass("node") {
			out = append(out, k.attrs["title"])
		}
	}
	return out
}

// before expects each text to first appear in markup after the one before it.
func before(t *testing.T, markup string, texts ...string) {
	t.Helper()
	last := -1
	for _, text := range texts {
		at := strings.Index(markup, text)
		if at < 0 {
			t.Fatalf("lacks %q:\n%s", text, markup)
		}
		if at < last {
			t.Errorf("%q comes before the text listed ahead of it:\n%s", text, markup)
		}
		last = at
	}
}
