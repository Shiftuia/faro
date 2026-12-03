package worktype

import "github.com/Shiftuia/faro/jcs"

// CanonicalJSON returns the RFC 8785 form of a schema-validated document. Intake
// hashes a caller's task spec in this form.
func CanonicalJSON(raw []byte) ([]byte, error) {
	return jcs.CanonicalJSON(raw)
}
