// Command peer plays the Gateway's side for web/src/crypto's tests, so the
// browser's WebAssembly is checked against the real Gateway code. Binary data
// goes through stdin and stdout; keys and secrets are hex arguments.
//
//	peer keypair                                          → private key hex, newline, public key hex
//	peer unwrap-session-secret <private> <identity>       wrapped → secret
//	peer unwrap-recovery-phrase <private> <identity>      wrapped → phrase
//	peer seal-protected <password>                       plaintext → protected file
//	peer open-protected <password>                       protected file → plaintext
//	peer open-upload-part <secret> <upload> <offset>      sealed → plaintext
//	peer seal-download <secret> <path> <version> <start>  plaintext → sealed
//	peer open-request <secret> <request> <method> <path>  sealed → plaintext
//	peer seal-response <secret> <request> <method> <path> plaintext → sealed
package main

import (
	"crypto/hpke"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"os"
	"strconv"

	"keepsafe/internal/protect"
	"keepsafe/internal/transport"
)

func main() {
	args := os.Args[1:]
	stdin, err := io.ReadAll(os.Stdin)
	if err != nil {
		log.Fatal(err)
	}
	var out []byte
	switch args[0] {
	case "keypair":
		key, err := hpke.MLKEM768X25519().GenerateKey()
		check(err)
		private, err := key.Bytes()
		check(err)
		fmt.Printf("%x\n%x\n", private, key.PublicKey().Bytes())
		return
	case "unwrap-session-secret":
		key, err := hpke.MLKEM768X25519().NewPrivateKey(unhex(args[1]))
		check(err)
		out, err = transport.Unwrap(key, stdin, args[2])
		check(err)
	case "unwrap-recovery-phrase":
		key, err := hpke.MLKEM768X25519().NewPrivateKey(unhex(args[1]))
		check(err)
		phrase, err := transport.UnwrapRecoveryPhrase(key, stdin, args[2])
		check(err)
		out = []byte(phrase)
	case "seal-protected":
		header := protect.NewHeader()
		key, err := protect.Key(args[1], header)
		check(err)
		segments, err := protect.Segments(key, header)
		check(err)
		sealed, err := segments.Seal(0, stdin, true)
		check(err)
		out = append(header, sealed...)
	case "open-protected":
		key, err := protect.Key(args[1], stdin)
		check(err)
		segments, err := protect.Segments(key, stdin)
		check(err)
		out, err = segments.Open(0, stdin[protect.HeaderSize:], true)
		check(err)
	case "open-upload-part":
		out, err = transport.OpenUploadPart(unhex(args[1]), args[2], number(args[3]), stdin)
		check(err)
	case "seal-download":
		writer, err := transport.SealDownload(os.Stdout, unhex(args[1]), args[2], args[3], number(args[4]))
		check(err)
		writer.Write(stdin)
		check(writer.Close())
		return
	case "open-request":
		out, err = transport.OpenRequest(unhex(args[1]), args[2], args[3], args[4], stdin)
		check(err)
	case "seal-response":
		out, err = transport.SealResponse(unhex(args[1]), args[2], args[3], args[4], stdin)
		check(err)
	default:
		log.Fatalf("unknown command %q", args[0])
	}
	os.Stdout.Write(out)
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func unhex(s string) []byte {
	data, err := hex.DecodeString(s)
	check(err)
	return data
}

func number(s string) int64 {
	n, err := strconv.ParseInt(s, 10, 64)
	check(err)
	return n
}
