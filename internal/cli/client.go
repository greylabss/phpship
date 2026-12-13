package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// Client talks to one phpship server with a Bearer token.
type Client struct {
	Host  string
	Token string
	HTTP  *http.Client
}

func (c *Client) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

// APIError is a non-2xx response with the server's message.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("server error %d: %s", e.Status, e.Message)
	}
	return fmt.Sprintf("server error %d", e.Status)
}

func (c *Client) do(method, path string, body any, out any) error {
	var r io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, c.Host+path, r)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.http().Do(req)
	if err != nil {
		return fmt.Errorf("cannot reach %s: %v", c.Host, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var v struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(data, &v)
		return &APIError{Status: resp.StatusCode, Message: v.Error}
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("bad server response: %v", err)
		}
	}
	return nil
}

func (c *Client) getText(path string) (string, error) {
	req, err := http.NewRequest("GET", c.Host+path, nil)
	if err != nil {
		return "", err
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.http().Do(req)
	if err != nil {
		return "", fmt.Errorf("cannot reach %s: %v", c.Host, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var v struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(data, &v)
		return "", &APIError{Status: resp.StatusCode, Message: v.Error}
	}
	return string(data), nil
}

// Project mirrors the API's project JSON.
type Project struct {
	ID            int64  `json:"id"`
	Slug          string `json:"slug"`
	Name          string `json:"name"`
	RepoURL       string `json:"repo_url"`
	Branch        string `json:"branch"`
	ProdSHA       string `json:"prod_sha"`
	CreatedAt     string `json:"created_at"`
	NeedsRedeploy bool   `json:"needs_redeploy"`
	WebhookSecret string `json:"webhook_secret"`
	MigrateCommand string `json:"migrate_command"`
	CPULimit       string `json:"cpu_limit"`
	MemoryLimit    string `json:"memory_limit"`
	StoragePath    string `json:"storage_path"`
}

// Deployment mirrors the API's deployment JSON.
type Deployment struct {
	ID         int64  `json:"id"`
	ProjectID  int64  `json:"project_id"`
	SHA        string `json:"sha"`
	Branch     string `json:"branch"`
	Status     string `json:"status"`
	DurationMs int64  `json:"duration_ms"`
	Error      string `json:"error"`
	Production bool   `json:"production"`
	Container  string `json:"container"`
	Port       int    `json:"port"`
	CreatedAt  string `json:"created_at"`
}

// Terminal reports whether a deployment status ends polling.
func Terminal(status string) bool {
	switch status {
	case "ready", "failed", "stopped", "superseded":
		return true
	}
	return false
}

// Login trades an email and password for a personal API token: it opens a
// session (cookie + CSRF) and immediately mints a token through it.
func (c *Client) Login(email, password string) (token, loginEmail, role string, err error) {
	jar := &cookieJar{}
	hc := &http.Client{Jar: jar}
	data, _ := json.Marshal(map[string]string{"email": email, "password": password})
	req, err := http.NewRequest("POST", c.Host+"/api/login", bytes.NewReader(data))
	if err != nil {
		return "", "", "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return "", "", "", fmt.Errorf("cannot reach %s: %v", c.Host, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		var v struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(body, &v)
		return "", "", "", &APIError{Status: resp.StatusCode, Message: v.Error}
	}
	var v struct {
		Email string `json:"email"`
		Role  string `json:"role"`
		CSRF  string `json:"csrf"`
	}
	if err := json.Unmarshal(body, &v); err != nil {
		return "", "", "", fmt.Errorf("bad server response: %v", err)
	}
	data, _ = json.Marshal(map[string]string{"name": "cli"})
	req2, err := http.NewRequest("POST", c.Host+"/api/tokens", bytes.NewReader(data))
	if err != nil {
		return "", "", "", err
	}
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("X-CSRF-Token", v.CSRF)
	for _, ck := range jar.cookies {
		req2.AddCookie(ck)
	}
	resp2, err := hc.Do(req2)
	if err != nil {
		return "", "", "", fmt.Errorf("cannot reach %s: %v", c.Host, err)
	}
	defer resp2.Body.Close()
	body2, _ := io.ReadAll(io.LimitReader(resp2.Body, 1<<20))
	if resp2.StatusCode != http.StatusCreated {
		return "", "", "", &APIError{Status: resp2.StatusCode, Message: "could not create token"}
	}
	var t struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(body2, &t); err != nil {
		return "", "", "", fmt.Errorf("bad server response: %v", err)
	}
	return t.Token, v.Email, v.Role, nil
}

type cookieJar struct{ cookies []*http.Cookie }

func (j *cookieJar) SetCookies(_ *url.URL, c []*http.Cookie) { j.cookies = c }
func (j *cookieJar) Cookies(_ *url.URL) []*http.Cookie       { return j.cookies }

// normalizeHost adds a scheme when the user gave a bare host.
func normalizeHost(h string) string {
	h = strings.TrimSuffix(strings.TrimSpace(h), "/")
	if strings.Contains(h, "://") {
		return h
	}
	lower := strings.ToLower(h)
	for _, local := range []string{"localhost", "127.", "0.0.0.0", "192.168.", "10.", ".local", ".test"} {
		if strings.Contains(lower, local) {
			return "http://" + h
		}
	}
	return "https://" + h
}
