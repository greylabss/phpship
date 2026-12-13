package engine

import (
	"strings"
	"testing"
)

func TestRandomPassword(t *testing.T) {
	pw, err := RandomPassword(24)
	if err != nil {
		t.Fatal(err)
	}
	if len(pw) != 24 {
		t.Fatalf("len=%d", len(pw))
	}
	for _, r := range pw {
		if !strings.ContainsRune(passwordAlphabet, r) {
			t.Fatalf("bad char %q", r)
		}
	}
	other, _ := RandomPassword(24)
	if pw == other {
		t.Fatal("predictable password")
	}
}

func TestSanitize(t *testing.T) {
	for in, want := range map[string]string{
		"shop":    "shop",
		"My-App!": "my_app",
		"---":     "app",
		"a b.c":   "a_b_c",
		"Üser01":  "ser01",
	} {
		if got := Sanitize(in); got != want {
			t.Errorf("Sanitize(%q)=%q, want %q", in, got, want)
		}
	}
}
