// Package dispatch hands committed outbox commands to their side-effect adapters.
package dispatch

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/store"
)

// Once runs one pass: it selects up to limit pending commands due at now, claims
// each through the writer with the attempt it saw, and only after a successful
// claim passes the command and its new attempt to send. A claim that affects no
// row means the selection went stale (G-2f), so nothing is sent for it.
func Once(
	ctx context.Context,
	db *sql.DB,
	now string,
	limit int64,
	claim Claim,
	send func(contract.CommandRecord, int64) error,
) error {
	return pass(ctx, db, now, limit, func(contract.CommandKind) bool { return true }, claim, send)
}

// Claim claims one attempt of a command through the writer and returns the number
// of rows it affected.
type Claim = func(ctx context.Context, id string, seen int64, now string) (int64, error)

// pass is Once over the commands of the kinds wanted: the others stay pending.
func pass(
	ctx context.Context,
	db *sql.DB,
	now string,
	limit int64,
	wanted func(contract.CommandKind) bool,
	claim Claim,
	send func(contract.CommandRecord, int64) error,
) error {
	rows, err := store.New(db).DispatchableCommands(ctx, now, limit)
	if err != nil {
		return fmt.Errorf("dispatch: select: %w", err)
	}
	for _, row := range rows {
		if !wanted(contract.CommandKind(row.Kind)) {
			continue
		}
		command := contract.CommandRecord{
			Schema:        "faro.command.v1",
			ID:            contract.UUID(row.ID),
			Seq:           contract.Seq(row.Seq),
			Kind:          contract.CommandKind(row.Kind),
			CreatedAt:     contract.Timestamp(row.CreatedAt),
			CausedByEvent: contract.UUID(row.CausedByEvent),
		}
		if row.NotBefore.Valid {
			ts := contract.Timestamp(row.NotBefore.String)
			command.NotBefore = &ts
		}
		if row.TaskID.Valid {
			id := contract.UUID(row.TaskID.String)
			command.TaskID = &id
		}
		if row.StageRunID.Valid {
			id := contract.UUID(row.StageRunID.String)
			command.StageRunID = &id
		}
		// Numbers stay verbatim on their way to the adapter.
		payload := json.NewDecoder(strings.NewReader(row.PayloadJson))
		payload.UseNumber()
		if err := payload.Decode(&command.Payload); err != nil {
			return fmt.Errorf("dispatch: command %s payload: %w", row.ID, err)
		}
		claimed, err := claim(ctx, row.ID, row.Attempts, now)
		if err != nil {
			return fmt.Errorf("dispatch: claim %s: %w", row.ID, err)
		}
		if claimed != 1 {
			continue
		}
		if err := send(command, row.Attempts+1); err != nil {
			return fmt.Errorf("dispatch: send %s: %w", row.ID, err)
		}
	}
	return nil
}
