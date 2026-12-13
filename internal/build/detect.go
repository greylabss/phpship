// Package build detects PHP/Laravel apps and generates Dockerfiles.
package build

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

type AppType string

const (
	TypeLaravel AppType = "laravel"
	TypePHP     AppType = "php"
)

var baseExtensions = []string{"pdo_mysql", "mysqli", "zip", "gd", "intl", "bcmath", "opcache", "exif"}

// Detection describes what was found in a repo checkout.
type Detection struct {
	Type       AppType
	PHP        string // e.g. "8.3"
	WebRoot    string // "public" or "."
	Extensions []string
	// OwnDockerfile is set when the repo ships its own Dockerfile.
	OwnDockerfile bool
	// Port is the container port the app listens on (own Dockerfile only).
	Port int
	// HasComposer is set when the repo ships a composer.json.
	HasComposer bool
	// PostBuild commands run in the new container before the route flips.
	PostBuild []string
	// Migrations hint for new Laravel projects (schedule:run default lives in phase 5).
}

type phpshipJSON struct {
	PHP        string   `json:"php"`
	Extensions []string `json:"extensions"`
	Root       string   `json:"root"`
	Port       int      `json:"port"`
	PostBuild  []string `json:"post_build"`
}

type composerJSON struct {
	Require map[string]string `json:"require"`
}

func fileExists(dir, name string) bool {
	st, err := os.Stat(filepath.Join(dir, name))
	return err == nil && !st.IsDir()
}

// Detect inspects a repo checkout and reports the app type and settings.
func Detect(dir string) (Detection, error) {
	d := Detection{PHP: "8.3", WebRoot: ".", Port: 80}
	if cfg, err := readPhpshipJSON(dir); err == nil {
		if cfg.PHP != "" {
			d.PHP = normalizePHP(cfg.PHP)
		}
		if cfg.Root != "" {
			d.WebRoot = cfg.Root
		}
		if cfg.Port != 0 {
			d.Port = cfg.Port
		}
		d.PostBuild = cfg.PostBuild
		d.Extensions = append(d.Extensions, cfg.Extensions...)
	}
	switch {
	case fileExists(dir, "artisan"):
		d.Type = TypeLaravel
		if d.WebRoot == "." && fileExists(dir, "public/index.php") {
			d.WebRoot = "public"
		}
	case fileExists(dir, "composer.json") || fileExists(dir, "index.php") || fileExists(dir, "public/index.php"):
		d.Type = TypePHP
		if d.WebRoot == "." && fileExists(dir, "public/index.php") {
			d.WebRoot = "public"
		}
	default:
		return d, fmt.Errorf("no artisan, composer.json, index.php or public/index.php found")
	}
	if fileExists(dir, "Dockerfile") {
		d.OwnDockerfile = true
		if d.Port == 80 {
			if p := scanExpose(filepath.Join(dir, "Dockerfile")); p != 0 {
				d.Port = p
			}
		}
		return d, nil
	}
	d.HasComposer = fileExists(dir, "composer.json")
	if c, err := readComposer(dir); err == nil {
		if v := phpFromConstraint(c.Require["php"]); v != "" && !phpPinned(dir) {
			d.PHP = v
		}
		for name := range c.Require {
			if ext, ok := strings.CutPrefix(name, "ext-"); ok {
				d.Extensions = append(d.Extensions, strings.ToLower(ext))
			}
		}
	}
	d.Extensions = mergeExtensions(d.Extensions)
	return d, nil
}

func phpPinned(dir string) bool {
	// phpshipJSON already applied above when present; Detect applies composer
	// only when phpship.json did not pin php. Track via re-read.
	cfg, err := readPhpshipJSON(dir)
	return err == nil && cfg.PHP != ""
}

func readPhpshipJSON(dir string) (phpshipJSON, error) {
	var cfg phpshipJSON
	b, err := os.ReadFile(filepath.Join(dir, "phpship.json"))
	if err != nil {
		return cfg, err
	}
	err = json.Unmarshal(b, &cfg)
	return cfg, err
}

func readComposer(dir string) (composerJSON, error) {
	var c composerJSON
	b, err := os.ReadFile(filepath.Join(dir, "composer.json"))
	if err != nil {
		return c, err
	}
	err = json.Unmarshal(b, &c)
	return c, err
}

func normalizePHP(v string) string {
	v = strings.TrimSpace(strings.TrimPrefix(v, "php"))
	if m := regexp.MustCompile(`^(\d)\.(\d)`).FindStringSubmatch(v); m != nil {
		return clampPHP(m[1] + "." + m[2])
	}
	return "8.3"
}

func clampPHP(v string) string {
	if v < "8.1" || v > "8.4" {
		return "8.3"
	}
	return v
}

// phpFromConstraint maps a composer php constraint to 8.1–8.4, default "".
func phpFromConstraint(c string) string {
	best := ""
	for _, part := range strings.Split(c, "|") {
		part = strings.TrimSpace(part)
		re := regexp.MustCompile(`(\d)\.(\d)`)
		m := re.FindStringSubmatch(part)
		if m == nil {
			continue
		}
		v := clampPHP(m[1] + "." + m[2])
		if strings.HasPrefix(part, "<") && !strings.Contains(part, "<=") {
			// strict upper bound: step down one minor if it pins exactly v.
			if v == m[1]+"."+m[2] {
				minor, _ := strconv.Atoi(m[2])
				if minor > 1 {
					v = m[1] + "." + strconv.Itoa(minor-1)
				} else {
					continue
				}
			}
		}
		if v > best {
			best = v
		}
	}
	return best
}

var exposeRe = regexp.MustCompile(`(?m)^EXPOSE\s+(\d+)`)

func scanExpose(path string) int {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	m := exposeRe.FindSubmatch(b)
	if m == nil {
		return 0
	}
	p, _ := strconv.Atoi(string(m[1]))
	return p
}

func mergeExtensions(extra []string) []string {
	seen := map[string]bool{}
	out := append([]string{}, baseExtensions...)
	for _, e := range out {
		seen[e] = true
	}
	for _, e := range extra {
		e = strings.ToLower(strings.TrimSpace(e))
		if e != "" && !seen[e] {
			seen[e] = true
			out = append(out, e)
		}
	}
	sort.Strings(out)
	return out
}

// LaravelStoragePath is the container path for the persistent volume in
// generated Laravel images (WORKDIR /var/www/html, see Dockerfile).
const LaravelStoragePath = "/var/www/html/storage"

// StoragePath returns the container path the project's persistent volume
// should mount at, or "" when the layout gets no volume. Only generated
// Laravel images qualify: their layout is known, so the mount point is
// safe. Own-Dockerfile repos keep whatever the owner configured via API.
func (d Detection) StoragePath() string {
	if d.Type == TypeLaravel && !d.OwnDockerfile {
		return LaravelStoragePath
	}
	return ""
}

// Dockerfile renders the generated image build for a detected app.
func Dockerfile(d Detection) string {
	var b strings.Builder
	fmt.Fprintf(&b, "FROM php:%s-apache\n", d.PHP)
	b.WriteString(`RUN a2enmod rewrite \
 && sed -i 's/AllowOverride None/AllowOverride All/' /etc/apache2/apache2.conf \
 && apt-get update && apt-get install -y --no-install-recommends \
      libzip-dev libpng-dev libicu-dev libonig-dev \
 && docker-php-ext-install ` + strings.Join(phpInstallExts(d.Extensions), " ") + ` \
 && apt-get clean && rm -rf /var/lib/apt/lists/*
RUN { echo 'display_errors=Off'; echo 'log_errors=On'; echo 'error_reporting=E_ALL'; } > /usr/local/etc/php/conf.d/phpship.ini
`)
	b.WriteString("WORKDIR /var/www/html\n")
	if d.HasComposer {
		b.WriteString("COPY --from=composer:2 /usr/bin/composer /usr/bin/composer\n")
		b.WriteString("COPY composer.json composer.lock* ./\n")
		b.WriteString("RUN composer install --no-dev --no-scripts --no-autoloader --prefer-dist\n")
		b.WriteString("COPY . .\n")
		b.WriteString("RUN composer dump-autoload --optimize --no-dev\n")
	} else {
		b.WriteString("COPY . .\n")
	}
	if d.Type == TypeLaravel {
		// Stock Laravel uses sqlite sessions and expects the file to exist.
		b.WriteString("RUN if [ -d database ]; then touch database/database.sqlite; fi\n")
		b.WriteString("RUN chown -R www-data:www-data storage bootstrap/cache database 2>/dev/null || true\n")
	}
	root := d.WebRoot
	if root == "." {
		root = ""
	} else {
		root = "/" + root
	}
	fmt.Fprintf(&b, "ENV APACHE_DOCUMENT_ROOT=/var/www/html%s\n", root)
	b.WriteString(`RUN sed -ri -e 's!/var/www/html!${APACHE_DOCUMENT_ROOT}!g' /etc/apache2/sites-available/*.conf \
 && sed -ri -e 's!/var/www/!${APACHE_DOCUMENT_ROOT}!g' /etc/apache2/apache2.conf /etc/apache2/conf-available/*.conf
`)
	return b.String()
}

// phpInstallExts maps extension names to docker-php-ext-install arguments.
func phpInstallExts(exts []string) []string { return exts }
