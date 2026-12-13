package s3

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeS3 is a minimal in-memory S3: one bucket namespace, path style.
// It checks the SigV4 header shape (exact crypto is proven live vs MinIO).
type fakeS3 struct {
	mu      sync.Mutex
	buckets map[string]bool
	objects map[string][]byte
}

func (f *fakeS3) authOK(r *http.Request) bool {
	h := r.Header.Get("Authorization")
	return strings.HasPrefix(h, "AWS4-HMAC-SHA256 ") &&
		strings.Contains(h, "Credential=") &&
		strings.Contains(h, "SignedHeaders=host;x-amz-content-sha256;x-amz-date") &&
		strings.Contains(h, "Signature=") &&
		r.Header.Get("x-amz-date") != "" &&
		r.Header.Get("x-amz-content-sha256") != ""
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !f.authOK(r) {
		http.Error(w, "bad signature headers", http.StatusForbidden)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	rest := strings.TrimPrefix(r.URL.EscapedPath(), "/")
	bucket, key, _ := strings.Cut(rest, "/")
	if f.buckets == nil {
		f.buckets = map[string]bool{}
		f.objects = map[string][]byte{}
	}
	switch {
	case r.Method == http.MethodPut && key == "":
		if f.buckets[bucket] {
			http.Error(w, "BucketAlreadyOwnedByYou", http.StatusConflict)
			return
		}
		f.buckets[bucket] = true
	case r.Method == http.MethodPut:
		if !f.buckets[bucket] {
			http.Error(w, "NoSuchBucket", http.StatusNotFound)
			return
		}
		body, _ := io.ReadAll(r.Body)
		f.objects[bucket+"/"+key] = body
	case r.Method == http.MethodGet && r.URL.Query().Get("list-type") == "2":
		if !f.buckets[bucket] {
			http.Error(w, "NoSuchBucket", http.StatusNotFound)
			return
		}
		prefix := r.URL.Query().Get("prefix")
		var keys []string
		for k := range f.objects {
			if kk, ok := strings.CutPrefix(k, bucket+"/"); ok && strings.HasPrefix(kk, prefix) {
				keys = append(keys, kk)
			}
		}
		sort.Strings(keys)
		// Paginate two per page to exercise continuations.
		start := 0
		if tok := r.URL.Query().Get("continuation-token"); tok != "" {
			start, _ = strconv.Atoi(tok)
		}
		end := start + 2
		truncated := false
		if end < len(keys) {
			truncated = true
		} else {
			end = len(keys)
		}
		var b strings.Builder
		b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>`)
		b.WriteString(`<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">`)
		fmt.Fprintf(&b, `<IsTruncated>%v</IsTruncated>`, truncated)
		if truncated {
			fmt.Fprintf(&b, `<NextContinuationToken>%d</NextContinuationToken>`, end)
		}
		for _, k := range keys[start:end] {
			fmt.Fprintf(&b, `<Contents><Key>%s</Key></Contents>`, k)
		}
		b.WriteString(`</ListBucketResult>`)
		w.Header().Set("Content-Type", "application/xml")
		_, _ = w.Write([]byte(b.String()))
	case r.Method == http.MethodGet:
		body, ok := f.objects[bucket+"/"+key]
		if !ok {
			http.Error(w, "NoSuchKey", http.StatusNotFound)
			return
		}
		_, _ = w.Write(body)
	case r.Method == http.MethodDelete:
		delete(f.objects, bucket+"/"+key)
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "not implemented", http.StatusNotImplemented)
	}
}

func testClient(t *testing.T, f *fakeS3) *Client {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return &Client{
		Endpoint: srv.URL, Bucket: "bkt", Region: "us-east-1",
		AccessKey: "ak", SecretKey: "sk",
		HTTP: srv.Client(), Now: func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) },
	}
}

func TestRoundtrip(t *testing.T) {
	c := testClient(t, &fakeS3{})
	ctx := context.Background()
	if err := c.EnsureBucket(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.EnsureBucket(ctx); err != nil { // idempotent
		t.Fatal(err)
	}
	payload := []byte("hello-backup-bytes")
	if err := c.PutBytes(ctx, "proj/mysql/20260102T030405Z.bin", payload); err != nil {
		t.Fatal(err)
	}
	var got strings.Builder
	if err := c.Get(ctx, "proj/mysql/20260102T030405Z.bin", &got); err != nil {
		t.Fatal(err)
	}
	if got.String() != string(payload) {
		t.Fatalf("got %q", got.String())
	}
	if err := c.Get(ctx, "missing", &got); err == nil {
		t.Fatal("missing key read ok")
	}
	if err := c.Delete(ctx, "proj/mysql/20260102T030405Z.bin"); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(ctx, "proj/mysql/20260102T030405Z.bin"); err != nil { // idempotent
		t.Fatal(err)
	}
	if err := c.Get(ctx, "proj/mysql/20260102T030405Z.bin", &got); err == nil {
		t.Fatal("deleted key reads ok")
	}
}

// TestSigV4Golden pins our signer to AWS's own SDK: wantAuth is the
// Authorization header aws-sdk-go-v2's v4 signer produces for this exact
// request (PUT, path-style URL, payload "hello", fixed clock
// 2026-01-02T03:04:05Z, ak/sk, us-east-1, same signed header set).
func TestSigV4Golden(t *testing.T) {
	const wantAuth = "AWS4-HMAC-SHA256 Credential=ak/20260102/us-east-1/s3/aws4_request, SignedHeaders=host;x-amz-content-sha256;x-amz-date, Signature=d22c4ada98f42b6fe4eca70a0795526ed017cf2f231a654cc4dae991bb7b0c59"
	var gotAuth string
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
	}))
	l, err := net.Listen("tcp", "127.0.0.1:19001")
	if err != nil {
		t.Skipf("golden port busy: %v", err)
	}
	srv.Listener = l
	srv.Start()
	t.Cleanup(srv.Close)
	c := &Client{
		Endpoint: "http://127.0.0.1:19001", Bucket: "bkt", Region: "us-east-1",
		AccessKey: "ak", SecretKey: "sk", HTTP: srv.Client(),
		Now: func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) },
	}
	if err := c.PutBytes(context.Background(), "phpship/p/acme/mysql/20260102T030405Z-1.bin", []byte("hello")); err != nil {
		t.Fatal(err)
	}
	if gotAuth != wantAuth {
		t.Fatalf("got  %s\nwant %s", gotAuth, wantAuth)
	}
}

// TestSigV4GoldenList does the same for a List continuation: the query
// carries an continuation token with spaces and symbols, exercising
// canonical query encoding against the SDK's signature.
func TestSigV4GoldenList(t *testing.T) {
	const wantAuth = "AWS4-HMAC-SHA256 Credential=ak/20260102/us-east-1/s3/aws4_request, SignedHeaders=host;x-amz-content-sha256;x-amz-date, Signature=033f3fe00a5b98f1c12f48d62a791d8bdf2db48b33599700ca8c9951d9d3d721"
	var gotAuth string
	calls := 0
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Query().Get("continuation-token") != "" {
			gotAuth = r.Header.Get("Authorization")
		}
		w.Header().Set("Content-Type", "application/xml")
		if calls == 1 {
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><IsTruncated>true</IsTruncated><NextContinuationToken>tok en+1/2==</NextContinuationToken></ListBucketResult>`))
			return
		}
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><IsTruncated>false</IsTruncated></ListBucketResult>`))
	}))
	l, err := net.Listen("tcp", "127.0.0.1:19001")
	if err != nil {
		t.Skipf("golden port busy: %v", err)
	}
	srv.Listener = l
	srv.Start()
	t.Cleanup(srv.Close)
	c := &Client{
		Endpoint: "http://127.0.0.1:19001", Bucket: "bkt", Region: "us-east-1",
		AccessKey: "ak", SecretKey: "sk", HTTP: srv.Client(),
		Now: func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) },
	}
	if _, err := c.List(context.Background(), "phpship/p/"); err != nil {
		t.Fatal(err)
	}
	if gotAuth != wantAuth {
		t.Fatalf("got  %s\nwant %s", gotAuth, wantAuth)
	}
}

func TestListPagination(t *testing.T) {
	c := testClient(t, &fakeS3{})
	ctx := context.Background()
	if err := c.EnsureBucket(ctx); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"a/1", "a/2", "a/3", "a/4", "a/5", "b/1"} {
		if err := c.PutBytes(ctx, k, []byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	keys, err := c.List(ctx, "a/")
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 5 || keys[0] != "a/1" || keys[4] != "a/5" {
		t.Fatalf("keys: %v", keys)
	}
	keys, err = c.List(ctx, "b/")
	if err != nil || len(keys) != 1 {
		t.Fatalf("prefix: %v %v", keys, err)
	}
}

func TestPutFile(t *testing.T) {
	c := testClient(t, &fakeS3{})
	ctx := context.Background()
	if err := c.EnsureBucket(ctx); err != nil {
		t.Fatal(err)
	}
	path := t.TempDir() + "/blob.bin"
	payload := []byte(strings.Repeat("0123456789abcdef", 4096)) // 64 KiB
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	size, err := c.PutFile(ctx, "big/blob.bin", path)
	if err != nil {
		t.Fatal(err)
	}
	if size != int64(len(payload)) {
		t.Fatalf("size=%d", size)
	}
	var got strings.Builder
	if err := c.Get(ctx, "big/blob.bin", &got); err != nil {
		t.Fatal(err)
	}
	if got.String() != string(payload) {
		t.Fatal("file content mismatch")
	}
}
