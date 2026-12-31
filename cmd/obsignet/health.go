package main

import (
	"fmt"
	"net"
	"net/http"
	"time"
)

// health asks the Gateway's own HTTP listener for a page, for Docker's
// healthcheck (the image is distroless, so there's no curl). Any answer
// below 500 counts, a login refusal included: the server is up and serving.
func health(listen string) error {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return err
	}
	if ip := net.ParseIP(host); host == "" || ip != nil && ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	client := &http.Client{Timeout: 5 * time.Second}
	response, err := client.Get("http://" + net.JoinHostPort(host, port) + "/")
	if err != nil {
		return err
	}
	response.Body.Close()
	if response.StatusCode >= 500 {
		return fmt.Errorf("the Gateway answered %s", response.Status)
	}
	return nil
}
