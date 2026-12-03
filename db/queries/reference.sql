-- Reference data (INV-23): engine.ApplyConfig registers these rows inside the writer's
-- config.applied transaction; the read-backs let it diff the build's vocabulary against what is
-- already registered, and let Submit refuse an unregistered failure class or routing key before
-- any event the attempt would otherwise record. sqlc (engine: sqlite).

-- name: RefEventKinds :many
SELECT value FROM ref_event_kinds;

-- name: InsertRefEventKind :exec
INSERT INTO ref_event_kinds (value, origin, added_seq) VALUES (sqlc.arg(value), sqlc.arg(origin), sqlc.arg(added_seq));

-- name: RefAlertKinds :many
SELECT value FROM ref_alert_kinds;

-- name: InsertRefAlertKind :exec
INSERT INTO ref_alert_kinds (value, origin, added_seq) VALUES (sqlc.arg(value), sqlc.arg(origin), sqlc.arg(added_seq));

-- name: RefStageKinds :many
SELECT value FROM ref_stage_kinds;

-- name: InsertRefStageKind :exec
INSERT INTO ref_stage_kinds (value, origin, added_seq) VALUES (sqlc.arg(value), sqlc.arg(origin), sqlc.arg(added_seq));

-- name: RefFailureClasses :many
SELECT value FROM ref_failure_classes;

-- name: InsertRefFailureClass :exec
INSERT INTO ref_failure_classes (value, origin, added_seq) VALUES (sqlc.arg(value), sqlc.arg(origin), sqlc.arg(added_seq));

-- name: RefCLIs :many
SELECT value FROM ref_clis;

-- name: InsertRefCLI :exec
INSERT INTO ref_clis (value, origin, added_seq) VALUES (sqlc.arg(value), sqlc.arg(origin), sqlc.arg(added_seq));

-- name: RefEfforts :many
SELECT value FROM ref_efforts;

-- name: InsertRefEffort :exec
INSERT INTO ref_efforts (value, origin, added_seq) VALUES (sqlc.arg(value), sqlc.arg(origin), sqlc.arg(added_seq));

-- name: RefOutcomeCodes :many
SELECT value FROM ref_outcome_codes;

-- name: InsertRefOutcomeCode :exec
INSERT INTO ref_outcome_codes (value, origin, added_seq) VALUES (sqlc.arg(value), sqlc.arg(origin), sqlc.arg(added_seq));

-- name: ResultSchemaDigests :many
SELECT id, sha256 FROM result_schemas;

-- name: ResultSchemaByID :one
SELECT id, sha256, schema_json FROM result_schemas WHERE id = sqlc.arg(id);

-- name: InsertResultSchema :exec
INSERT INTO result_schemas (id, sha256, schema_json, origin, added_seq)
VALUES (sqlc.arg(id), sqlc.arg(sha256), sqlc.arg(schema_json), sqlc.arg(origin), sqlc.arg(added_seq));

-- name: InsertResultRoutingKey :exec
INSERT INTO result_routing_keys (schema_id, key) VALUES (sqlc.arg(schema_id), sqlc.arg(key));

-- name: FailureClassRegistered :one
SELECT EXISTS (SELECT 1 FROM ref_failure_classes WHERE value = sqlc.arg(value)) AS found;

-- name: ResultRoutingKeyRegistered :one
SELECT EXISTS (SELECT 1 FROM result_routing_keys WHERE schema_id = sqlc.arg(schema_id) AND key = sqlc.arg(key)) AS found;
