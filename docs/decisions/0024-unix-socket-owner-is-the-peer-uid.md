# 0024 The Unix socket's caller is its owner by peer UID

## Context
The local owner needs authenticated CLI writes without a bearer file, and a forged header or another user's bearer must not become the owner.

## Decision
The daemon reads each connection's peer effective UID from the kernel; only its own UID acts as the owner, under the actor name from config. A request that carries an `Authorization` header is judged as a bearer client. The server sets the peer marker from the connection, never from the request.

## Why not the alternative
A caller-supplied header or a token file cannot establish ownership; the kernel's peer credential can.
