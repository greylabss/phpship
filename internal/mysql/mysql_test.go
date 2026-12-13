package mysql

import (
	"strings"
	"testing"
)

func TestNames(t *testing.T) {
	if got := DBName(7, "shop"); got != "p7_shop" {
		t.Fatalf("db: %q", got)
	}
	if got := DBUser(7, "shop"); got != "u7_shop" {
		t.Fatalf("user: %q", got)
	}
	if got := DBName(1, "My-App!"); got != "p1_my_app" {
		t.Fatalf("sanitize: %q", got)
	}
	long := strings.Repeat("a", 100)
	if got := DBName(1, long); len(got) > 64 {
		t.Fatalf("db too long: %d", len(got))
	}
	if got := DBUser(12345, long); len(got) > 32 {
		t.Fatalf("user too long: %d", len(got))
	}
	if got := DBName(1, "---"); got != "p1_app" {
		t.Fatalf("empty sanitize: %q", got)
	}
	// Uniqueness comes from the project id.
	if DBName(1, "x") == DBName(2, "x") || DBUser(1, "x") == DBUser(2, "x") {
		t.Fatal("ids do not separate tenants")
	}
}

func TestDBNameValidation(t *testing.T) {
	for _, ok := range []string{"shop_1_prod", "a", "A0_$"} {
		if !dbNameRe.MatchString(ok) {
			t.Errorf("%q rejected", ok)
		}
	}
	for _, bad := range []string{"", "a-b", "a b", "a;b", "`x`", "a/b", "ü"} {
		if dbNameRe.MatchString(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestRandomPassword(t *testing.T) {
	pw, err := randomPassword(24)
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
	other, _ := randomPassword(24)
	if pw == other {
		t.Fatal("predictable password")
	}
}
