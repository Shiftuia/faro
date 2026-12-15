package acceptance_test

import (
	"slices"
	"strings"
	"testing"
)

// quotaDocuments are the schema nodes of everything quota (task 1536) records or serves: the window a run reports
// (it reaches stage_run.ended and becomes an observation), the quota read and the owner's signed-in write. The
// signed-out state is the account_signed_out alert, whose subject the writer sets to the account id
// (TestAuthFailureSignsTheAccountOut), and signing in appends alert.cleared, whose payload is an alert id.
var quotaDocuments = []string{
	"common.v1.json#/$defs/limit_window",
	"api-read.v1.json#/$defs/quota",
	"api-write.v1.json#/$defs/signed_in_request",
	"event.v1.json#/$defs/payload/alert_cleared",
	"event.v1.json#/$defs/payload/quota_probed",
}

// quotaIdentities are the string definitions a quota document may hold besides enums, consts and the structural
// formats: the owner's own config keys (an account id, its cli) and the write protocol's idempotency key.
var quotaIdentities = []string{
	"common.v1.json#/$defs/account_id",
	"common.v1.json#/$defs/cli",
	"common.v1.json#/$defs/idempotency_key",
}

// quotaFormats are the structural formats whose values cannot be free text, a credential or an email.
var quotaFormats = []string{"date-time", "uuidv7", "quota-name"}

// TestQuotaFieldsHoldNoFreeText pins task 1536: no field of a quota document can hold free text, a credential or
// an email address. Every object closes its properties, and every string is an enum, a const, a timestamp, an id, a
// quota-name (lowercase letters, digits, `_`) or one of quotaIdentities.
func TestQuotaFieldsHoldNoFreeText(t *testing.T) {
	schemas, vendored := loadSchemas(t), loadVendored(t)
	checked := 0
	var visit func(file, at string, node any, seen map[string]bool)
	visit = func(file, at string, node any, seen map[string]bool) {
		switch n := node.(type) {
		case []any:
			for _, v := range n {
				visit(file, at, v, seen)
			}
			return
		case map[string]any:
			if ref, ok := n["$ref"].(string); ok {
				target, resolved, err := resolveRef(schemas, vendored, file, ref)
				if err != nil {
					t.Fatalf("%s: %v", at, err)
				}
				if slices.Contains(quotaIdentities, target) || seen[target] {
					return
				}
				seen[target] = true
				targetFile, _, _ := strings.Cut(target, "#")
				visit(targetFile, target, resolved, seen)
			}
			if props, ok := n["properties"].(map[string]any); ok {
				if n["additionalProperties"] != false {
					t.Errorf("%s: an object open to members it does not name", at)
				}
				for name, p := range props {
					visit(file, at+"/"+name, p, seen)
				}
			}
			for _, k := range []string{"anyOf", "oneOf", "allOf", "items", "then", "else"} {
				if v, ok := n[k]; ok {
					visit(file, at, v, seen)
				}
			}
			if !holdsString(n) {
				return
			}
			checked++
			_, isConst := n["const"]
			_, isEnum := n["enum"]
			format, _ := n["format"].(string)
			if !isConst && !isEnum && !slices.Contains(quotaFormats, format) {
				t.Errorf("%s: a string that may hold free text, a credential or an email", at)
			}
		}
	}
	for _, key := range quotaDocuments {
		file, ptr, _ := strings.Cut(key, "#")
		node, err := getPointer(schemas[file], ptr)
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		visit(file, key, node, map[string]bool{})
	}
	if checked == 0 {
		t.Fatal("checked no string; the walk is broken")
	}
}

// holdsString reports a schema node that admits a string value.
func holdsString(n map[string]any) bool {
	switch ty := n["type"].(type) {
	case string:
		return ty == "string"
	case []any:
		return slices.Contains(ty, any("string"))
	}
	return false
}

// TestQuotaNamesRefuseTextEmailsAndCredentials pins task 1536 through the decoders: a pool or window name that is
// not 1 to 64 lowercase ASCII letters, digits and `_` is refused wherever it is recorded or served.
func TestQuotaNamesRefuseTextEmailsAndCredentials(t *testing.T) {
	bad := []string{
		"owner@example.com", "sk-ant-oat01-AbCdEf", "Five Hour", "five hour", "five-hour", "FIVE_HOUR", "", strings.Repeat("a", 65),
	}
	for _, row := range []struct{ file, ptr string }{
		{"event.stage-run-ended-pools.json", "/payload/limit_windows/0/window"},
		{"event.stage-run-ended-pools.json", "/payload/limit_windows/2/pool"},
		{"event.quota-probed.json", "/payload/windows/0/pool"},
		{"event.quota-probed.json", "/payload/windows/0/window"},
		{"api.quota.json", "/accounts/0/pools/0/pool"},
		{"api.quota.json", "/accounts/0/pools/0/windows/0/window"},
	} {
		ex := exampleNamed(t, row.file)
		dec := decoderFor(t, ex.schema)
		for _, name := range []string{"five_hour", "claude_gpt", strings.Repeat("a", 64)} {
			doc := deepCopy(ex.instance)
			if _, err := setPointer(doc, row.ptr, name); err != nil {
				t.Fatal(err)
			}
			if _, err := dec(mustMarshal(t, doc)); err != nil {
				t.Errorf("%s%s refuses the quota name %q: %v", row.file, row.ptr, name, err)
			}
		}
		for _, name := range bad {
			doc := deepCopy(ex.instance)
			if _, err := setPointer(doc, row.ptr, name); err != nil {
				t.Fatal(err)
			}
			expectReject(t, dec, mustMarshal(t, doc), truncate(name)+" at "+row.file+row.ptr)
		}
	}
}
