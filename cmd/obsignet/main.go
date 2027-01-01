// Command obsignet runs the Obsignet Gateway.
//
//	obsignet init  <config.json>
//	obsignet serve <config.json>
//	obsignet login <config.json>
//	obsignet login mirror <config.json>
//	obsignet restore <config.json>
//	obsignet restore account <id|telegram> <config.json>
//	obsignet unlock <config.json>
//	obsignet lock  <config.json>
//	obsignet fingerprint <config.json>
//	obsignet unlock-key rotate <config.json>
//	obsignet health <config.json>
package main

import (
	"fmt"
	"log"
	"os"

	"obsignet/internal/config"
	"obsignet/internal/guard"
)

const usage = `usage:
  obsignet init  <config.json>
  obsignet serve <config.json>
  obsignet login <config.json>
  obsignet login mirror <config.json>
  obsignet login account <id> <config.json>
  obsignet restore <config.json>
  obsignet restore account <id|telegram> <config.json>
  obsignet unlock <config.json>
  obsignet lock  <config.json>
  obsignet migrate <config.json>
  obsignet key-c <config.json>
  obsignet open-secure <config.json>
  obsignet close-secure <config.json>
  obsignet fingerprint <config.json>
  obsignet unlock-key rotate <config.json>
  obsignet health <config.json>`

func commands(accountID string) map[string]func(config.Config) error {
	return map[string]func(config.Config) error{
		"init":              initDrive,
		"serve":             serve,
		"login":             func(cfg config.Config) error { return login(cfg, newStorage) },
		"login mirror":      func(cfg config.Config) error { return login(cfg, newMirror) },
		"login account":     func(cfg config.Config) error { return loginAccount(cfg, accountID) },
		"restore":           restore,
		"restore account":   func(cfg config.Config) error { return restoreAccount(cfg, accountID) },
		"unlock":            unlock,
		"lock":              lock,
		"migrate":           migrate,
		"key-c":             keyC,
		"open-secure":       openSecure,
		"close-secure":      func(cfg config.Config) error { return post(cfg, "/secure/close", nil, "Secure Compartments closed") },
		"fingerprint":       fingerprint,
		"unlock-key rotate": rotateUnlockKey,
		"health":            func(cfg config.Config) error { return health(cfg.Listen) },
	}
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	command, args := os.Args[1], os.Args[2:]
	if command == "unlock-key" && len(args) > 0 && args[0] == "rotate" {
		command, args = "unlock-key rotate", args[1:]
	}
	if command == "login" && len(args) > 0 && args[0] == "mirror" {
		command, args = "login mirror", args[1:]
	}
	var accountID string
	if (command == "login" || command == "restore") && len(args) > 1 && args[0] == "account" {
		command, accountID, args = command+" account", args[1], args[2:]
	}
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if err := guard.DisableDumps(); err != nil {
		log.Fatal(err)
	}
	cfg, err := config.Load(args[0])
	if err != nil {
		log.Fatal(err)
	}
	run, ok := commands(accountID)[command]
	if !ok {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if err := run(cfg); err != nil {
		log.Fatal(err)
	}
}
