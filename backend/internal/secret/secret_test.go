package secret

import (
	"path/filepath"
	"testing"
)

func TestSealOpen(t *testing.T) {
	kf := filepath.Join(t.TempDir(), "secret.key")
	b, created, err := Open("", kf)
	if err != nil || !created {
		t.Fatal(err, created)
	}
	s, err := b.Seal("my-ha-token")
	if err != nil || s == "my-ha-token" {
		t.Fatal("not sealed")
	}
	p, err := b.Open(s)
	if err != nil || p != "my-ha-token" {
		t.Fatal("roundtrip", p, err)
	}
	b2, created2, err := Open("", kf) // same key from file
	if err != nil || created2 {
		t.Fatal(err)
	}
	if p2, _ := b2.Open(s); p2 != "my-ha-token" {
		t.Fatal("key file reuse")
	}
	other, _, _ := Open("", filepath.Join(t.TempDir(), "k2"))
	if _, err := other.Open(s); err == nil {
		t.Fatal("wrong key must fail")
	}
}
