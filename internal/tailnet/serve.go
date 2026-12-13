package tailnet

import (
	"context"
	"net/http"
	"os"
	"path/filepath"

	"tailscale.com/tsnet"
)

// Serve joins the tailnet as hostname and serves handler over HTTPS to the
// Owner only. The first start needs a one-time tagged auth key in TS_AUTHKEY;
// the node's identity is then kept in dataDir/tsnet. It returns when ctx ends
// or serving fails.
func Serve(ctx context.Context, dataDir, hostname, ownerLogin string, handler http.Handler) error {
	server := &tsnet.Server{
		Hostname: hostname,
		Dir:      filepath.Join(dataDir, "tsnet"),
		AuthKey:  os.Getenv("TS_AUTHKEY"),
	}
	defer server.Close()

	client, err := server.LocalClient()
	if err != nil {
		return err
	}
	whoIs := func(r *http.Request) (string, error) {
		who, err := client.WhoIs(r.Context(), r.RemoteAddr)
		if err != nil {
			return "", err
		}
		return who.UserProfile.LoginName, nil
	}

	listener, err := server.ListenTLS("tcp", ":443")
	if err != nil {
		return err
	}
	httpServer := &http.Server{Handler: RequireOwner(ownerLogin, whoIs, handler)}
	go func() {
		<-ctx.Done()
		httpServer.Close()
	}()
	if err := httpServer.Serve(listener); err != http.ErrServerClosed {
		return err
	}
	return nil
}
