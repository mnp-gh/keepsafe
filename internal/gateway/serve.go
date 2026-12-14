package gateway

import (
	"context"
	"net"
	"net/http"
)

// Serve serves handler as plain HTTP on listener, for the reverse proxy in
// front of the Gateway to reach. It returns when ctx ends or serving fails.
func Serve(ctx context.Context, listener net.Listener, handler http.Handler) error {
	server := &http.Server{Handler: handler}
	go func() {
		<-ctx.Done()
		server.Close()
	}()
	if err := server.Serve(listener); err != http.ErrServerClosed {
		return err
	}
	return nil
}
