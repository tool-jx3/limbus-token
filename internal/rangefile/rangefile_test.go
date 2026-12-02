package rangefile

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

var modTime = time.Date(2026, 11, 26, 3, 51, 23, 0, time.UTC)

// server serves content at /file with byte ranges, and redirects /redir to
// /file?sig=N with a new N every time. It counts what it is asked and sends.
type server struct {
	*httptest.Server
	content []byte

	mu       sync.Mutex
	requests map[string]int // by path
	ranges   []string       // the Range header of every /file request
	sent     int64          // bytes of content written
	sig      int            // the signature the last redirect gave
	expire   bool           // only the last signature is good
	noRange  bool           // ignore Range: answer 200 with everything
	// firstRangeOnly: of several ranges in one request, answer only the first
	firstRangeOnly bool
	missing        bool // answer 404
}

type countingWriter struct {
	http.ResponseWriter
	s *server
}

func (w countingWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	w.s.mu.Lock()
	w.s.sent += int64(n)
	w.s.mu.Unlock()
	return n, err
}

func serve(t *testing.T, content []byte) *server {
	s := &server{content: content, requests: map[string]int{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.requests[r.URL.Path]++
		switch r.URL.Path {
		case "/redir":
			s.sig++
			target := fmt.Sprintf("/file?sig=%d", s.sig)
			s.mu.Unlock()
			http.Redirect(w, r, target, http.StatusFound)
			return
		case "/file":
			s.ranges = append(s.ranges, r.Header.Get("Range"))
			sig, expire, noRange, missing, last := r.URL.Query().Get("sig"), s.expire, s.noRange, s.missing, fmt.Sprint(s.sig)
			content := s.content
			if first, _, several := strings.Cut(r.Header.Get("Range"), ","); several && s.firstRangeOnly {
				r.Header.Set("Range", first)
			}
			s.mu.Unlock()
			switch {
			case missing:
				http.NotFound(w, r)
			case expire && sig != last:
				http.Error(w, "expired", http.StatusForbidden)
			case noRange:
				w.Header().Set("Content-Length", fmt.Sprint(len(content)))
				countingWriter{w, s}.Write(content)
			default:
				http.ServeContent(countingWriter{w, s}, r, "", modTime, bytes.NewReader(content))
			}
		default:
			s.mu.Unlock()
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *server) count(path string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests[path]
}

func (s *server) sentBytes() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sent
}

func random(n int) []byte {
	b := make([]byte, n)
	rand.New(rand.NewSource(1)).Read(b)
	return b
}

func open(t *testing.T, s *server, path string, opt Options) *File {
	t.Helper()
	f, err := Open(context.Background(), s.Client(), s.URL+path, opt)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestOpen(t *testing.T) {
	s := serve(t, random(100_000))
	f := open(t, s, "/file", Options{})
	if f.Size() != 100_000 {
		t.Errorf("Size = %d, want 100000", f.Size())
	}
	if !f.ModTime().Equal(modTime) {
		t.Errorf("ModTime = %v, want %v", f.ModTime(), modTime)
	}
	if got := s.sentBytes(); got != 1 {
		t.Errorf("Open made the server send %d bytes, want 1", got)
	}
	if f.Requests() != 1 || f.Fetched() != 1 {
		t.Errorf("Requests = %d, Fetched = %d, want 1 and 1", f.Requests(), f.Fetched())
	}
}

func TestReadAt(t *testing.T) {
	content := random(1 << 20)
	s := serve(t, content)
	f := open(t, s, "/file", Options{BlockSize: 4096})
	for _, r := range []struct{ off, n int }{
		{0, 10}, {5, 0}, {4090, 20}, {4096, 4096}, {100_000, 50_000}, {1<<20 - 7, 7}, {12345, 1}, {0, 1 << 20},
	} {
		p := make([]byte, r.n)
		n, err := f.ReadAt(p, int64(r.off))
		if n != r.n || err != nil {
			t.Fatalf("ReadAt(%d bytes at %d) = %d, %v", r.n, r.off, n, err)
		}
		if !bytes.Equal(p, content[r.off:r.off+r.n]) {
			t.Fatalf("ReadAt(%d bytes at %d) read other bytes than the file has", r.n, r.off)
		}
	}

	// Past the end: what there is, and io.EOF.
	p := make([]byte, 100)
	n, err := f.ReadAt(p, 1<<20-30)
	if n != 30 || err != io.EOF || !bytes.Equal(p[:30], content[1<<20-30:]) {
		t.Errorf("ReadAt over the end = %d, %v, want 30 and io.EOF", n, err)
	}
	if n, err := f.ReadAt(p, 1<<20); n != 0 || err != io.EOF {
		t.Errorf("ReadAt at the end = %d, %v, want 0 and io.EOF", n, err)
	}
	if _, err := f.ReadAt(p, -1); err == nil {
		t.Error("ReadAt at -1: no error")
	}

	var _ io.ReaderAt = f
	got, err := io.ReadAll(io.NewSectionReader(f, 300_000, 70_000))
	if err != nil || !bytes.Equal(got, content[300_000:370_000]) {
		t.Errorf("a section of the file: %d bytes, %v", len(got), err)
	}
}

func TestCache(t *testing.T) {
	s := serve(t, random(1<<20))
	f := open(t, s, "/file", Options{BlockSize: 4096})
	p := make([]byte, 100)
	f.ReadAt(p, 8192)
	f.ReadAt(p, 8200)
	f.ReadAt(p, 12000)
	if got := s.count("/file"); got != 2 { // Open and one block
		t.Errorf("%d requests after three reads of one block, want 2", got)
	}

	// Blocks 5 to 9 are missing and next to each other: one request.
	big := make([]byte, 5*4096)
	if _, err := f.ReadAt(big, 5*4096); err != nil {
		t.Fatal(err)
	}
	if got := s.count("/file"); got != 3 {
		t.Errorf("%d requests, want 3: neighbouring blocks go in one request", got)
	}
	s.mu.Lock()
	last := s.ranges[len(s.ranges)-1]
	s.mu.Unlock()
	if want := fmt.Sprintf("bytes=%d-%d", 5*4096, 10*4096-1); last != want {
		t.Errorf("the request asked for %q, want %q", last, want)
	}

	// Blocks 1 to 3 with block 2 cached: the cached block is not asked again.
	f.ReadAt(make([]byte, 3*4096), 4096)
	if got := s.count("/file"); got != 5 {
		t.Errorf("%d requests, want 5: one for block 1 and one for block 3", got)
	}
	if f.Requests() != s.count("/file") {
		t.Errorf("Requests = %d, the server counted %d", f.Requests(), s.count("/file"))
	}
	if f.Fetched() != s.sentBytes() {
		t.Errorf("Fetched = %d, the server sent %d", f.Fetched(), s.sentBytes())
	}
}

func TestRedirect(t *testing.T) {
	content := random(100_000)
	s := serve(t, content)
	f := open(t, s, "/redir", Options{BlockSize: 4096})
	p := make([]byte, 5000)
	for _, off := range []int64{0, 20_000, 60_000} {
		if _, err := f.ReadAt(p, off); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(p, content[off:off+5000]) {
			t.Fatalf("other bytes at %d", off)
		}
	}
	if got := s.count("/redir"); got != 1 {
		t.Errorf("%d requests to the redirecting URL, want 1: later reads go to where it led", got)
	}
}

func TestExpiredRedirect(t *testing.T) {
	content := random(100_000)
	s := serve(t, content)
	f := open(t, s, "/redir", Options{BlockSize: 4096})
	p := make([]byte, 5000)
	if _, err := f.ReadAt(p, 0); err != nil {
		t.Fatal(err)
	}
	// The signed URL stops working: only one from a new redirect is good.
	s.mu.Lock()
	s.expire = true
	s.sig++
	s.mu.Unlock()
	if _, err := f.ReadAt(p, 50_000); err != nil {
		t.Fatalf("a read after the signed URL expired: %v", err)
	}
	if !bytes.Equal(p, content[50_000:55_000]) {
		t.Error("other bytes after the signed URL expired")
	}
	if got := s.count("/redir"); got != 2 {
		t.Errorf("%d requests to the redirecting URL, want 2", got)
	}
	// The new signed URL is the one used from now on.
	if _, err := f.ReadAt(p, 80_000); err != nil {
		t.Fatal(err)
	}
	if got := s.count("/redir"); got != 2 {
		t.Errorf("%d requests to the redirecting URL after one more read, want 2", got)
	}
}

func TestNoRange(t *testing.T) {
	s := serve(t, random(8<<20))
	s.noRange = true
	read := &countingTransport{base: s.Client().Transport}
	f, err := Open(context.Background(), &http.Client{Transport: read}, s.URL+"/file", Options{})
	if !errors.Is(err, ErrNoRange) {
		t.Fatalf("Open = %v, %v, want ErrNoRange", f, err)
	}
	if got := read.bytes(); got > 1<<20 {
		t.Errorf("%d bytes of the body were read from a server that ignores ranges", got)
	}
}

func TestNoRangeLater(t *testing.T) {
	s := serve(t, random(8<<20))
	f := open(t, s, "/file", Options{})
	s.mu.Lock()
	s.noRange = true
	s.mu.Unlock()
	if _, err := f.ReadAt(make([]byte, 10), 1<<20); !errors.Is(err, ErrNoRange) {
		t.Errorf("ReadAt = %v, want ErrNoRange", err)
	}
}

// TestFileChanged: the file is replaced by one of another size after it was
// opened. Bytes of two files must not be mixed.
func TestFileChanged(t *testing.T) {
	s := serve(t, random(100_000))
	f := open(t, s, "/file", Options{BlockSize: 4096})
	if _, err := f.ReadAt(make([]byte, 10), 0); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.content = random(90_000)
	s.mu.Unlock()
	if _, err := f.ReadAt(make([]byte, 10), 50_000); !errors.Is(err, ErrChanged) {
		t.Errorf("ReadAt after the file was replaced = %v, want ErrChanged", err)
	}
}

func TestFetch(t *testing.T) {
	content := random(1 << 20)
	s := serve(t, content)
	f := open(t, s, "/file", Options{BlockSize: 4096})
	var spans []Span
	for i := range 45 { // more than go into one request
		spans = append(spans, Span{Off: int64(i)*20_000 + 7, Len: int64(100 + i)})
	}
	got, err := f.Fetch(spans)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(spans) {
		t.Fatalf("Fetch returned %d pieces for %d spans", len(got), len(spans))
	}
	for i, sp := range spans {
		if !bytes.Equal(got[i], content[sp.Off:sp.Off+sp.Len]) {
			t.Fatalf("span %d (%d bytes at %d): other bytes than the file has", i, sp.Len, sp.Off)
		}
	}
	// One request for Open and one for every 20 spans.
	if n := s.count("/file"); n != 1+3 {
		t.Errorf("%d requests for 45 spans, want 4", n)
	}
	s.mu.Lock()
	multi := s.ranges[1]
	s.mu.Unlock()
	if strings.Count(multi, ",") != 19 || !strings.HasPrefix(multi, "bytes=7-106,20007-20107,") {
		t.Errorf("the first request asked for %q, want 20 ranges", multi)
	}
	if f.Requests() != s.count("/file") {
		t.Errorf("Requests = %d, the server counted %d", f.Requests(), s.count("/file"))
	}
	var want int64 = 1
	for _, sp := range spans {
		want += sp.Len
	}
	if f.Fetched() != want {
		t.Errorf("Fetched = %d, want %d", f.Fetched(), want)
	}
}

func TestFetchEdgeCases(t *testing.T) {
	content := random(100_000)
	s := serve(t, content)
	f := open(t, s, "/file", Options{})
	if got, err := f.Fetch(nil); err != nil || len(got) != 0 {
		t.Errorf("Fetch of nothing = %v, %v", got, err)
	}
	// One span is an ordinary range request.
	got, err := f.Fetch([]Span{{Off: 500, Len: 20}})
	if err != nil || len(got) != 1 || !bytes.Equal(got[0], content[500:520]) {
		t.Errorf("Fetch of one span = %v, %v", got, err)
	}
	// Spans out of order, and one that ends with the file.
	got, err = f.Fetch([]Span{{Off: 99_990, Len: 10}, {Off: 10, Len: 5}})
	if err != nil || !bytes.Equal(got[0], content[99_990:]) || !bytes.Equal(got[1], content[10:15]) {
		t.Errorf("Fetch of spans out of order = %v, %v", got, err)
	}
	for _, bad := range [][]Span{{{Off: -1, Len: 5}}, {{Off: 10, Len: 0}}, {{Off: 99_999, Len: 2}}} {
		if _, err := f.Fetch(bad); err == nil {
			t.Errorf("Fetch(%v): no error", bad)
		}
	}
}

func TestFetchMaxBytes(t *testing.T) {
	s := serve(t, random(1<<20))
	f := open(t, s, "/file", Options{MaxBytes: 5000})
	before := s.count("/file")
	if _, err := f.Fetch([]Span{{Off: 0, Len: 3000}, {Off: 50_000, Len: 3000}}); !errors.Is(err, ErrTooMuch) {
		t.Errorf("Fetch over the limit = %v, want ErrTooMuch", err)
	}
	if s.count("/file") != before {
		t.Error("a request was made for spans over the limit")
	}
}

func TestFetchNoRange(t *testing.T) {
	s := serve(t, random(8<<20))
	f := open(t, s, "/file", Options{})
	s.mu.Lock()
	s.noRange = true
	s.mu.Unlock()
	if _, err := f.Fetch([]Span{{Off: 0, Len: 10}, {Off: 100, Len: 10}}); !errors.Is(err, ErrNoRange) {
		t.Errorf("Fetch = %v, want ErrNoRange", err)
	}
}

func TestFetchFileChanged(t *testing.T) {
	s := serve(t, random(100_000))
	f := open(t, s, "/file", Options{})
	s.mu.Lock()
	s.content = random(90_000)
	s.mu.Unlock()
	if _, err := f.Fetch([]Span{{Off: 0, Len: 10}, {Off: 100, Len: 10}}); !errors.Is(err, ErrChanged) {
		t.Errorf("Fetch after the file was replaced = %v, want ErrChanged", err)
	}
}

// TestFetchServerWithoutMultipart: a server that answers a request for
// several ranges with only the first one. Every span still arrives.
func TestFetchServerWithoutMultipart(t *testing.T) {
	content := random(100_000)
	s := serve(t, content)
	f := open(t, s, "/file", Options{})
	s.mu.Lock()
	s.firstRangeOnly = true
	s.mu.Unlock()
	spans := []Span{{Off: 0, Len: 10}, {Off: 1000, Len: 20}, {Off: 50_000, Len: 30}}
	got, err := f.Fetch(spans)
	if err != nil {
		t.Fatal(err)
	}
	for i, sp := range spans {
		if !bytes.Equal(got[i], content[sp.Off:sp.Off+sp.Len]) {
			t.Errorf("span %d: other bytes than the file has", i)
		}
	}
}

func TestMaxBytes(t *testing.T) {
	s := serve(t, random(1<<20))
	f := open(t, s, "/file", Options{BlockSize: 4096, MaxBytes: 8192})
	if _, err := f.ReadAt(make([]byte, 4096), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ReadAt(make([]byte, 3*4096), 40_960); !errors.Is(err, ErrTooMuch) {
		t.Errorf("ReadAt over the limit = %v, want ErrTooMuch", err)
	}
	if got := s.sentBytes(); got > 8192 {
		t.Errorf("the server sent %d bytes with a limit of 8192", got)
	}
	// What is cached can still be read.
	if _, err := f.ReadAt(make([]byte, 100), 10); err != nil {
		t.Errorf("a cached read after the limit: %v", err)
	}
}

func TestNotFound(t *testing.T) {
	s := serve(t, random(1000))
	s.missing = true
	_, err := Open(context.Background(), s.Client(), s.URL+"/file", Options{})
	if err == nil || errors.Is(err, ErrNoRange) || !strings.Contains(err.Error(), "404") {
		t.Errorf("Open = %v, want an error with 404 that is not ErrNoRange", err)
	}
}

func TestStatusError(t *testing.T) {
	s := serve(t, random(1000))
	s.missing = true
	_, err := Open(context.Background(), s.Client(), s.URL+"/file", Options{})
	var se *StatusError
	if !errors.As(err, &se) || se.Code != 404 {
		t.Errorf("Open = %v, want a *StatusError with code 404", err)
	}
}

func TestEmptyFile(t *testing.T) {
	// A server answers a range of an empty file with 416.
	s := serve(t, nil)
	if _, err := Open(context.Background(), s.Client(), s.URL+"/file", Options{}); err == nil {
		t.Error("Open of an empty file: no error")
	}
}

func TestCancelled(t *testing.T) {
	s := serve(t, random(100_000))
	ctx, cancel := context.WithCancel(context.Background())
	f, err := Open(ctx, s.Client(), s.URL+"/file", Options{})
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if _, err := f.ReadAt(make([]byte, 10), 50_000); !errors.Is(err, context.Canceled) {
		t.Errorf("ReadAt after the context was cancelled = %v", err)
	}
}

// countingTransport counts the bytes of the bodies that are read.
type countingTransport struct {
	base http.RoundTripper
	mu   sync.Mutex
	n    int64
}

func (c *countingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := c.base.RoundTrip(r)
	if err == nil {
		resp.Body = &countingBody{ReadCloser: resp.Body, c: c}
	}
	return resp, err
}

func (c *countingTransport) bytes() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}

type countingBody struct {
	io.ReadCloser
	c *countingTransport
}

func (b *countingBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.c.mu.Lock()
	b.c.n += int64(n)
	b.c.mu.Unlock()
	return n, err
}
