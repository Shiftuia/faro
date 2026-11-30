package decode

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	"github.com/Shiftuia/faro/contract"
)

var brokerRefType = reflect.TypeFor[contract.BrokerRef]()

// keepBrokerRefs sets every broker reference in dst to the bytes raw spells it
// with: the reference is its adapter's own document, so decoding must not respell
// it. raw has already passed the strict parser and the schema, and dst was
// populated from it.
func keepBrokerRefs(dst reflect.Value, raw json.RawMessage) error {
	if !holdsBrokerRef(dst.Type(), map[reflect.Type]bool{}) || string(raw) == "null" {
		return nil
	}
	if dst.Type() == brokerRefType {
		dst.SetBytes(append([]byte(nil), raw...))
		return nil
	}
	if dst.Kind() == reflect.Pointer {
		if dst.IsNil() {
			return nil
		}
		return keepBrokerRefs(dst.Elem(), raw)
	}
	if dst.Kind() == reflect.Slice {
		var elements []json.RawMessage
		if err := json.Unmarshal(raw, &elements); err != nil {
			return fmt.Errorf("unreadable %s: %w", dst.Type(), err)
		}
		for i := range min(dst.Len(), len(elements)) {
			if err := keepBrokerRefs(dst.Index(i), elements[i]); err != nil {
				return err
			}
		}
		return nil
	}
	if dst.Kind() != reflect.Struct {
		// No schema keys references by name, and one left empty would be lost.
		return fmt.Errorf("cannot keep the broker references of %s", dst.Type())
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(raw, &members); err != nil {
		return fmt.Errorf("unreadable %s: %w", dst.Type(), err)
	}
	for i := range dst.Type().NumField() {
		name, _, _ := strings.Cut(dst.Type().Field(i).Tag.Get("json"), ",")
		if member, ok := members[name]; name != "" && name != "-" && ok {
			if err := keepBrokerRefs(dst.Field(i), member); err != nil {
				return err
			}
		}
	}
	return nil
}

// holdsBrokerRef reports whether a value of type t can hold a typed reference.
func holdsBrokerRef(t reflect.Type, seen map[reflect.Type]bool) bool {
	if t == brokerRefType {
		return true
	}
	if seen[t] {
		return false
	}
	seen[t] = true
	if k := t.Kind(); k == reflect.Pointer || k == reflect.Slice || k == reflect.Map {
		return holdsBrokerRef(t.Elem(), seen)
	}
	if t.Kind() == reflect.Struct {
		for i := range t.NumField() {
			if holdsBrokerRef(t.Field(i).Type, seen) {
				return true
			}
		}
	}
	return false
}
