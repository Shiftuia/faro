package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/Shiftuia/faro/api"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/ui"
)

// peerHeader is set by the server from the connection and never read from a client.
const peerHeader = "X-Faro-Unix-Peer"

// shutdownGrace bounds how long a stopping server waits for running requests.
const shutdownGrace = 3 * time.Second

// defaultOwnerActor is who a verified same-user peer acts as when the
// configuration names no owner (ADR 0031): unchanged from before the owner
// setting existed.
const defaultOwnerActor contract.ActorName = "local"

// ownerClient is the client a verified same-user peer acts as on the Unix
// socket, under the configured owner actor.
func ownerClient(actor contract.ActorName) contract.ConfigClientsElem {
	return contract.ConfigClientsElem{
		Name:  contract.Key(actor),
		Actor: contract.Actor{Kind: contract.ActorKindHuman, ID: string(actor)},
		May: []contract.ConfigClientsElemMayElem{
			contract.ConfigClientsElemMayElemRead, contract.ConfigClientsElemMayElemSubmit,
			contract.ConfigClientsElemMayElemControl, contract.ConfigClientsElemMayElemAnswerGates,
		},
	}
}

// peerKey carries the outcome of reading a connection's peer credentials.
type peerKey struct{}

type peer struct {
	uid uint32
	err error
}

// unixSocket is a bound Unix listener whose pathname Faro removes itself: the
// automatic unlink of Go would remove whatever file has replaced the socket.
type unixSocket struct {
	*net.UnixListener
	path string
	info fs.FileInfo
}

// remove unlinks the pathname only while it still names the socket this listener
// bound.
func (s *unixSocket) remove() {
	now, err := os.Lstat(s.path)
	if err == nil && os.SameFile(s.info, now) {
		_ = os.Remove(s.path)
	}
}

// listenUnix binds the configured socket with mode 0600 in a private directory.
// A socket nobody listens on is replaced; one with a live listener, or anything
// that is not a socket, is left as it is and refuses the start. The caller holds
// the exclusion for the pathname.
func listenUnix(path string) (*unixSocket, error) {
	if err := requirePrivateDir(filepath.Dir(path)); err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, fmt.Errorf("socket path %s: %w", path, err)
	case info.Mode().Type() != fs.ModeSocket:
		return nil, fmt.Errorf("socket path %s exists and is not a socket", path)
	default:
		conn, err := net.DialTimeout("unix", path, time.Second)
		if err == nil {
			_ = conn.Close()
			return nil, fmt.Errorf("socket %s has a live listener", path)
		}
		if !errors.Is(err, syscall.ECONNREFUSED) {
			return nil, fmt.Errorf("socket %s: %w", path, err)
		}
		if err := os.Remove(path); err != nil {
			return nil, fmt.Errorf("remove stale socket %s: %w", path, err)
		}
	}
	// The mask closes the window between bind and chmod in which others could connect.
	previous := syscall.Umask(0o177)
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	syscall.Umask(previous)
	if err != nil {
		return nil, fmt.Errorf("listen on %s: %w", path, err)
	}
	l.SetUnlinkOnClose(false)
	bound := &unixSocket{UnixListener: l, path: path}
	if bound.info, err = os.Lstat(path); err == nil {
		err = os.Chmod(path, 0o600)
	}
	if err != nil {
		_ = l.Close()
		bound.remove()
		return nil, fmt.Errorf("socket mode of %s: %w", path, err)
	}
	return bound, nil
}

// unixServer serves handler to the socket's peers: a peer of the daemon's own
// user acts as the configured owner actor without a bearer, any other peer is
// refused. The peer's user id is read from the connection when it is accepted.
func unixServer(handler http.Handler, actor contract.ActorName) *http.Server {
	return &http.Server{
		Handler:           ownerOnly(handler, ownerClient(actor)),
		ReadHeaderTimeout: 10 * time.Second,
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			conn, ok := c.(*net.UnixConn)
			if !ok {
				return context.WithValue(ctx, peerKey{}, peer{err: errors.New("not a unix connection")})
			}
			uid, err := unixPeerUID(conn)
			return context.WithValue(ctx, peerKey{}, peer{uid: uid, err: err})
		},
	}
}

func ownerOnly(next http.Handler, client contract.ConfigClientsElem) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Del(peerHeader)
		p, ok := r.Context().Value(peerKey{}).(peer)
		if !ok || p.err != nil || p.uid != uint32(os.Geteuid()) {
			api.Refuse(w, r, contract.ErrorCodeForbidden, "the socket serves only its owner")
			return
		}
		r.Header.Set(peerHeader, strconv.FormatUint(uint64(p.uid), 10))
		next.ServeHTTP(w, r.WithContext(api.WithOwner(r.Context(), client)))
	})
}

// tcpServer serves handler to bearer-token clients only.
func tcpServer(handler http.Handler) *http.Server {
	return &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}
}

// routes serves the reads with the read database, the writes with the writer,
// and the read-only owner screen over the same reads.
func routes(read, write http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /v1/", read)
	mux.Handle("POST /v1/", write)
	mux.Handle("GET /ui/", ui.New(read))
	return mux
}

type bound struct {
	server   *http.Server
	listener net.Listener
	socket   *unixSocket
}

// serveBound runs every server until ctx ends or one fails, then stops admission
// on all of them together and lets admitted requests finish within one shared
// grace period.
func serveBound(ctx context.Context, servers []bound) error {
	failed := make(chan error, len(servers))
	for _, s := range servers {
		go func() { failed <- s.server.Serve(s.listener) }()
	}
	var failure error
	select {
	case <-ctx.Done():
	case failure = <-failed:
	}
	grace, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownGrace)
	defer cancel()
	var stopping sync.WaitGroup
	for _, s := range servers {
		stopping.Go(func() {
			if err := s.server.Shutdown(grace); err != nil {
				_ = s.server.Close()
			}
			if s.socket != nil {
				s.socket.remove()
			}
		})
	}
	stopping.Wait()
	if failure != nil && !errors.Is(failure, http.ErrServerClosed) {
		return failure
	}
	return nil
}

// closeAll releases listeners of a start that did not get to serve.
func closeAll(servers []bound) {
	for _, s := range servers {
		_ = s.listener.Close()
		if s.socket != nil {
			s.socket.remove()
		}
	}
}
