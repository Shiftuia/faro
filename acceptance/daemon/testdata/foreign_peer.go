package main

import (
	"net"
	"os"
)

// This file is added only to the acceptance build. The real listener, auth
// decision and router still run in the child. A different UID works even as root.
func init() {
	unixPeerUID = func(*net.UnixConn) (uint32, error) {
		return uint32(os.Geteuid()) ^ 1, nil
	}
}
