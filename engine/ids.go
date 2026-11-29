package engine

import (
	"crypto/rand"

	"github.com/Shiftuia/faro/contract"
)

// newID returns a fresh UUIDv7 identity for an input (or a row only an input
// names): the engine clock's milliseconds followed by random bits. Everything an
// input derives comes from DerivedIDs instead (FR-27). Identity only; writer seq
// orders.
func (e *Engine) newID() contract.UUID {
	var u [16]byte
	// crypto/rand.Read always fills the slice; it crashes the process rather than fail.
	_, _ = rand.Read(u[6:])
	ms := e.now().UnixMilli()
	for i := range 6 {
		u[i] = byte(ms >> (40 - 8*i))
	}
	u[6] = 0x70 | (u[6] & 0x0f)
	u[8] = 0x80 | (u[8] & 0x3f)
	return formatUUID(u)
}
