// Package cli is the phpship command line: login, link, projects, deploy, logs.
// It talks to the same REST API as the dashboard. All commands accept --json.
package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// IO carries the command's standard streams. Tests substitute buffers.
type IO struct {
	In  io.Reader
	Out io.Writer
	Err io.Writer
	// Password prompts for a secret without echoing. Production uses x/term;
	// tests read a line from In.
	Password func(prompt string) (string, error)
}

// Options tunes a Run call.
type Options struct {
	// ConfigDir holds config.json. Default ~/.config/phpship.
	ConfigDir string
	// WorkDir is where .phpship.json is read and written. Default cwd.
	WorkDir string
	// Host overrides the configured host (the --host flag).
	Host string
	// LookupEnv reads environment variables (os.LookupEnv in production).
	LookupEnv func(string) (string, bool)
}

func (o *Options) lookupEnv(key string) (string, bool) {
	if o.LookupEnv != nil {
		return o.LookupEnv(key)
	}
	return os.LookupEnv(key)
}

// Config is the local login state: which server and which token.
type Config struct {
	Host  string `json:"host"`
	Token string `json:"token"`
}

func (o *Options) configDir() (string, error) {
	if o.ConfigDir != "" {
		return o.ConfigDir, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "phpship"), nil
}

func (o *Options) configPath() (string, error) {
	dir, err := o.configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.json"), nil
}

func loadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &Config{}, nil
		}
		return nil, err
	}
	c := &Config{}
	if err := json.Unmarshal(data, c); err != nil {
		return nil, fmt.Errorf("bad config %s: %v", path, err)
	}
	return c, nil
}

func saveConfig(path string, c *Config) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	// Owner-only: the file holds an API token.
	return os.WriteFile(path, data, 0o600)
}

// Link ties a working directory to one project.
type Link struct {
	ProjectID int64  `json:"project_id"`
	Slug      string `json:"slug"`
}

func (o *Options) linkPath() (string, error) {
	dir := o.WorkDir
	if dir == "" {
		var err error
		dir, err = os.Getwd()
		if err != nil {
			return "", err
		}
	}
	return filepath.Join(dir, ".phpship.json"), nil
}

func loadLink(path string) (*Link, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	l := &Link{}
	if err := json.Unmarshal(data, l); err != nil {
		return nil, fmt.Errorf("bad link file %s: %v", path, err)
	}
	return l, nil
}

// resolveHost figures out which server to talk to.
func (o *Options) resolveHost() (string, error) {
	if o.Host != "" {
		return normalizeHost(o.Host), nil
	}
	path, err := o.configPath()
	if err != nil {
		return "", err
	}
	c, err := loadConfig(path)
	if err != nil {
		return "", err
	}
	if c.Host == "" {
		return "", fmt.Errorf("not logged in (run: phpship login <url>)")
	}
	return c.Host, nil
}

// resolveToken returns the API token: PHPSHIP_TOKEN wins over the config file.
func (o *Options) resolveToken() (string, error) {
	if tok, ok := o.lookupEnv("PHPSHIP_TOKEN"); ok && tok != "" {
		return tok, nil
	}
	path, err := o.configPath()
	if err != nil {
		return "", err
	}
	c, err := loadConfig(path)
	if err != nil {
		return "", err
	}
	if c.Token == "" {
		return "", fmt.Errorf("not logged in (run: phpship login <url>)")
	}
	return c.Token, nil
}
