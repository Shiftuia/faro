package engine

import (
	"maps"
	"reflect"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
)

// faithful returns input in a form json.Marshal cannot alter. Encoding silently
// replaces invalid UTF-8 with U+FFFD, so the original strings are checked first.
// A result body holding such text is emptied: core/task settles the run as
// invalid_output, and the text is neither accepted nor stored. Invalid text
// anywhere else makes the input unreadable (ok is false).
func faithful(input contract.EventRecord) (_ contract.EventRecord, ok bool) {
	if validText(reflect.ValueOf(input)) {
		return input, true
	}
	result, isResult := input.Payload["result"].(map[string]any)
	if input.Kind != contract.EventKindStageRunEnded || !isResult || result["body"] == nil {
		return input, false
	}
	// Clones leave the caller's maps as they were.
	result = maps.Clone(result)
	result["body"] = map[string]any{}
	repaired := input
	repaired.Payload = maps.Clone(input.Payload)
	repaired.Payload["result"] = result
	if !validText(reflect.ValueOf(repaired)) {
		return input, false
	}
	return repaired, true
}

// validText reports whether every string reachable from v, map keys included, is
// valid UTF-8.
func validText(v reflect.Value) bool {
	kind := v.Kind()
	if kind == reflect.String {
		return utf8.ValidString(v.String())
	}
	if kind == reflect.Pointer || kind == reflect.Interface {
		return v.IsNil() || validText(v.Elem())
	}
	if kind == reflect.Struct {
		for i := range v.NumField() {
			if !validText(v.Field(i)) {
				return false
			}
		}
	}
	if kind == reflect.Slice || kind == reflect.Array {
		for i := range v.Len() {
			if !validText(v.Index(i)) {
				return false
			}
		}
	}
	if kind == reflect.Map {
		for entry := v.MapRange(); entry.Next(); {
			if !validText(entry.Key()) || !validText(entry.Value()) {
				return false
			}
		}
	}
	// No other kind holds text.
	return true
}
