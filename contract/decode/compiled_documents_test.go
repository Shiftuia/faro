package decode

import (
	"io/fs"
	"reflect"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contracts"
)

// The compiler receives each embedded schema file as it is, apart from its document identity.
func TestSchemaDocumentsAreTheEmbeddedFilesVerbatim(t *testing.T) {
	docs := SchemaDocuments()
	entries, err := fs.ReadDir(contracts.Faro, ".")
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, e := range entries {
		if !isFaroSchemaFile(e.Name()) {
			continue
		}
		seen++
		raw, err := fs.ReadFile(contracts.Faro, e.Name())
		if err != nil {
			t.Fatal(err)
		}
		want, err := parseStrictObject(raw, DefaultMaxMessageBytes)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := docs[e.Name()].(map[string]any)
		if got == nil {
			t.Errorf("%s is not among the compiled documents", e.Name())
			continue
		}
		if id, _ := got["$id"].(string); !strings.HasSuffix(id, "/"+e.Name()) {
			t.Errorf("%s compiled under $id %q", e.Name(), id)
		}
		delete(got, "$id")
		delete(want, "$id")
		if !reflect.DeepEqual(got, want) {
			t.Errorf("the decoder compiles %s differently from the embedded file", e.Name())
		}
	}
	if seen != len(docs) {
		t.Errorf("%d compiled documents, %d embedded schema files", len(docs), seen)
	}
}
