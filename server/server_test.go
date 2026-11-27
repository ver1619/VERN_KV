package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ver1619/VERN_KV/engine"
	"github.com/ver1619/VERN_KV/vector"
)

func sendRESP(t *testing.T, rw *bufio.ReadWriter, args ...string) string {
	t.Helper()
	if _, err := fmt.Fprintf(rw, "*%d\r\n", len(args)); err != nil {
		t.Fatal(err)
	}
	for _, a := range args {
		if _, err := fmt.Fprintf(rw, "$%d\r\n%s\r\n", len(a), a); err != nil {
			t.Fatal(err)
		}
	}
	if err := rw.Flush(); err != nil {
		t.Fatal(err)
	}

	line, err := rw.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(line, "$") {
		nStr := strings.TrimSpace(line[1:])
		if nStr == "-1" {
			return "<nil>"
		}
		var n int
		_, _ = fmt.Sscanf(nStr, "%d", &n)
		buf := make([]byte, n+2)
		if _, err := rw.Read(buf); err != nil {
			t.Fatal(err)
		}
		return string(buf[:n])
	}
	return strings.TrimSpace(line)
}

func TestRESPServerCommandsAndAuth(t *testing.T) {
	dir := t.TempDir()
	opts := engine.DefaultConfig()
	opts.SyncWrites = false
	db, err := engine.Open(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	creds := &engine.Credentials{
		Username:     "admin",
		PasswordHash: engine.HashPassword("secret"),
	}

	srv := New(db, creds, Config{RESPAddr: "127.0.0.1:0"})
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer srv.Shutdown(context.Background())

	conn, err := net.DialTimeout("tcp", srv.RESPAddr(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	rw := bufio.NewReadWriter(bufio.NewReader(conn), bufio.NewWriter(conn))

	if resp := sendRESP(t, rw, "PING"); resp != "+PONG" {
		t.Fatalf("expected +PONG, got %q", resp)
	}

	if resp := sendRESP(t, rw, "GET", "foo"); !strings.HasPrefix(resp, "-NOAUTH") {
		t.Fatalf("expected NOAUTH before AUTH, got %q", resp)
	}

	if resp := sendRESP(t, rw, "AUTH", "admin", "wrong"); !strings.HasPrefix(resp, "-WRONGPASS") {
		t.Fatalf("expected WRONGPASS, got %q", resp)
	}

	if resp := sendRESP(t, rw, "AUTH", "admin", "secret"); resp != "+OK" {
		t.Fatalf("expected +OK on AUTH, got %q", resp)
	}

	if resp := sendRESP(t, rw, "SET", "k1", "v1"); resp != "+OK" {
		t.Fatalf("SET failed: %q", resp)
	}
	if resp := sendRESP(t, rw, "GET", "k1"); resp != "v1" {
		t.Fatalf("GET k1 expected v1, got %q", resp)
	}

	if resp := sendRESP(t, rw, "SET", "k_ttl", "v_ttl", "EX", "10"); resp != "+OK" {
		t.Fatalf("SET EX failed: %q", resp)
	}
	if resp := sendRESP(t, rw, "EXISTS", "k1", "k_ttl", "missing"); resp != ":2" {
		t.Fatalf("EXISTS expected :2, got %q", resp)
	}
	if resp := sendRESP(t, rw, "DEL", "k1"); resp != ":1" {
		t.Fatalf("DEL expected :1, got %q", resp)
	}
	if resp := sendRESP(t, rw, "GET", "k1"); resp != "<nil>" {
		t.Fatalf("GET deleted expected <nil>, got %q", resp)
	}
	if resp := sendRESP(t, rw, "DBSIZE"); resp != ":1" {
		t.Fatalf("DBSIZE expected :1, got %q", resp)
	}
}

func TestHTTPAPIAndAuth(t *testing.T) {
	dir := t.TempDir()
	opts := engine.DefaultConfig()
	opts.SyncWrites = false
	db, err := engine.Open(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	creds := &engine.Credentials{
		Username:     "admin",
		PasswordHash: engine.HashPassword("s3cr3t"),
	}
	srv := New(db, creds, Config{})
	h := srv.HTTPHandler()

	// Health requires no auth
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /health, got %d", rec.Code)
	}

	// Unauthenticated KV PUT rejected
	req := httptest.NewRequest(http.MethodPut, "/kv/user:1", bytes.NewBufferString(`{"value":"Alice"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without auth, got %d", rec.Code)
	}

	// Authenticated PUT + GET + SCAN + BATCH + DELETE
	req = httptest.NewRequest(http.MethodPut, "/kv/user:1", bytes.NewBufferString(`{"value":"Alice"}`))
	req.SetBasicAuth("admin", "s3cr3t")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT failed: %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/batch", bytes.NewBufferString(`{"ops":[{"op":"put","key":"user:2","value":"Bob"},{"op":"put","key":"other:1","value":"X"}]}`))
	req.SetBasicAuth("admin", "s3cr3t")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("BATCH failed: %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/scan?prefix=user:&limit=10", nil)
	req.SetBasicAuth("admin", "s3cr3t")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("SCAN failed: %d %s", rec.Code, rec.Body.String())
	}
	var scanResp struct {
		Count int `json:"count"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &scanResp); err != nil || scanResp.Count != 2 {
		t.Fatalf("expected scan count 2, got %d (err=%v)", scanResp.Count, err)
	}

	req = httptest.NewRequest(http.MethodDelete, "/kv/user:1", nil)
	req.SetBasicAuth("admin", "s3cr3t")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE failed: %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/kv/user:1", nil)
	req.SetBasicAuth("admin", "s3cr3t")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after DELETE, got %d", rec.Code)
	}
}

func BenchmarkRESPSetGet(b *testing.B) {
	dir := b.TempDir()
	opts := engine.DefaultConfig()
	opts.SyncWrites = false
	db, err := engine.Open(dir, opts)
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()

	srv := New(db, nil, Config{RESPAddr: "127.0.0.1:0"})
	if err := srv.Start(); err != nil {
		b.Fatal(err)
	}
	defer srv.Shutdown(context.Background())

	conn, err := net.DialTimeout("tcp", srv.RESPAddr(), 2*time.Second)
	if err != nil {
		b.Fatal(err)
	}
	defer conn.Close()
	rw := bufio.NewReadWriter(bufio.NewReader(conn), bufio.NewWriter(conn))

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		k := fmt.Sprintf("rk:%d", i%1000)
		_, _ = fmt.Fprintf(rw, "*3\r\n$3\r\nSET\r\n$%d\r\n%s\r\n$5\r\nvalue\r\n", len(k), k)
		_ = rw.Flush()
		_, _ = rw.ReadString('\n')
	}
}

func TestHTTPBinaryKVAndVectorEndpoints(t *testing.T) {
	dir := t.TempDir()
	opts := engine.DefaultConfig()
	opts.SyncWrites = false
	db, err := engine.Open(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srv := New(db, nil, Config{})
	h := srv.HTTPHandler()

	// Binary KV round-trip via value_b64
	raw := []byte{0x00, 0xff, 0x10, 0x80, 0x42}
	b64 := base64.StdEncoding.EncodeToString(raw)
	req := httptest.NewRequest(http.MethodPut, "/kv/bin:1", bytes.NewBufferString(fmt.Sprintf(`{"value_b64":%q}`, b64)))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("binary PUT failed: %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/kv/bin:1", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("binary GET failed: %d %s", rec.Code, rec.Body.String())
	}
	var binResp struct {
		ValueB64 string `json:"value_b64"`
		Encoding string `json:"encoding"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &binResp); err != nil || binResp.ValueB64 != b64 || binResp.Encoding != "base64" {
		t.Fatalf("unexpected binary GET response: %s (err=%v)", rec.Body.String(), err)
	}

	// Vector batch add + filtered search + delete
	addBody := `{
		"metric": "cosine",
		"type": "hnsw",
		"items": [
			{"id": "d1", "vector": [1, 0, 0], "meta": {"src": "a"}, "doc": "alpha"},
			{"id": "d2", "vector": [0.8, 0.2, 0], "meta": {"src": "b"}, "doc": "beta"}
		]
	}`
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/vectors/docs/add", bytes.NewBufferString(addBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("vector add failed: %d %s", rec.Code, rec.Body.String())
	}

	searchBody := `{"vector": [1, 0, 0], "top_k": 2, "filter": {"src": "b"}, "include_doc": true, "include_meta": true}`
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/vectors/docs/search", bytes.NewBufferString(searchBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("vector search failed: %d %s", rec.Code, rec.Body.String())
	}
	var sResp struct {
		Count   int                   `json:"count"`
		Results []vector.SearchResult `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &sResp); err != nil || sResp.Count != 1 || sResp.Results[0].ID != "d2" || sResp.Results[0].Doc != "beta" {
		t.Fatalf("unexpected vector search response: %s (err=%v)", rec.Body.String(), err)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/vectors/docs/d2", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("vector delete failed: %d %s", rec.Code, rec.Body.String())
	}
}

func TestRESPVectorCommands(t *testing.T) {
	dir := t.TempDir()
	opts := engine.DefaultConfig()
	opts.SyncWrites = false
	db, err := engine.Open(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	srv := New(db, nil, Config{RESPAddr: "127.0.0.1:0"})
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer srv.Shutdown(context.Background())

	conn, err := net.DialTimeout("tcp", srv.RESPAddr(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	rw := bufio.NewReadWriter(bufio.NewReader(conn), bufio.NewWriter(conn))

	packed1 := string(vector.EncodeFloat32LE([]float32{1, 0, 0}))
	if resp := sendRESP(t, rw, "VADD", "emb", "v1", packed1, "META", `{"tag":"go"}`, "DOC", "hello"); resp != "+OK" {
		t.Fatalf("VADD binary failed: %q", resp)
	}
	if resp := sendRESP(t, rw, "VADD", "emb", "v2", `[0, 1, 0]`, "DOC", "world"); resp != "+OK" {
		t.Fatalf("VADD json failed: %q", resp)
	}

	info := sendRESP(t, rw, "VINFO", "emb")
	if !strings.Contains(info, `"count":2`) {
		t.Fatalf("unexpected VINFO response: %q", info)
	}

	// Verify VSEARCH top-level array frame
	if _, err := fmt.Fprintf(rw, "*7\r\n$7\r\nVSEARCH\r\n$3\r\nemb\r\n$%d\r\n%s\r\n$3\r\nTOP\r\n$1\r\n1\r\n$7\r\nWITHDOC\r\n$8\r\nWITHMETA\r\n", len(packed1), packed1); err != nil {
		t.Fatal(err)
	}
	_ = rw.Flush()
	hdr, err := rw.ReadString('\n')
	if err != nil || strings.TrimSpace(hdr) != "*1" {
		t.Fatalf("expected *1 outer array, got %q err=%v", hdr, err)
	}
	innerHdr, err := rw.ReadString('\n')
	if err != nil || strings.TrimSpace(innerHdr) != "*4" {
		t.Fatalf("expected *4 hit array, got %q err=%v", innerHdr, err)
	}
	// Drain the 4 bulk fields cleanly
	for i := 0; i < 4; i++ {
		szLine, err := rw.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		var n int
		_, _ = fmt.Sscanf(strings.TrimSpace(szLine[1:]), "%d", &n)
		buf := make([]byte, n+2)
		if _, err := rw.Read(buf); err != nil {
			t.Fatal(err)
		}
		if i == 0 && string(buf[:n]) != "v1" {
			t.Fatalf("expected hit v1, got %q", string(buf[:n]))
		}
		if i == 3 && string(buf[:n]) != "hello" {
			t.Fatalf("expected doc hello, got %q", string(buf[:n]))
		}
	}

	if resp := sendRESP(t, rw, "VDEL", "emb", "v1"); resp != ":1" {
		t.Fatalf("VDEL expected :1, got %q", resp)
	}

	// Verify CRLF injection is stripped from RESP error lines and TTL overflow is rejected
	if resp := sendRESP(t, rw, "SET", "k", "v", "EX", "99999999999999"); !strings.HasPrefix(resp, "-ERR") {
		t.Fatalf("expected ERR on overflowing TTL, got %q", resp)
	}
	if resp := sendRESP(t, rw, "VADD", "bad\r\n+OK", "id", `[1,0]`); !strings.HasPrefix(resp, "-ERR") || strings.ContainsAny(resp, "\r\n") {
		t.Fatalf("expected single-line sanitized ERR on invalid index, got %q", resp)
	}
}
