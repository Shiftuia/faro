package podman

import (
	"context"
	"io"
	"net"
	"net/http"
	"slices"
)

// ModelProxy is the trusted allowlisting proxy a container's Unix socket
// reaches instead of a network (ADR 0026): it tunnels only an exact HTTPS
// CONNECT to one of allowed on port 443, over dial, and refuses anything
// else, a forward request and a malformed CONNECT target included, before
// ever calling dial.
func ModelProxy(allowed []string, dial func(ctx context.Context, network, address string) (net.Conn, error)) http.Handler {
	return &modelProxy{allowed: slices.Clone(allowed), dial: dial}
}

type modelProxy struct {
	allowed []string
	dial    func(ctx context.Context, network, address string) (net.Conn, error)
}

func (p *modelProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	address, ok := p.approved(r)
	if !ok {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "proxying unsupported", http.StatusInternalServerError)
		return
	}
	client, buffered, err := hijacker.Hijack()
	if err != nil {
		return
	}
	defer func() { _ = client.Close() }()
	upstream, err := p.dial(r.Context(), "tcp", address)
	if err != nil {
		_, _ = io.WriteString(client, "HTTP/1.1 502 Bad Gateway\r\n\r\n")
		return
	}
	defer func() { _ = upstream.Close() }()
	if _, err := io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	// Either direction ending, by EOF or error, ends the tunnel: both sides are
	// closed at once, so the other direction's copy unblocks instead of
	// waiting forever on a peer that never sends its own EOF.
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() { _ = client.Close() }()
		defer func() { _ = upstream.Close() }()
		// buffered.Reader may already hold bytes the server's own read buffered
		// past the CONNECT request's headers: drained first, then the raw
		// connection, so nothing the client sent early is lost.
		_, _ = io.Copy(upstream, buffered.Reader)
	}()
	_, _ = io.Copy(client, upstream)
	_ = client.Close()
	_ = upstream.Close()
	<-done
}

// approved reports the exact model or OAuth authority a CONNECT request names,
// only when the request is a CONNECT with no path, query, fragment, opaque or
// userinfo component and names an exact allowed host on port 443.
func (p *modelProxy) approved(r *http.Request) (string, bool) {
	if r.Method != http.MethodConnect {
		return "", false
	}
	u := r.URL
	if u == nil || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return "", false
	}
	host, port, err := net.SplitHostPort(u.Host)
	if err != nil || port != "443" || !slices.Contains(p.allowed, host) {
		return "", false
	}
	return u.Host, true
}
