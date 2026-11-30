//go:build !linux && !darwin

package main

import (
	"errors"
	"net"
)

// peerUID fails closed: no other system's peer credentials are read.
func peerUID(*net.UnixConn) (uint32, error) {
	return 0, errors.New("faro: peer credentials are not supported on this system")
}
