package gateway

import (
	"context"
	"net"
	"net/http"
	"time"
)

// shutdownGrace is how long Serve waits for requests in flight once ctx
// ends, inside the container's stop_grace_period of 30 s (#197).
const shutdownGrace = 25 * time.Second

// The server's timeouts (#210): a request's headers must arrive within
// readHeaderTimeout and its whole body, such as one Upload Part, within
// readTimeout; an idle keep-alive connection closes after idleTimeout.
// There is no write timeout, so a slow download isn't cut off.
const (
	readHeaderTimeout = 10 * time.Second
	readTimeout       = 5 * time.Minute
	idleTimeout       = 2 * time.Minute
)

// Serve serves handler as plain HTTP on listener, for the reverse proxy in
// front of the Gateway to reach. When ctx ends it stops taking requests and
// returns once those in flight finish, or after shutdownGrace closes them.
func Serve(ctx context.Context, listener net.Listener, handler http.Handler) error {
	return serveFor(ctx, listener, handler, shutdownGrace)
}

func serveFor(ctx context.Context, listener net.Listener, handler http.Handler, grace time.Duration) error {
	server := &http.Server{Handler: handler, ReadHeaderTimeout: readHeaderTimeout, ReadTimeout: readTimeout, IdleTimeout: idleTimeout}
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		<-ctx.Done()
		deadline, cancel := context.WithTimeout(context.Background(), grace)
		defer cancel()
		if server.Shutdown(deadline) != nil {
			server.Close()
		}
	}()
	if err := server.Serve(listener); err != http.ErrServerClosed {
		return err
	}
	<-drained
	return nil
}
