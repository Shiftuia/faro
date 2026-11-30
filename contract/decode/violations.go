package decode

import (
	"cmp"
	"errors"
	"slices"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

const (
	maxViolations    = 32
	maxViolationPath = 512
	maxKeywordBytes  = 64
)

// Violation is one place where a message breaks its schema: a JSON Pointer into
// the message, empty for the message itself, and the keyword that refused it.
type Violation struct {
	Path    string
	Keyword string
}

// Violations lists, in a stable order, where a message that Decode refused breaks
// its schema. It is nil for a refusal that is not the schema's, such as bytes
// that are no strict JSON object.
func Violations(err error) []Violation {
	var invalid *jsonschema.ValidationError
	if !errors.As(err, &invalid) {
		return nil
	}
	var out []Violation
	var walk func(n *jsonschema.ValidationError)
	walk = func(n *jsonschema.ValidationError) {
		if len(n.Causes) == 0 {
			out = append(out, Violation{Path: pointer(n.InstanceLocation), Keyword: keyword(n)})
			return
		}
		for _, cause := range n.Causes {
			walk(cause)
		}
	}
	walk(invalid)
	slices.SortFunc(out, func(a, b Violation) int {
		return cmp.Or(strings.Compare(a.Path, b.Path), strings.Compare(a.Keyword, b.Keyword))
	})
	out = slices.Compact(out)
	return out[:min(len(out), maxViolations)]
}

// pointer is the RFC 6901 form of an instance location.
func pointer(location []string) string {
	var b strings.Builder
	escape := strings.NewReplacer("~", "~0", "/", "~1")
	for _, segment := range location {
		next := "/" + escape.Replace(segment)
		// A pointer is cut between segments, so that what is left still points.
		if b.Len()+len(next) > maxViolationPath {
			break
		}
		b.WriteString(next)
	}
	return b.String()
}

// keyword is the schema keyword of a leaf error, without the way to it.
func keyword(n *jsonschema.ValidationError) string {
	if n.ErrorKind != nil {
		if path := n.ErrorKind.KeywordPath(); len(path) > 0 {
			last := path[len(path)-1]
			return last[:min(len(last), maxKeywordBytes)]
		}
	}
	return "schema"
}
