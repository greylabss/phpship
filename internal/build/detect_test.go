package build

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDetectLaravel(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "artisan", "#!/usr/bin/env php\n")
	write(t, dir, "public/index.php", "<?php // front\n")
	write(t, dir, "composer.json", `{"require":{"php":"^8.3","laravel/framework":"^11.0","ext-redis":"*"}}`)
	d, err := Detect(dir)
	if err != nil {
		t.Fatal(err)
	}
	if d.Type != TypeLaravel || d.WebRoot != "public" || d.PHP != "8.3" {
		t.Fatalf("bad detection: %+v", d)
	}
	if !contains(d.Extensions, "redis") || !contains(d.Extensions, "pdo_mysql") {
		t.Fatalf("bad extensions: %v", d.Extensions)
	}
	if d.OwnDockerfile {
		t.Fatal("no Dockerfile present, flag must be false")
	}
}

func TestDetectPlainPHP(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "index.php", "<?php echo 1;\n")
	d, err := Detect(dir)
	if err != nil {
		t.Fatal(err)
	}
	if d.Type != TypePHP || d.WebRoot != "." || d.PHP != "8.3" {
		t.Fatalf("bad detection: %+v", d)
	}
}

func TestDetectNothing(t *testing.T) {
	if _, err := Detect(t.TempDir()); err == nil {
		t.Fatal("empty dir detected as an app")
	}
}

func TestDetectOwnDockerfile(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "index.php", "<?php\n")
	write(t, dir, "Dockerfile", "FROM php:8.2-apache\nEXPOSE 8080\n")
	d, err := Detect(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !d.OwnDockerfile || d.Port != 8080 {
		t.Fatalf("bad own-dockerfile detection: %+v", d)
	}
}

func TestPhpshipJSONOverrides(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "artisan", "")
	write(t, dir, "public/index.php", "")
	write(t, dir, "composer.json", `{"require":{"php":"^8.1"}}`)
	write(t, dir, "phpship.json", `{"php":"8.4","extensions":["imagick"],"post_build":["php artisan migrate --force"]}`)
	d, err := Detect(dir)
	if err != nil {
		t.Fatal(err)
	}
	if d.PHP != "8.4" {
		t.Fatalf("php=%s, want 8.4 (phpship.json wins)", d.PHP)
	}
	if !contains(d.Extensions, "imagick") {
		t.Fatalf("missing imagick: %v", d.Extensions)
	}
	if len(d.PostBuild) != 1 {
		t.Fatalf("post_build lost: %v", d.PostBuild)
	}
}

func TestPHPConstraintMapping(t *testing.T) {
	for in, want := range map[string]string{
		"^8.3": "8.3", ">=8.1": "8.1", "8.2.*": "8.2", "^8.0": "8.3",
		">=9.0": "8.3", "garbage": "", "": "",
	} {
		if got := phpFromConstraint(in); got != want {
			t.Fatalf("constraint %q: got %q want %q", in, got, want)
		}
	}
}

func TestDockerfileRender(t *testing.T) {
	d := Detection{Type: TypeLaravel, PHP: "8.3", WebRoot: "public", Extensions: []string{"pdo_mysql", "opcache"}, HasComposer: true}
	out := Dockerfile(d)
	for _, want := range []string{
		"FROM php:8.3-apache",
		"a2enmod rewrite",
		"AllowOverride All",
		"docker-php-ext-install",
		"composer install --no-dev",
		"touch database/database.sqlite",
		"chown -R www-data:www-data storage bootstrap/cache database",
		"display_errors=Off",
		"log_errors=On",
		"APACHE_DOCUMENT_ROOT=/var/www/html/public",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("dockerfile missing %q:\n%s", want, out)
		}
	}
}

func TestDockerfileWithoutComposer(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "index.php", "<?php echo 'hi';")
	d, err := Detect(dir)
	if err != nil {
		t.Fatal(err)
	}
	if d.HasComposer {
		t.Fatal("plain index.php repo must not set HasComposer")
	}
	out := Dockerfile(d)
	if strings.Contains(out, "composer") {
		t.Fatalf("composer-free app must not reference composer:\n%s", out)
	}
	if !strings.Contains(out, "COPY . .") {
		t.Fatalf("plain app must copy the code:\n%s", out)
	}
	dir2 := t.TempDir()
	write(t, dir2, "composer.json", `{"require":{"php":"^8.3"}}`)
	write(t, dir2, "index.php", "<?php echo 'hi';")
	d2, err := Detect(dir2)
	if err != nil {
		t.Fatal(err)
	}
	if !d2.HasComposer {
		t.Fatal("repo with composer.json must set HasComposer")
	}
}

func TestStoragePath(t *testing.T) {
	for _, tc := range []struct {
		name string
		d    Detection
		want string
	}{
		{"laravel generated", Detection{Type: TypeLaravel}, LaravelStoragePath},
		{"laravel own dockerfile", Detection{Type: TypeLaravel, OwnDockerfile: true}, ""},
		{"plain php", Detection{Type: TypePHP}, ""},
		{"plain php own dockerfile", Detection{Type: TypePHP, OwnDockerfile: true}, ""},
	} {
		if got := tc.d.StoragePath(); got != tc.want {
			t.Errorf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
}

func contains(ss []string, s string) bool {
	for _, e := range ss {
		if e == s {
			return true
		}
	}
	return false
}
