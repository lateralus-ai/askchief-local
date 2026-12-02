// Command release-sign signs a release's SHA256SUMS for bridges' automatic
// updates (Ask Chief's tooling: a bridge only verifies, with the public key
// built into it, internal/update). The key is a base64 ed25519 seed.
//
//	release-sign -keygen -out FILE     make a key: the seed in FILE (keep it
//	                                   secret), the public key on stdout
//	release-sign -version vX.Y.Z SHA256SUMS
//	                                   sign the release (its tag and SHA256SUMS:
//	                                   update.SignedMessage) with the seed in
//	                                   $BRIDGE_RELEASE_SIGNING_KEY: writes
//	                                   SHA256SUMS.sig, prints the public key
//	release-sign -verify -version vX.Y.Z SHA256SUMS
//	                                   verify SHA256SUMS.sig with the key built
//	                                   into this program (or -public KEY)
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/lateralus-ai/askchief-local/internal/update"
)

func main() {
	keygen := flag.Bool("keygen", false, "make a new key")
	out := flag.String("out", "", "with -keygen: the file the seed is written to")
	verify := flag.Bool("verify", false, "verify instead of signing")
	public := flag.String("public", "", "with -verify: the base64 public key (default: the built-in one)")
	version := flag.String("version", "", "the release's tag (signed with SHA256SUMS)")
	flag.Parse()
	if !*keygen && *version == "" {
		fmt.Fprintln(os.Stderr, "-version is required")
		os.Exit(2)
	}
	switch {
	case *keygen:
		check(makeKey(*out))
	case *verify && flag.NArg() == 1:
		check(verifyFile(flag.Arg(0), *version, *public))
	case flag.NArg() == 1:
		pub, err := signFile(flag.Arg(0), *version, os.Getenv("BRIDGE_RELEASE_SIGNING_KEY"))
		check(err)
		fmt.Println(pub)
	default:
		fmt.Fprintln(os.Stderr, "usage: release-sign -keygen -out FILE | release-sign -version V SHA256SUMS | release-sign -verify -version V SHA256SUMS")
		os.Exit(2)
	}
}

func makeKey(out string) error {
	if out == "" {
		return errors.New("-keygen needs -out FILE")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(base64.StdEncoding.EncodeToString(priv.Seed()) + "\n"); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	fmt.Println(base64.StdEncoding.EncodeToString(pub))
	return nil
}

// signFile writes <file>.sig and returns the public key.
func signFile(path, version, seedB64 string) (string, error) {
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(seedB64))
	if err != nil || len(seed) != ed25519.SeedSize {
		return "", errors.New("BRIDGE_RELEASE_SIGNING_KEY is not a base64 ed25519 seed")
	}
	priv := ed25519.NewKeyFromSeed(seed)
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sig := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, update.SignedMessage(version, data)))
	if err := os.WriteFile(path+".sig", []byte(sig+"\n"), 0o644); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(priv.Public().(ed25519.PublicKey)), nil
}

func verifyFile(path, version, publicB64 string) error {
	key := update.PublicKey()
	if publicB64 != "" {
		raw, err := base64.StdEncoding.DecodeString(publicB64)
		if err != nil || len(raw) != ed25519.PublicKeySize {
			return errors.New("-public is not a base64 ed25519 public key")
		}
		key = raw
	}
	if key == nil {
		return errors.New("no public key: none built in and no -public")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	sig, err := os.ReadFile(path + ".sig")
	if err != nil {
		return err
	}
	return update.VerifySums(key, version, data, sig)
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
