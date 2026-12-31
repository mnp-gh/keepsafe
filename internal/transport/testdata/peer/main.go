// Command peer plays the Gateway's side for web/src/crypto's tests, so the
// browser's WebAssembly is checked against the real Gateway code. Binary data
// goes through stdin and stdout; keys and secrets are hex arguments.
//
//	peer keypair [2]                                      → private keys hex, comma-separated; newline; public keys hex, one after the other
//	peer unwrap-session-secret <private> <identity>       wrapped → secret
//	peer unwrap-recovery-phrase <private> <identity>      wrapped → phrase
//	peer send-phrase-c <private> <identity> <phrase>      handoff → sealed phrase C
//	peer unwrap-phrase-c <private> <identity>             wrapped → phrase C
//	peer open-secure-handoff <private> <identity>         sent → secure transport secret
//	peer seal-protected <password> [2]                   plaintext → protected file, in seal suite 2 with "2"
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
	"strings"

	"obsignet/internal/protect"
	"obsignet/internal/seal"
	"obsignet/internal/transport"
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
		var private []string
		var keys []hpke.PrivateKey
		for range 1 + len(args[1:]) {
			key, err := hpke.MLKEM768X25519().GenerateKey()
			check(err)
			stored, err := key.Bytes()
			check(err)
			private, keys = append(private, hex.EncodeToString(stored)), append(keys, key)
		}
		fmt.Printf("%s\n%x\n", strings.Join(private, ","), transport.PublicKeys(keys))
		return
	case "unwrap-session-secret":
		out, err = transport.OpenHandoff(privateKeys(args[1]), stdin, args[2])
		check(err)
	case "unwrap-recovery-phrase":
		out, err = transport.UnwrapRecoveryPhrases(privateKeys(args[1]), stdin, args[2])
		check(err)
	case "send-phrase-c":
		keys, err := transport.ReceivePhraseCHandoff(privateKeys(args[1]), stdin, args[2])
		check(err)
		out, err = transport.SealPhraseC(keys, args[2], transport.Download, []byte(args[3]))
		check(err)
	case "open-secure-handoff":
		out, err = transport.OpenSecureHandoff(privateKeys(args[1]), stdin, args[2])
		check(err)
	case "unwrap-phrase-c":
		out, err = transport.UnwrapPhraseC(privateKeys(args[1]), stdin, args[2])
		check(err)
	case "seal-protected":
		suite := uint8(seal.SuiteAESGCMXChaCha)
		if len(args) > 2 && args[2] == "2" {
			suite = seal.SuiteKeccak
		}
		header := protect.NewHeader(suite)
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

// privateKeys reads comma-separated private keys, as keypair prints them.
func privateKeys(list string) []hpke.PrivateKey {
	var keys []hpke.PrivateKey
	for _, each := range strings.Split(list, ",") {
		key, err := hpke.MLKEM768X25519().NewPrivateKey(unhex(each))
		check(err)
		keys = append(keys, key)
	}
	return keys
}
