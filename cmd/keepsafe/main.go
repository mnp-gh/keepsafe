// Command keepsafe runs the Keepsafe Gateway.
//
//	keepsafe serve [--insecure-direct] <config.json>
package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"

	"github.com/mnp-gh/keepsafe/internal/config"
	"github.com/mnp-gh/keepsafe/internal/gateway"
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
	log.Printf("Gateway Locked, listening on %s", cfg.Listen)
	log.Fatal(http.ListenAndServe(cfg.Listen, gateway.New().Handler()))
}
