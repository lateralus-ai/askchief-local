package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
)

func TestSignThenVerify(t *testing.T) {
	dir := t.TempDir()
	sums := filepath.Join(dir, "SHA256SUMS")
	os.WriteFile(sums, []byte("abc  askchief-bridge-linux-amd64\n"), 0o644)
	_, priv, _ := ed25519.GenerateKey(rand.Reader) // a throwaway key
	pub, err := signFile(sums, base64.StdEncoding.EncodeToString(priv.Seed()))
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyFile(sums, pub); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(sums, []byte("changed\n"), 0o644)
	if err := verifyFile(sums, pub); err == nil {
		t.Fatal("a changed SHA256SUMS verified")
	}
	if _, err := signFile(sums, "not a key"); err == nil {
		t.Fatal("signed with no key")
	}
}

func TestKeygenWritesTheSeedPrivately(t *testing.T) {
	out := filepath.Join(t.TempDir(), "seed")
	if err := makeKey(out); err != nil {
		t.Fatal(err)
	}
	if err := makeKey(out); err == nil {
		t.Fatal("overwrote an existing key")
	}
	if fi, _ := os.Stat(out); fi.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/' {
		t.Fatalf("seed file mode %v", fi.Mode())
	}
}
