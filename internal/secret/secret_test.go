package secret

import (
	"strings"
	"testing"
)

func testBox(t *testing.T) *Box {
	t.Helper()
	b, err := FromHex("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRoundtrip(t *testing.T) {
	b := testBox(t)
	for _, v := range []string{"", "x", "s3cr3t-value with spaces\nand newline", strings.Repeat("long", 1000)} {
		c, err := b.Encrypt(v)
		if err != nil {
			t.Fatal(err)
		}
		if len(v) > 8 && strings.Contains(c, v) {
			t.Fatalf("plaintext visible in %q", c)
		}
		back, err := b.Decrypt(c)
		if err != nil || back != v {
			t.Fatalf("roundtrip: %q %v", back, err)
		}
	}
	// Same value seals differently twice.
	a, _ := b.Encrypt("same")
	c, _ := b.Encrypt("same")
	if a == c {
		t.Fatal("deterministic encryption")
	}
}

func TestWrongKey(t *testing.T) {
	a := testBox(t)
	b, _ := FromHex("ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff")
	c, _ := a.Encrypt("data")
	if _, err := b.Decrypt(c); err == nil {
		t.Fatal("wrong key decrypted")
	}
}

func TestSealRoundtrip(t *testing.T) {
	b := testBox(t)
	plain := []byte{0x00, 0x01, 0x02, 0xff, 0xfe, 'h', 'i'}
	sealed, err := b.Seal(plain)
	if err != nil {
		t.Fatal(err)
	}
	if string(sealed[:3]) != "v1:" {
		t.Fatalf("missing version marker: %q", sealed[:3])
	}
	back, err := b.Open(sealed)
	if err != nil || string(back) != string(plain) {
		t.Fatalf("roundtrip: %v %v", back, err)
	}
	again, _ := b.Seal(plain)
	if string(again) == string(sealed) {
		t.Fatal("deterministic seal")
	}
	// Tampered and foreign blobs fail.
	sealed[len(sealed)-1] ^= 0xff
	if _, err := b.Open(sealed); err == nil {
		t.Fatal("tampered blob opened")
	}
	for _, bad := range [][]byte{nil, []byte("v1:short"), []byte("v2:whatever")} {
		if _, err := b.Open(bad); err == nil {
			t.Fatalf("opened %q", bad)
		}
	}
	// String and byte formats stay distinct: neither opens the other.
	c, _ := b.Encrypt("data")
	if _, err := b.Open([]byte(c)); err == nil {
		t.Fatal("opened string ciphertext as sealed bytes")
	}
	s, _ := b.Seal([]byte("data"))
	if _, err := b.Decrypt(string(s)); err == nil {
		t.Fatal("decrypted sealed bytes as string ciphertext")
	}
}

func TestBadInputs(t *testing.T) {
	b := testBox(t)
	for _, bad := range []string{"", "v2:aaaa", "v1:!!!", "v1:YQ==", "plaintext"} {
		if _, err := b.Decrypt(bad); err == nil {
			t.Fatalf("decrypted %q", bad)
		}
	}
	if _, err := FromHex("zzzz"); err == nil {
		t.Fatal("bad hex accepted")
	}
	if _, err := FromHex("abcd"); err == nil {
		t.Fatal("short key accepted")
	}
}
