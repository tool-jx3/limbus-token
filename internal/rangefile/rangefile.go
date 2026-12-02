// Package rangefile reads a file on an HTTP server at random offsets, with
// byte range requests, so that a small part of a large file can be read
// without downloading the rest.
package rangefile

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// ErrNoRange reports that the server answered a range request with the whole
// file. The file is not read.
var ErrNoRange = errors.New("the server does not serve byte ranges")

// ErrTooMuch reports that a read would fetch more than Options.MaxBytes.
var ErrTooMuch = errors.New("more bytes requested than the limit allows")

// ErrChanged reports that the file is no longer of the size it had when it
// was opened: it was replaced, and what was read before is of another file.
var ErrChanged = errors.New("the file changed while it was read")

// StatusError is an answer of the server that is neither the range nor the
// whole file.
type StatusError struct {
	Code   int
	Status string
}

func (e *StatusError) Error() string { return "HTTP " + e.Status }

// Options are the limits of a File. A zero value takes the default.
type Options struct {
	// BlockSize is the unit that is fetched and kept: a read fetches the
	// blocks it touches and does not have yet. Default 256 KiB.
	BlockSize int64
	// MaxBytes is the most a File fetches over its life. Default 32 MiB.
	MaxBytes int64
}

// File is a file on an HTTP server. It is an io.ReaderAt that keeps what it
// has fetched. It is for one goroutine: ReadAt must not be called
// concurrently, which io.ReaderAt otherwise allows.
type File struct {
	ctx    context.Context
	client *http.Client
	orig   string // the URL that was opened
	final  string // where it led after redirects; ranges are asked there
	size   int64
	mod    time.Time
	opt    Options
	blocks map[int64][]byte

	requests int
	fetched  int64
}

// Open asks for the first byte of the file at url to learn its size and
// modification time. Redirects are followed, and later reads go straight to
// where they led; if that stops answering with ranges (a signed URL that
// expired), a read goes through url once more. ctx bounds Open and every
// later read.
func Open(ctx context.Context, client *http.Client, url string, opt Options) (*File, error) {
	if opt.BlockSize <= 0 {
		opt.BlockSize = 256 << 10
	}
	if opt.MaxBytes <= 0 {
		opt.MaxBytes = 32 << 20
	}
	f := &File{ctx: ctx, client: client, orig: url, final: url, opt: opt, blocks: map[int64][]byte{}}
	resp, err := f.get(url, "bytes=0-0")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	// "bytes 0-0/1479063764"
	_, total, ok := strings.Cut(resp.Header.Get("Content-Range"), "/")
	if f.size, err = strconv.ParseInt(total, 10, 64); !ok || err != nil || f.size <= 0 {
		return nil, fmt.Errorf("the server gave no size of the file: Content-Range %q", resp.Header.Get("Content-Range"))
	}
	if t, err := http.ParseTime(resp.Header.Get("Last-Modified")); err == nil {
		f.mod = t.UTC()
	}
	first := make([]byte, 1)
	if _, err := io.ReadFull(resp.Body, first); err != nil {
		return nil, fmt.Errorf("read the first byte: %w", err)
	}
	f.fetched++
	f.final = resp.Request.URL.String()
	return f, nil
}

// Size is the length of the file in bytes.
func (f *File) Size() int64 { return f.size }

// ModTime is the Last-Modified of the file in UTC, or the zero time when the
// server gave none.
func (f *File) ModTime() time.Time { return f.mod }

// Requests is how many requests were made, redirects not counted.
func (f *File) Requests() int { return f.requests }

// Fetched is how many bytes of the file were fetched.
func (f *File) Fetched() int64 { return f.fetched }

// get asks url for the ranges of the Range header value ranges and returns
// the answer if it is a partial one. The body of any other answer is closed
// unread.
func (f *File) get(url, ranges string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(f.ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Range", ranges)
	f.requests++
	resp, err := f.client.Do(req)
	if err != nil {
		return nil, err
	}
	switch resp.StatusCode {
	case http.StatusPartialContent:
		return resp, nil
	case http.StatusOK:
		resp.Body.Close()
		return nil, ErrNoRange
	default:
		resp.Body.Close()
		return nil, &StatusError{Code: resp.StatusCode, Status: resp.Status}
	}
}

// fetch reads the bytes first to last of the file.
func (f *File) fetch(first, last int64) ([]byte, error) {
	n := last - first + 1
	if f.fetched+n > f.opt.MaxBytes {
		return nil, fmt.Errorf("%w: %d bytes fetched, %d more asked, limit %d", ErrTooMuch, f.fetched, n, f.opt.MaxBytes)
	}
	resp, err := f.ask(fmt.Sprintf("bytes=%d-%d", first, last))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	gotFirst, gotLast, err := f.contentRange(resp.Header.Get("Content-Range"))
	if err != nil {
		return nil, err
	}
	if gotFirst != first || gotLast != last {
		return nil, fmt.Errorf("asked for bytes %d-%d, the server answered with bytes %d-%d", first, last, gotFirst, gotLast)
	}
	data := make([]byte, n)
	read, err := io.ReadFull(resp.Body, data)
	f.fetched += int64(read)
	if err != nil {
		return nil, fmt.Errorf("read bytes %d-%d: %w", first, last, err)
	}
	return data, nil
}

// ask sends a range request to where the redirect led and, if that does not
// answer with ranges, once more to the URL that was opened: the address a
// redirect leads to may be signed and stop working.
func (f *File) ask(ranges string) (*http.Response, error) {
	resp, err := f.get(f.final, ranges)
	if err != nil && f.ctx.Err() == nil {
		if resp, err = f.get(f.orig, ranges); err == nil {
			f.final = resp.Request.URL.String()
		}
	}
	return resp, err
}

// contentRange reads "bytes 10-19/1000". A total other than the size of the
// file is ErrChanged.
func (f *File) contentRange(value string) (first, last int64, err error) {
	var total int64
	if _, err := fmt.Sscanf(value, "bytes %d-%d/%d", &first, &last, &total); err != nil || first < 0 || last < first {
		return 0, 0, fmt.Errorf("the server answered with Content-Range %q", value)
	}
	if total != f.size {
		return 0, 0, fmt.Errorf("%w: it was %d bytes, now %d", ErrChanged, f.size, total)
	}
	return first, last, nil
}

// Span is a run of Len bytes of a file that starts at Off.
type Span struct{ Off, Len int64 }

// spansPerRequest is how many spans go into one request.
const spansPerRequest = 20

// Fetch reads spans, many small pieces spread over the file, with few
// requests: a request asks for several ranges at once, and the server answers
// with all of them. It returns the bytes of every span, in the order of
// spans. What is read is not kept for ReadAt. A span that a server leaves out
// of its answer is asked for by itself.
func (f *File) Fetch(spans []Span) ([][]byte, error) {
	var sum int64
	for _, sp := range spans {
		if sp.Off < 0 || sp.Len <= 0 || sp.Off+sp.Len > f.size {
			return nil, fmt.Errorf("rangefile: no span of %d bytes at %d in a file of %d", sp.Len, sp.Off, f.size)
		}
		sum += sp.Len
	}
	if f.fetched+sum > f.opt.MaxBytes {
		return nil, fmt.Errorf("%w: %d bytes fetched, %d more asked, limit %d", ErrTooMuch, f.fetched, sum, f.opt.MaxBytes)
	}
	out := make([][]byte, len(spans))
	for start := 0; start < len(spans); start += spansPerRequest {
		batch := spans[start:min(start+spansPerRequest, len(spans))]
		parts := map[int64][]byte{}
		if len(batch) > 1 {
			var err error
			if parts, err = f.fetchSeveral(batch); err != nil {
				return nil, err
			}
		}
		for i, sp := range batch {
			data, ok := parts[sp.Off]
			if !ok || int64(len(data)) != sp.Len {
				var err error
				if data, err = f.fetch(sp.Off, sp.Off+sp.Len-1); err != nil {
					return nil, err
				}
			}
			out[start+i] = data
		}
	}
	return out, nil
}

// fetchSeveral asks for the spans in one request and returns what the server
// sent of them, by offset: all of them in a multipart answer, or only one.
func (f *File) fetchSeveral(spans []Span) (map[int64][]byte, error) {
	ranges := make([]string, len(spans))
	for i, sp := range spans {
		ranges[i] = fmt.Sprintf("%d-%d", sp.Off, sp.Off+sp.Len-1)
	}
	resp, err := f.ask("bytes=" + strings.Join(ranges, ","))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	parts := map[int64][]byte{}
	read := func(r io.Reader, contentRange string) error {
		first, last, err := f.contentRange(contentRange)
		if err != nil {
			return err
		}
		data := make([]byte, last-first+1)
		n, err := io.ReadFull(r, data)
		f.fetched += int64(n)
		if err != nil {
			return fmt.Errorf("read bytes %d-%d: %w", first, last, err)
		}
		parts[first] = data
		return nil
	}
	mediaType, params, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if mediaType != "multipart/byteranges" {
		// One range of those asked for; it is read only if it is small.
		return parts, f.readIfAsked(resp, spans, read)
	}
	mr := multipart.NewReader(resp.Body, params["boundary"])
	for {
		part, err := mr.NextRawPart()
		if err == io.EOF {
			return parts, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read the ranges the server sent: %w", err)
		}
		if err := read(part, part.Header.Get("Content-Range")); err != nil {
			return nil, err
		}
	}
}

// readIfAsked reads the single range of resp if it is one of spans. A server
// may answer with one large range that covers them all: that is not read.
func (f *File) readIfAsked(resp *http.Response, spans []Span, read func(io.Reader, string) error) error {
	first, last, err := f.contentRange(resp.Header.Get("Content-Range"))
	if err != nil {
		return err
	}
	for _, sp := range spans {
		if sp.Off == first && sp.Off+sp.Len-1 == last {
			return read(resp.Body, resp.Header.Get("Content-Range"))
		}
	}
	return nil
}

// ReadAt implements io.ReaderAt. It fetches the blocks p covers that are not
// kept yet, neighbouring ones in one request.
func (f *File) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("rangefile: negative offset")
	}
	if off >= f.size {
		return 0, io.EOF
	}
	n := int64(len(p))
	var eof error
	if off+n > f.size {
		n, eof = f.size-off, io.EOF
	}
	if n == 0 {
		return 0, eof
	}
	bs := f.opt.BlockSize
	firstBlock, lastBlock := off/bs, (off+n-1)/bs
	for b := firstBlock; b <= lastBlock; b++ {
		if _, ok := f.blocks[b]; ok {
			continue
		}
		end := b // the last block of this run of missing blocks
		for end < lastBlock {
			if _, ok := f.blocks[end+1]; ok {
				break
			}
			end++
		}
		data, err := f.fetch(b*bs, min((end+1)*bs, f.size)-1)
		if err != nil {
			return 0, err
		}
		for i := b; i <= end; i++ {
			f.blocks[i] = data[(i-b)*bs : min((i-b+1)*bs, int64(len(data)))]
		}
		b = end
	}
	for done := int64(0); done < n; {
		pos := off + done
		block := f.blocks[pos/bs]
		done += int64(copy(p[done:n], block[pos%bs:]))
	}
	return int(n), eof
}
