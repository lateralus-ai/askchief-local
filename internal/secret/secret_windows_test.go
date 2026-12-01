//go:build windows

package secret

import "testing"

func TestDPAPIRoundTrip(t *testing.T) {
	roundTrip(t) // user scope, as the setup
	UseMachineScope()
	roundTrip(t) // machine scope, as the service
}

func roundTrip(t *testing.T) {
	if !Available() {
		t.Fatal("DPAPI should be available on Windows")
	}
	p, err := Protect("s3cret-Pässword")
	if err != nil {
		t.Fatal(err)
	}
	if p == "s3cret-Pässword" {
		t.Fatal("not protected")
	}
	got, err := Unprotect(p)
	if err != nil || got != "s3cret-Pässword" {
		t.Fatalf("got %q (%v)", got, err)
	}
	if _, err := Unprotect("bm90IGRwYXBp"); err == nil {
		t.Fatal("garbage was decrypted")
	}
}
