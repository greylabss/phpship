package postgres

import (
	"strings"
	"testing"
)

func TestNames(t *testing.T) {
	if got := DBName(7, "shop"); got != "p7_shop" {
		t.Fatalf("db: %q", got)
	}
	if got := DBRole(7, "shop"); got != "u7_shop" {
		t.Fatalf("role: %q", got)
	}
	if got := DBName(1, "My-App!"); got != "p1_my_app" {
		t.Fatalf("sanitize: %q", got)
	}
	long := strings.Repeat("a", 100)
	if got := DBName(1, long); len(got) > 63 {
		t.Fatalf("db too long: %d", len(got))
	}
	if got := DBRole(12345, long); len(got) > 63 {
		t.Fatalf("role too long: %d", len(got))
	}
	if got := DBName(1, "---"); got != "p1_app" {
		t.Fatalf("empty sanitize: %q", got)
	}
	// Uniqueness comes from the project id.
	if DBName(1, "x") == DBName(2, "x") || DBRole(1, "x") == DBRole(2, "x") {
		t.Fatal("ids do not separate tenants")
	}
}

func TestDBNameValidation(t *testing.T) {
	for _, ok := range []string{"shop_1_prod", "a", "A0_$"} {
		if !dbNameRe.MatchString(ok) {
			t.Errorf("%q rejected", ok)
		}
	}
	for _, bad := range []string{"", "a-b", "a b", "a;b", `"x"`, "a/b", "ü"} {
		if dbNameRe.MatchString(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}
