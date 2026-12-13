// Command keepsafe runs the Keepsafe Gateway.
//
//	keepsafe serve [--insecure-direct] <config.json>
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"

	"github.com/mnp-gh/keepsafe/internal/config"
	"github.com/mnp-gh/keepsafe/internal/gateway"
	"github.com/mnp-gh/keepsafe/internal/tailnet"
)

func main() {
	if len(os.Args) < 2 || os.Args[1] != "serve" {
		fmt.Fprintln(os.Stderr, "usage: keepsafe serve [--insecure-direct] <config.json>")
		os.Exit(2)
	}
	flags := flag.NewFlagSet("serve", flag.ExitOnError)
	insecureDirect := flags.Bool("insecure-direct", false, "development only: allow Telegram traffic without the SOCKS5 proxy")
	flags.Parse(os.Args[2:])
	if flags.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: keepsafe serve [--insecure-direct] <config.json>")
		os.Exit(2)
	}

	cfg, err := config.Load(flags.Arg(0), *insecureDirect)
	if err != nil {
		log.Fatal(err)
	}
	if err := cfg.PrepareDataDir(); err != nil {
		log.Fatal(err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	log.Printf("Gateway Locked, joining the tailnet as %s", cfg.Hostname)
	if err := tailnet.Serve(ctx, cfg.DataDir, cfg.Hostname, cfg.OwnerLogin, gateway.New().Handler()); err != nil {
		log.Fatal(err)
	}
}
