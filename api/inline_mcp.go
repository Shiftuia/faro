package api

import (
	"bytes"
	"encoding/json"

	"github.com/Shiftuia/faro/contract/decode"
)

// renameInlineMCP reads the old top-level member mcp_servers of a task spec as mcp.
// shortcut: temporary (ADR 0038), for video-studio's adapters/faro_agent_runner.py, which still sends the old key;
// delete this file, its call in specOf and its test once that caller sends mcp.
func renameInlineMCP(body []byte) ([]byte, error) {
	var members map[string]json.RawMessage
	// A body that is no strict JSON object is left for the decoder to refuse as it is: rewriting it could hide a
	// repeated member.
	if _, err := decode.Object(body); err != nil || json.Unmarshal(body, &members) != nil {
		return body, nil
	}
	servers, old := members["mcp_servers"]
	if !old {
		return body, nil
	}
	if _, both := members["mcp"]; both {
		return nil, invalidAt("", "a task names its MCP servers in mcp, not also in mcp_servers")
	}
	members["mcp"] = servers
	delete(members, "mcp_servers")
	var out bytes.Buffer
	// Escaping HTML would grow the brief past what the caller sent.
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(members); err != nil {
		return nil, invalid(err)
	}
	return out.Bytes(), nil
}
