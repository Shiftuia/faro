# 0024 The Unix socket's caller is its owner, found from the connection

## Context
The CLI writes through the Unix socket without a bearer (FR-2). The API contract names the peer scheme as set by the server from the connection, never read from clients. A forged header or a valid bearer from another user must not turn into the owner.

## Decision
- On each accepted connection the daemon reads the peer's effective UID. Only the daemon's own UID acts as the local owner; any other peer gets 403, even with a valid bearer.
- The owner has every permission and the configured human actor (ADR 0031). On a protected route a request that carries an `Authorization` header, empty or repeated included, is judged as a bearer client and refused if it is not exactly one valid bearer; only an absent header acts as the owner. `GET /v1/health` is public and takes no bearer.
- The server removes `X-Faro-Unix-Peer` from each request and sets it from the connection itself.
- The socket is bound under a 0177 umask and left at 0600, in a directory owned by the daemon user and writable by no one else. A stale socket is replaced, a live one or a non-socket refuses the start. The pathname is held by a lock file beside it, Go's unlink-on-close is off, and shutdown removes the path only while it still names the bound socket.
- TCP, only when `server.http_listen` is set and loopback (plaintext HTTP), takes bearer clients alone. It is bound before the socket is replaced, and both stop admitting together on SIGTERM.

## Consequences
Peer credentials are read per platform (SO_PEERCRED, LOCAL_PEERCRED); other systems fail closed. A client that names `FARO_URL` is a remote bearer client for reads; task submission and gate answers always use the socket.

## Status
Active
