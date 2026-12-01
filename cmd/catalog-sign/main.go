// Command catalog-sign signs a detection catalog for the relay to serve
// (Ask Chief's tooling; a bridge only verifies). The signing key is a base64
// ed25519 seed read from a file that never leaves Ask Chief.
//
//	catalog-sign -key FILE -key-id ID catalog.json > signed.json
package main

import (
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/lateralus-ai/askchief-local/internal/catalog"
)

func main() {
	keyFile := flag.String("key", "", "file holding the base64 ed25519 seed")
	keyID := flag.String("key-id", "", "the key's id, as the bridge's trusted keys name it")
	flag.Parse()
	if *keyFile == "" || *keyID == "" || flag.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: catalog-sign -key FILE -key-id ID catalog.json")
		os.Exit(2)
	}
	raw, err := os.ReadFile(*keyFile)
	check(err)
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	check(err)
	payload, err := os.ReadFile(flag.Arg(0))
	check(err)
	env, err := catalog.Sign(*keyID, seed, payload)
	check(err)
	check(json.NewEncoder(os.Stdout).Encode(env))
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
