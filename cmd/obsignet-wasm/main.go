//go:build js && wasm

// Command obsignet-wasm is the browser's encryption, compiled to WebAssembly
// so the browser seals and opens exactly as the Gateway does (ADR-0006). It
// sets globalThis.obsignetWasm to the functions below and then waits; the
// typed API in web/src/crypto wraps them.
//
// Each function takes and returns Uint8Arrays and strings. A failure comes
// back as an Error value, not a throw.
package main

import (
	"errors"
	"syscall/js"

	"obsignet/internal/keys"
	"obsignet/internal/passkey"
	"obsignet/internal/protect"
	"obsignet/internal/seal"
	"obsignet/internal/transport"
)

func main() {
	js.Global().Set("obsignetWasm", js.ValueOf(map[string]any{
		"fingerprint": fn(func(args []js.Value) (any, error) {
			return keys.Fingerprint(bytes(args[0])), nil
		}),
		"newHandoff": fn(func(args []js.Value) (any, error) {
			wrapped, secret, err := transport.NewHandoff(bytes(args[0]), args[1].String())
			if err != nil {
				return nil, err
			}
			return map[string]any{"wrapped": array(wrapped), "secret": array(secret)}, nil
		}),
		"wrapRecoveryPhrase": fn(func(args []js.Value) (any, error) {
			return transport.WrapRecoveryPhrases(bytes(args[0]), args[1].String(), args[2].String())
		}),
		"newSecureHandoff": fn(func(args []js.Value) (any, error) {
			sent, secret, err := transport.NewSecureHandoff(bytes(args[0]), args[1].String())
			if err != nil {
				return nil, err
			}
			return map[string]any{"sent": array(sent), "secret": array(secret)}, nil
		}),
		"newPhraseCHandoff": fn(func(args []js.Value) (any, error) {
			encs, sealKeys, err := transport.NewPhraseCHandoff(bytes(args[0]), args[1].String())
			if err != nil {
				return nil, err
			}
			defer sealKeys.Clear()
			joined := append(append(append([]byte(nil), sealKeys.AES...), sealKeys.XChaCha...), sealKeys.Keccak...)
			return map[string]any{"handoff": array(encs), "keys": array(joined)}, nil
		}),
		"openPhraseC": fn(func(args []js.Value) (any, error) {
			joined := bytes(args[0])
			if len(joined) != 2*seal.KeySize+seal.KeccakKeySize {
				return nil, errors.New("obsignet: phrase C keys of the wrong size")
			}
			sealKeys := seal.Keys{AES: joined[:seal.KeySize], XChaCha: joined[seal.KeySize : 2*seal.KeySize], Keccak: joined[2*seal.KeySize:]}
			defer sealKeys.Clear()
			phrase, err := transport.OpenPhraseC(sealKeys, args[1].String(), transport.Download, bytes(args[2]))
			return string(phrase), err
		}),
		"wrapPhraseC": fn(func(args []js.Value) (any, error) {
			return transport.WrapPhraseC(bytes(args[0]), []byte(args[1].String()), args[2].String())
		}),
		"protectHeader": fn(func(args []js.Value) (any, error) {
			suite := uint8(seal.SuiteAESGCMXChaCha)
			if args[0].Bool() { // for a secure Compartment
				suite = seal.SuiteKeccak
			}
			return protect.NewHeader(suite), nil
		}),
		"protectKey": fn(func(args []js.Value) (any, error) {
			return protect.Key(args[0].String(), bytes(args[1]))
		}),
		"protectSeal": fn(func(args []js.Value) (any, error) {
			segments, err := protect.Segments(bytes(args[0]), bytes(args[1]))
			if err != nil {
				return nil, err
			}
			return segments.Seal(uint64(args[2].Float()), bytes(args[3]), args[4].Bool())
		}),
		"protectOpen": fn(func(args []js.Value) (any, error) {
			segments, err := protect.Segments(bytes(args[0]), bytes(args[1]))
			if err != nil {
				return nil, err
			}
			return segments.Open(uint64(args[2].Float()), bytes(args[3]), args[4].Bool())
		}),
		"passkeySeal": fn(func(args []js.Value) (any, error) {
			return passkey.Seal(bytes(args[0]), bytes(args[1]), bytes(args[2]), []byte(args[3].String()))
		}),
		"passkeyOpen": fn(func(args []js.Value) (any, error) {
			phrases, err := passkey.Open(bytes(args[0]), bytes(args[1]), bytes(args[2]), bytes(args[3]))
			return string(phrases), err
		}),
		"sealUploadPart": fn(func(args []js.Value) (any, error) {
			return transport.SealUploadPart(bytes(args[0]), args[1].String(), int64(args[2].Float()), bytes(args[3]))
		}),
		"openDownload": fn(func(args []js.Value) (any, error) {
			return transport.OpenDownload(bytes(args[0]), args[1].String(), args[2].String(), int64(args[3].Float()), bytes(args[4]))
		}),
		"sealRequest": fn(func(args []js.Value) (any, error) {
			return transport.SealRequest(bytes(args[0]), args[1].String(), args[2].String(), args[3].String(), bytes(args[4]))
		}),
		"openResponse": fn(func(args []js.Value) (any, error) {
			return transport.OpenResponse(bytes(args[0]), args[1].String(), args[2].String(), args[3].String(), bytes(args[4]))
		}),
	}))
	select {}
}

// fn exposes body to JavaScript, turning a []byte result into a Uint8Array
// and an error into an Error value.
func fn(body func(args []js.Value) (any, error)) js.Func {
	return js.FuncOf(func(_ js.Value, args []js.Value) any {
		result, err := body(args)
		if err != nil {
			return js.Global().Get("Error").New(err.Error())
		}
		if data, ok := result.([]byte); ok {
			return array(data)
		}
		return result
	})
}

// array copies data into a new Uint8Array.
func array(data []byte) js.Value {
	copied := js.Global().Get("Uint8Array").New(len(data))
	js.CopyBytesToJS(copied, data)
	return copied
}

func bytes(array js.Value) []byte {
	data := make([]byte, array.Length())
	js.CopyBytesToGo(data, array)
	return data
}
