// Package s3 speaks the S3 REST API (PUT/GET/DELETE/LIST) with SigV4
// signing, using only the standard library. It targets Cloudflare R2
// and any S3-compatible store (MinIO for tests) in path style:
// endpoint/bucket/key.
package s3

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"
)

// Client talks to one bucket.
type Client struct {
	Endpoint  string // e.g. https://<account>.r2.cloudflarestorage.com
	Bucket    string
	Region    string // "auto" for R2
	AccessKey string
	SecretKey string
	// HTTP is the transport; default http.DefaultClient.
	HTTP *http.Client
	// Now is the clock, for tests.
	Now func() time.Time
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Client) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

func (c *Client) base() string { return strings.TrimSuffix(c.Endpoint, "/") }

// PutBytes stores a small object.
func (c *Client) PutBytes(ctx context.Context, key string, body []byte) error {
	sum := sha256.Sum256(body)
	return c.request(ctx, http.MethodPut, key, nil, bytes.NewReader(body), int64(len(body)), hex.EncodeToString(sum[:]))
}

// PutFile streams a file as an object. The file is hashed first so the
// signature covers the exact bytes uploaded.
func (c *Client) PutFile(ctx context.Context, key, path string) (int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	h := sha256.New()
	size, err := io.Copy(h, f)
	if err != nil {
		return 0, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	sum := hex.EncodeToString(h.Sum(nil))
	return size, c.request(ctx, http.MethodPut, key, nil, f, size, sum)
}

// Get streams an object into w.
func (c *Client) Get(ctx context.Context, key string, w io.Writer) error {
	return c.requestBody(ctx, http.MethodGet, key, nil, w)
}

// Delete removes an object; a missing key is success.
func (c *Client) Delete(ctx context.Context, key string) error {
	err := c.request(ctx, http.MethodDelete, key, nil, nil, 0, emptyHash)
	if e, ok := err.(*Error); ok && e.Status == http.StatusNotFound {
		return nil
	}
	return err
}

// EnsureBucket creates the bucket unless it already exists.
func (c *Client) EnsureBucket(ctx context.Context) error {
	u := c.base() + "/" + c.Bucket
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u, nil)
	if err != nil {
		return err
	}
	c.sign(req, url.Values{}, emptyHash)
	resp, err := c.http().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 == 2 || resp.StatusCode == http.StatusConflict {
		return nil // 409 = already exists
	}
	return c.errorf("PUT bucket", resp)
}

type listOut struct {
	XMLName   xml.Name `xml:"ListBucketResult"`
	Truncated bool     `xml:"IsTruncated"`
	NextToken string   `xml:"NextContinuationToken"`
	Keys      []struct {
		Key string `xml:"Key"`
	} `xml:"Contents"`
}

// List returns every key under prefix, following continuations.
func (c *Client) List(ctx context.Context, prefix string) ([]string, error) {
	var out []string
	token := ""
	for {
		q := url.Values{"list-type": {"2"}, "prefix": {prefix}, "max-keys": {"1000"}}
		if token != "" {
			q.Set("continuation-token", token)
		}
		var body bytes.Buffer
		if err := c.requestBody(ctx, http.MethodGet, "", q, &body); err != nil {
			return nil, err
		}
		var l listOut
		if err := xml.Unmarshal(body.Bytes(), &l); err != nil {
			return nil, fmt.Errorf("s3 list: bad XML: %v", err)
		}
		for _, k := range l.Keys {
			out = append(out, k.Key)
		}
		if !l.Truncated {
			return out, nil
		}
		token = l.NextToken
	}
}

// Error is a non-2xx S3 response.
type Error struct {
	Op     string
	Status int
	Body   string
}

func (e *Error) Error() string { return fmt.Sprintf("s3 %s: status %d: %s", e.Op, e.Status, e.Body) }

const emptyHash = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

func (c *Client) request(ctx context.Context, method, key string, query url.Values, body io.Reader, size int64, payloadHash string) error {
	u := c.objectURL(key)
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return err
	}
	if size > 0 {
		req.ContentLength = size
	}
	if method == http.MethodPut {
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	c.sign(req, query, payloadHash)
	resp, err := c.http().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return c.errorf(method+" "+key, resp)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}

func (c *Client) requestBody(ctx context.Context, method, key string, query url.Values, w io.Writer) error {
	u := c.objectURL(key)
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, nil)
	if err != nil {
		return err
	}
	c.sign(req, query, emptyHash)
	resp, err := c.http().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return c.errorf(method+" "+key, resp)
	}
	_, err = io.Copy(w, resp.Body)
	return err
}

func (c *Client) objectURL(key string) string {
	if key == "" {
		return c.base() + "/" + c.Bucket
	}
	segs := strings.Split(key, "/")
	for i := range segs {
		segs[i] = awsEncode(segs[i])
	}
	return c.base() + "/" + c.Bucket + "/" + strings.Join(segs, "/")
}

func (c *Client) errorf(op string, resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return &Error{Op: op, Status: resp.StatusCode, Body: strings.TrimSpace(string(body))}
}

// sign applies SigV4 headers for a request with a known payload hash.
func (c *Client) sign(req *http.Request, query url.Values, payloadHash string) {
	t := c.now().UTC()
	amzDate := t.Format("20060102T150405Z")
	date := t.Format("20060102")
	host := req.URL.Host

	canonicalQuery := ""
	if len(query) > 0 {
		var parts []string
		for k, vs := range query {
			for _, v := range vs {
				parts = append(parts, awsEncode(k)+"="+awsEncode(v))
			}
		}
		sort.Strings(parts)
		canonicalQuery = strings.Join(parts, "&")
	}
	canonicalHeaders := "host:" + host + "\n" +
		"x-amz-content-sha256:" + payloadHash + "\n" +
		"x-amz-date:" + amzDate + "\n"
	signedHeaders := "host;x-amz-content-sha256;x-amz-date"
	canonicalRequest := strings.Join([]string{
		req.Method, req.URL.EscapedPath(), canonicalQuery,
		canonicalHeaders, signedHeaders, payloadHash,
	}, "\n")

	scope := date + "/" + c.Region + "/s3/aws4_request"
	hash := sha256.Sum256([]byte(canonicalRequest))
	stringToSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + hex.EncodeToString(hash[:])

	kDate := hmacSHA256([]byte("AWS4"+c.SecretKey), date)
	kRegion := hmacSHA256(kDate, c.Region)
	kService := hmacSHA256(kRegion, "s3")
	kSigning := hmacSHA256(kService, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(kSigning, stringToSign))

	req.Header.Set("x-amz-date", amzDate)
	req.Header.Set("x-amz-content-sha256", payloadHash)
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+c.AccessKey+"/"+scope+
		", SignedHeaders="+signedHeaders+", Signature="+sig)
}

func hmacSHA256(key []byte, s string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(s))
	return h.Sum(nil)
}

// awsEncode percent-encodes for signatures and paths (RFC 3986: space is
// %20, never +).
func awsEncode(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}
