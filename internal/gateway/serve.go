package gateway

import (
	"context"
	"net"
	"net/http"
	"time"
)

const shutdownGrace = 25 * time.Second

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
