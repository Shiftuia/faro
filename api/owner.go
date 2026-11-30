package api

import (
	"context"
	"net/http"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
)

type ownerKey struct{}

// WithOwner marks ctx as the request of a verified local owner, who acts as client
// without a bearer token. Only the process that checked the connection's peer
// may call it; nothing a caller sends can.
func WithOwner(ctx context.Context, client contract.ConfigClientsElem) context.Context {
	return context.WithValue(ctx, ownerKey{}, client)
}

// Refuse answers with a typed error, the way a handler of this package does.
func Refuse(w http.ResponseWriter, r *http.Request, code contract.ErrorCode, detail string) {
	fail(w, r, &engine.Refusal{Code: code, Detail: detail})
}

// caller names who sent r: the client of its bearer token, or the local owner
// when the request carries no Authorization header at all. A header that is
// empty, repeated or matches no client is never replaced by the owner.
func caller(r *http.Request, clients []contract.ConfigClientsElem) (contract.ConfigClientsElem, bool) {
	values, present := r.Header["Authorization"]
	if !present {
		owner, ok := r.Context().Value(ownerKey{}).(contract.ConfigClientsElem)
		return owner, ok
	}
	if len(values) != 1 {
		return contract.ConfigClientsElem{}, false
	}
	return authenticate(clients, values[0])
}
