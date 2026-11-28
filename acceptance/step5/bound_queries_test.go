package step5_test

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/Shiftuia/faro/store"
)

// Exercise lookups from both SQL catalogs through the production store. A second
// key distinguishes a bound WHERE clause from a query that always returns one row.
func TestBoundLookups(t *testing.T) {
	reader, writer := database(t)
	writeTx(t, writer, func(tx *sql.Tx) {
		seedWorkType(t, tx)
		task(t, tx, 10, "queued", nil)
		task(t, tx, 11, "blocked", nil)
		exec(t, tx, `INSERT INTO hostres_cursor(host_id, instance_id, seq, updated_at)
			VALUES('first',?,91,?), ('second',?,37,?)`, id(20), at, id(21), at)
	})
	check(t, store.ReadTx(t.Context(), reader, func(tx *sql.Tx) error {
		ctx, q := t.Context(), store.New(tx)
		for _, task := range []struct {
			n     int
			state string
		}{{11, "blocked"}, {10, "queued"}} {
			row, err := q.GetTask(ctx, id(task.n))
			check(t, err)
			equal(t, string(row.ID), id(task.n))
			equal(t, string(row.State), task.state)
			equal(t, string(row.WorkTypeName), "research")
		}
		if _, err := q.GetTask(ctx, id(99)); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("GetTask for missing ID: got %v, want ErrNoRows", err)
		}
		cursor, err := q.HostresCursor(ctx, "second")
		check(t, err)
		equal(t, string(cursor.InstanceID), id(21))
		equal(t, int64(cursor.Seq), int64(37))
		if _, err := q.HostresCursor(ctx, "missing"); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("HostresCursor for missing host: got %v, want ErrNoRows", err)
		}
		return nil
	}))
}

// A requeued command retains its attempt counter. Both commands are eligible
// and have the same counter, so the command ID and observed attempt each matter.
func TestBoundClaimParameters(t *testing.T) {
	reader, writer := database(t)
	writeTx(t, writer, func(tx *sql.Tx) {
		seedWorkType(t, tx)
		command(t, tx, 30, at)
		command(t, tx, 31, at)
		exec(t, tx, "UPDATE outbox SET attempts=2")
	})
	writeTx(t, writer, func(tx *sql.Tx) {
		q := store.New(tx)
		n, err := q.ClaimCommandAttempt(t.Context(), id(31), 1, wireHalf)
		check(t, err)
		equal(t, n, int64(0))
		n, err = q.ClaimCommandAttempt(t.Context(), id(31), 2, wireHalf)
		check(t, err)
		equal(t, n, int64(1))
	})
	assertCommand(t, reader, id(30), "pending", 2, sql.NullString{})
	assertCommand(t, reader, id(31), "dispatched", 3, sql.NullString{String: half, Valid: true})
}
