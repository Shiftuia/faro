package main

// unixPeerUID reports the effective user id of the process on the other end of an
// accepted Unix connection, as func(*net.UnixConn) (uint32, error). It is a
// variable so that an acceptance build can stand a different user in below the
// authorization decision.
var unixPeerUID = peerUID
