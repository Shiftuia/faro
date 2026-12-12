package acceptance_test

import "testing"

// mutateAndDecode sets ptr of an example to raw JSON and decodes it with the example's decoder.
func mutateAndDecode(t *testing.T, file, ptr, raw string) (in any, out any, err error) {
	t.Helper()
	ex := exampleNamed(t, file)
	doc := deepCopy(ex.instance)
	if _, err := getPointer(doc, ptr); err != nil {
		t.Fatalf("%s#%s: %v", file, ptr, err)
	}
	if _, err := setPointer(doc, ptr, mustParseJSON(t, "value", []byte(raw))); err != nil {
		t.Fatal(err)
	}
	data := encodeJSON(doc, "", nil) // keeps the literal spelling of numbers
	v, err := decoderFor(t, ex.schema)(data)
	if err != nil {
		return doc, nil, err
	}
	return doc, mustParseJSON(t, "output", mustMarshal(t, v)), nil
}
