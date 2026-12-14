package step12_test

import (
	"slices"
	"strconv"
	"strings"
)

// cssRule is one style rule of the stylesheet: its selectors and its
// declarations by property, values lower-cased with !important dropped.
type cssRule struct {
	selectors []string
	decls     map[string]string
}

// cssRules parses a stylesheet into its style rules in order, comments
// dropped. Rules inside @media count unless the block applies only below
// some width or to print, which a 1280 px screen never sees; other at-rules
// (@keyframes) hold no element rules.
func cssRules(css string) []cssRule {
	for {
		open := strings.Index(css, "/*")
		if open < 0 {
			break
		}
		end := strings.Index(css[open:], "*/")
		if end < 0 {
			css = css[:open]
			break
		}
		css = css[:open] + " " + css[open+end+2:]
	}
	var out []cssRule
	var walk func(s string)
	walk = func(s string) {
		for {
			open := strings.IndexByte(s, '{')
			if open < 0 {
				return
			}
			end := closingBrace(s, open)
			prelude, block := strings.TrimSpace(s[:open]), s[open+1:end]
			s = s[min(end+1, len(s)):]
			if strings.HasPrefix(prelude, "@") {
				if strings.HasPrefix(prelude, "@media") && !strings.Contains(prelude, "max-width") && !strings.Contains(prelude, "print") {
					walk(block)
				}
				continue
			}
			r := cssRule{decls: map[string]string{}}
			for sel := range strings.SplitSeq(prelude, ",") {
				r.selectors = append(r.selectors, strings.TrimSpace(sel))
			}
			for decl := range strings.SplitSeq(block, ";") {
				prop, value, ok := strings.Cut(decl, ":")
				if !ok {
					continue
				}
				value = strings.TrimSpace(strings.ReplaceAll(strings.ToLower(value), "!important", ""))
				r.decls[strings.ToLower(strings.TrimSpace(prop))] = value
			}
			out = append(out, r)
		}
	}
	walk(css)
	return out
}

// closingBrace is the index of the brace closing the one at open, or the
// end of s for an unbalanced block.
func closingBrace(s string, open int) int {
	depth := 0
	for i := open; i < len(s); i++ {
		switch s[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return len(s)
}

// element is one element as a selector sees it: its start tag, its 1-based
// place among its siblings and their count (0 when unknown), and the ids of
// the elements around it.
type element struct {
	tag           htmlTag
	nth, siblings int
	enclosing     []string
}

// applied is the value every rule matching e gives prop, in stylesheet
// order.
func applied(rules []cssRule, e element, prop string) []string {
	var out []string
	for _, r := range rules {
		v, ok := r.decls[prop]
		if ok && slices.ContainsFunc(r.selectors, e.matches) {
			out = append(out, v)
		}
	}
	return out
}

// matches reports whether selector selects e: its last compound matches e
// itself, and every id an ancestor compound names is one around e. Other
// ancestor parts are not checked, which only ever matches more.
func (e element) matches(selector string) bool {
	parts := strings.FieldsFunc(selector, func(r rune) bool {
		return r == ' ' || r == '>' || r == '+' || r == '~' || r == '\n' || r == '\t'
	})
	if len(parts) == 0 || !e.compound(parts[len(parts)-1]) {
		return false
	}
	for _, ancestor := range parts[:len(parts)-1] {
		for i := 0; i < len(ancestor); i++ {
			if ancestor[i] == '#' {
				name := identAt(ancestor, i+1)
				if !slices.Contains(e.enclosing, name) {
					return false
				}
				i += len(name)
			}
		}
	}
	return true
}

// compound reports whether one compound selector (tag, #id, .class,
// [attr], [attr=value], :first-child, :last-child, :nth-child(n)) matches e;
// any other pseudo-class or a pseudo-element does not.
func (e element) compound(c string) bool {
	name := identAt(c, 0)
	if name == "" && strings.HasPrefix(c, "*") {
		name = "*"
	}
	if name != "" && name != "*" && name != e.tag.name {
		return false
	}
	for i := len(name); i < len(c); {
		switch c[i] {
		case '#', '.':
			v := identAt(c, i+1)
			if (c[i] == '#' && e.tag.attrs["id"] != v) || (c[i] == '.' && !e.tag.hasClass(v)) {
				return false
			}
			i += 1 + len(v)
		case '[':
			end := strings.IndexByte(c[i:], ']')
			if end < 0 {
				return false
			}
			attr, value, eq := strings.Cut(c[i+1:i+end], "=")
			got, ok := e.tag.attrs[strings.TrimSpace(attr)]
			if !ok || (eq && got != strings.Trim(strings.TrimSpace(value), `"'`)) {
				return false
			}
			i += end + 1
		case ':':
			pseudo := identAt(c, i+1)
			i += 1 + len(pseudo)
			arg := ""
			if i < len(c) && c[i] == '(' {
				end := strings.IndexByte(c[i:], ')')
				if end < 0 {
					return false
				}
				arg, i = strings.TrimSpace(c[i+1:i+end]), i+end+1
			}
			n, err := strconv.Atoi(arg)
			switch {
			case pseudo == "first-child" && e.nth == 1:
			case pseudo == "last-child" && e.nth > 0 && e.nth == e.siblings:
			case pseudo == "nth-child" && err == nil && n == e.nth:
			default:
				return false
			}
		default:
			return false
		}
	}
	return true
}

// identAt is the CSS identifier starting at s[i].
func identAt(s string, i int) string {
	end := i
	for end < len(s) && (isNameByte(s[end]) || s[end] == '_') {
		end++
	}
	return s[i:end]
}

// lengthPx is a CSS length in pixels at a 1280 px viewport: rem at 16 px,
// em at the body's 13 px, ch at 7 px, a percentage of a section's table;
// ok is false for anything else (auto, calc()).
func lengthPx(value string) (float64, bool) { return lengthAt(value, tableWidthPx) }

// lengthAt is lengthPx with a percentage of a table width px wide.
func lengthAt(value string, px float64) (float64, bool) {
	if strings.HasSuffix(value, "%") {
		n, err := strconv.ParseFloat(strings.TrimSuffix(value, "%"), 64)
		return n * px / 100, err == nil
	}
	return absolutePx(value)
}

// absolutePx is lengthPx without percentages, which never exceed their
// container.
func absolutePx(value string) (float64, bool) {
	for _, u := range []struct {
		unit string
		px   float64
	}{{"rem", 16}, {"px", 1}, {"em", 13}, {"ch", 7}, {"vw", 12.8}} {
		if num, ok := strings.CutSuffix(value, u.unit); ok {
			n, err := strconv.ParseFloat(num, 64)
			return n * u.px, err == nil
		}
	}
	return 0, false
}
