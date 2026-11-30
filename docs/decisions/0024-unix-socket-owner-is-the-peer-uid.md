# 0024 The Unix socket's caller is its owner, found from the connection

## Context
The CLI writes through the Unix socket without a bearer (FR-2). The API contract names the peer scheme as set by the server from the connection, never read from clients. A forged header or a valid bearer from another user must not turn into the owner.

## Decision
- On each accepted connection the daemon reads the peer's effective UID. Only the daemon's own UID acts as the local owner; any other peer gets 403, even with a valid bearer.
- The owner has every permission and the actor `human` `local`. A request that carries an `Authorization` header is always judged as a bearer client, never as the owner.
- The server removes `X-Faro-Unix-Peer` from each request and sets it from the connection itself.
- The socket is bound under a 0177 umask and left at 0600. A stale socket is replaced, a live one or a non-socket refuses the start.
- TCP, only when `server.http_listen` is set, takes bearer clients alone.

## Consequences
Peer credentials are read per platform (SO_PEERCRED, LOCAL_PEERCRED); other systems fail closed. A client that names `FARO_URL` is a remote bearer client.

## Status
Active
