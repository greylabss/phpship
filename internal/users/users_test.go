package users

import (
	"strings"
	"testing"
)

func TestHashAndVerifyRoundtrip(t *testing.T) {
	h, err := Hash("correct-horse-123")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$argon2id$") {
		t.Fatalf("expected PHC prefix, got %q", h)
	}
	if !Verify(h, "correct-horse-123") {
		t.Fatal("valid password rejected")
	}
	if Verify(h, "correct-horse-124") {
		t.Fatal("wrong password accepted")
	}
	if Verify(h, "") {
		t.Fatal("empty password accepted")
	}
}

func TestWeakPasswordRejected(t *testing.T) {
	if _, err := Hash("short"); err != ErrWeakPassword {
		t.Fatalf("expected ErrWeakPassword, got %v", err)
	}
}

func TestVerifyMalformed(t *testing.T) {
	for _, bad := range []string{"", "notahash", "$argon2id$v=19$m=1$only", "$bcrypt$foo$bar$baz$qux$quux"} {
		if Verify(bad, "whatever-123") {
			t.Fatalf("malformed hash accepted: %q", bad)
		}
	}
}

func TestSaltsDiffer(t *testing.T) {
	a, _ := Hash("same-password-1")
	b, _ := Hash("same-password-1")
	if a == b {
		t.Fatal("identical hashes: salt is not random")
	}
}
