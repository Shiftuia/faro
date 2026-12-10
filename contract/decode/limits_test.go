package decode

import (
	"fmt"
	"strconv"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

func TestCheckTimeoutLimitIsTheRepoContractSchemasMaximum(t *testing.T) {
	doc := SchemaDocuments()["repo-contract.v1.json"].(map[string]any)
	node := doc
	for _, key := range []string{"$defs", "dev_settings", "properties", "check", "properties", "timeout_s"} {
		node = node[key].(map[string]any)
	}
	if got, want := fmt.Sprint(node["maximum"]), strconv.Itoa(contract.MaxCheckTimeoutS); got != want {
		t.Errorf("schema maximum %s, contract.MaxCheckTimeoutS %s, want equal", got, want)
	}
}
