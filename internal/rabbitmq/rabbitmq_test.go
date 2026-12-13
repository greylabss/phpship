package rabbitmq

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNames(t *testing.T) {
	if got := VHost(7, "shop"); got != "p7_shop" {
		t.Fatalf("vhost: %q", got)
	}
	if got := AMQPUser(7, "shop"); got != "u7_shop" {
		t.Fatalf("user: %q", got)
	}
	if got := VHost(1, "My-App!"); got != "p1_my_app" {
		t.Fatalf("sanitize: %q", got)
	}
	if VHost(1, "x") == VHost(2, "x") || AMQPUser(1, "x") == AMQPUser(2, "x") {
		t.Fatal("ids do not separate tenants")
	}
}

func TestVHostValidation(t *testing.T) {
	for _, ok := range []string{"p1_shop", "a", "A0_$-"} {
		if !vhostRe.MatchString(ok) {
			t.Errorf("%q rejected", ok)
		}
	}
	for _, bad := range []string{"", "a/b", "a b", "a;b", "%2f", ".."} {
		if vhostRe.MatchString(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}

const fixtureDefinitions = `{
  "exchanges": [
    {"name": "orders", "vhost": "p1_a", "type": "direct", "durable": true, "auto_delete": false, "arguments": {}},
    {"name": "other", "vhost": "p2_b", "type": "fanout", "durable": true, "auto_delete": false, "arguments": {}},
    {"name": "", "vhost": "p1_a", "type": "direct", "durable": true, "auto_delete": false, "arguments": {}}
  ],
  "queues": [
    {"name": "jobs", "vhost": "p1_a", "durable": true, "auto_delete": false, "arguments": {}},
    {"name": "nope", "vhost": "p2_b", "durable": true, "auto_delete": false, "arguments": {}}
  ],
  "bindings": [
    {"source": "orders", "vhost": "p1_a", "destination": "jobs", "destination_type": "queue", "routing_key": "new", "arguments": {}},
    {"source": "", "vhost": "p1_a", "destination": "jobs", "destination_type": "queue", "routing_key": "jobs", "arguments": {}},
    {"source": "other", "vhost": "p2_b", "destination": "nope", "destination_type": "queue", "routing_key": "", "arguments": {}}
  ],
  "policies": [
    {"name": "ha", "vhost": "p1_a", "pattern": "^jobs", "definition": {"x": 1}, "priority": 0, "apply-to": "queues"}
  ]
}`

// TestDefinitionsRoundTrip backs up from a fake management API and
// restores into a scratch vhost, checking the request sequence.
func TestDefinitionsRoundTrip(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Method+" "+r.URL.Path)
		u, p, ok := r.BasicAuth()
		if !ok || u != "admin" || p != "s3cret" {
			http.Error(w, "auth", http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/api/definitions" {
			w.Write([]byte(fixtureDefinitions))
			return
		}
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/vhosts/") {
			w.Write([]byte(`{"name":"scratch1"}`))
			return
		}
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var buf bytes.Buffer
	if err := backupDefinitions(ctx, srv.URL, "admin", "s3cret", "p1_a", &buf); err != nil {
		t.Fatal(err)
	}
	var kept definitions
	if err := json.Unmarshal(buf.Bytes(), &kept); err != nil {
		t.Fatal(err)
	}
	if len(kept.Exchanges) != 2 || len(kept.Queues) != 1 ||
		len(kept.Bindings) != 2 || len(kept.Policies) != 1 {
		t.Fatalf("unfiltered: %+v", kept)
	}
	for _, q := range kept.Queues {
		if q["name"] == "nope" {
			t.Fatal("other tenant leaked into backup")
		}
	}

	got = nil
	if err := restoreDefinitions(ctx, srv.URL, "admin", "s3cret", "p1_a", "scratch1", bytes.NewReader(buf.Bytes())); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"GET /api/vhosts/scratch1",
		"PUT /api/exchanges/scratch1/orders",
		"PUT /api/queues/scratch1/jobs",
		"POST /api/bindings/scratch1/e/orders/q/jobs",
		"PUT /api/policies/scratch1/ha",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("requests:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestRestoreMissingVhost(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/vhosts/ghost" {
			http.Error(w, `{"error":"not_found"}`, http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := restoreDefinitions(ctx, srv.URL, "admin", "pw", "p1_a", "ghost", strings.NewReader(`{}`))
	if err == nil || !strings.Contains(err.Error(), `"ghost" does not exist`) {
		t.Fatalf("err: %v", err)
	}
}
