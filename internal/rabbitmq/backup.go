package rabbitmq

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"phpship/internal/store"
)

// Backups hold the tenant's definitions (exchanges, queues, bindings,
// policies) as exported by the management API, filtered to its vhost.
// Queued messages are NOT backed up; durable queues keep theirs on disk
// in the server volume instead.

// Backup streams the tenant's vhost definitions to w as JSON.
func (m *Manager) Backup(ctx context.Context, svc *store.Service, w io.Writer) error {
	if err := m.ensure(ctx); err != nil {
		return err
	}
	base, err := m.mgmtAddr(ctx)
	if err != nil {
		return err
	}
	return backupDefinitions(ctx, base, AdminUser, m.RootPassword, svc.DBName, w)
}

var vhostRe = regexp.MustCompile(`^[A-Za-z0-9_$\-]+$`)

// Restore loads definitions (as produced by Backup) into dbName. An
// empty dbName means the tenant's own vhost; a different name must be
// another existing vhost (for scratch restores).
func (m *Manager) Restore(ctx context.Context, svc *store.Service, dbName string, r io.Reader) error {
	target := dbName
	if target == "" {
		target = svc.DBName
	}
	if !vhostRe.MatchString(target) {
		return fmt.Errorf("bad vhost name %q", target)
	}
	if err := m.ensure(ctx); err != nil {
		return err
	}
	// Scratch vhosts come from outside the tenant: make sure the admin
	// can write them (a no-op for the tenant's own vhost).
	if err := m.ctl(ctx, "set_permissions", "-p", target, AdminUser, ".*", ".*", ".*"); err != nil {
		return fmt.Errorf("restore: grant admin on %s: %v", target, err)
	}
	base, err := m.mgmtAddr(ctx)
	if err != nil {
		return err
	}
	return restoreDefinitions(ctx, base, AdminUser, m.RootPassword, svc.DBName, target, r)
}

func mgmtClient() *http.Client { return &http.Client{Timeout: 30 * time.Second} }

func mgmtGet(ctx context.Context, base, user, pass, path string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(user, pass)
	resp, err := mgmtClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: status %d: %s", path, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return body, nil
}

func mgmtWrite(ctx context.Context, method, base, user, pass, path string, body any) error {
	var r io.Reader
	if body != nil {
		buf, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(buf)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, r)
	if err != nil {
		return err
	}
	req.SetBasicAuth(user, pass)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := mgmtClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s %s: status %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	return nil
}

// definitions is the subset of GET /api/definitions we keep.
type definitions struct {
	Exchanges []map[string]any `json:"exchanges"`
	Queues    []map[string]any `json:"queues"`
	Bindings  []map[string]any `json:"bindings"`
	Policies  []map[string]any `json:"policies"`
}

func backupDefinitions(ctx context.Context, base, user, pass, vhost string, w io.Writer) error {
	raw, err := mgmtGet(ctx, base, user, pass, "/api/definitions")
	if err != nil {
		return err
	}
	var all struct {
		definitions
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&all); err != nil {
		return fmt.Errorf("definitions: bad JSON: %v", err)
	}
	keep := definitions{}
	for _, e := range all.Exchanges {
		if e["vhost"] == vhost {
			keep.Exchanges = append(keep.Exchanges, e)
		}
	}
	for _, q := range all.Queues {
		if q["vhost"] == vhost {
			keep.Queues = append(keep.Queues, q)
		}
	}
	for _, b := range all.Bindings {
		if b["vhost"] == vhost {
			keep.Bindings = append(keep.Bindings, b)
		}
	}
	for _, p := range all.Policies {
		if p["vhost"] == vhost {
			keep.Policies = append(keep.Policies, p)
		}
	}
	return json.NewEncoder(w).Encode(keep)
}

func restoreDefinitions(ctx context.Context, base, user, pass, ownVhost, target string, r io.Reader) error {
	var defs definitions
	if err := json.NewDecoder(r).Decode(&defs); err != nil {
		return fmt.Errorf("bad definitions: %v", err)
	}
	vh := url.PathEscape(target)
	if _, err := mgmtGet(ctx, base, user, pass, "/api/vhosts/"+vh); err != nil {
		if strings.Contains(err.Error(), "status 404") {
			return fmt.Errorf("vhost %q does not exist", target)
		}
		return err
	}
	for _, e := range defs.Exchanges {
		name, _ := e["name"].(string)
		if name == "" {
			continue // the default exchange always exists
		}
		body := map[string]any{
			"type":        e["type"],
			"durable":     e["durable"],
			"auto_delete": e["auto_delete"],
			"arguments":   e["arguments"],
		}
		if err := mgmtWrite(ctx, http.MethodPut, base, user, pass,
			"/api/exchanges/"+vh+"/"+url.PathEscape(name), body); err != nil {
			return err
		}
	}
	for _, q := range defs.Queues {
		name, _ := q["name"].(string)
		body := map[string]any{
			"durable":     q["durable"],
			"auto_delete": q["auto_delete"],
			"arguments":   q["arguments"],
		}
		if err := mgmtWrite(ctx, http.MethodPut, base, user, pass,
			"/api/queues/"+vh+"/"+url.PathEscape(name), body); err != nil {
			return err
		}
	}
	for _, b := range defs.Bindings {
		src, _ := b["source"].(string)
		dst, _ := b["destination"].(string)
		dtype, _ := b["destination_type"].(string)
		if src == "" || dst == "" {
			continue // default-exchange bindings are implicit
		}
		kind := "q"
		if dtype == "exchange" {
			kind = "e"
		}
		body := map[string]any{
			"routing_key": b["routing_key"],
			"arguments":   b["arguments"],
		}
		p := "/api/bindings/" + vh + "/e/" + url.PathEscape(src) + "/" + kind + "/" + url.PathEscape(dst)
		if err := mgmtWrite(ctx, http.MethodPost, base, user, pass, p, body); err != nil {
			return err
		}
	}
	for _, p := range defs.Policies {
		name, _ := p["name"].(string)
		body := map[string]any{
			"pattern":     p["pattern"],
			"definition":  p["definition"],
			"priority":    p["priority"],
			"apply-to":    p["apply-to"],
		}
		if err := mgmtWrite(ctx, http.MethodPut, base, user, pass,
			"/api/policies/"+vh+"/"+url.PathEscape(name), body); err != nil {
			return err
		}
	}
	return nil
}
