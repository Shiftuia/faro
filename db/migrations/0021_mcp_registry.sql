-- A task names entries of the MCP registry in `mcp` (ADR 0038); stored specs named their servers inline in
-- `mcp_servers`. The elements keep their shape and their redacted tokens, so only the key is renamed, in the task row
-- and in the task.submitted event that carries the same spec. submit_sha256 hashes what the caller sent and stays.
UPDATE tasks
SET spec_json = json_remove(json_set(spec_json, '$.mcp', json_extract(spec_json, '$.mcp_servers')), '$.mcp_servers')
WHERE json_type(spec_json, '$.mcp_servers') IS NOT NULL;

UPDATE events
SET payload_json = json_remove(
  json_set(payload_json, '$.spec.mcp', json_extract(payload_json, '$.spec.mcp_servers')), '$.spec.mcp_servers')
WHERE kind = 'task.submitted'
  AND json_type(payload_json, '$.spec.mcp_servers') IS NOT NULL;
