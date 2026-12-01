// Package apkpure asks APKPure, a mirror of Google Play, which versions of an
// Android app it has and where their files are.
package apkpure

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ErrNoVersions reports that a response of the version API names no version
// that could be read.
var ErrNoVersions = errors.New("no version in the APKPure response")

// clockSkew is how far ahead of our clock the date of a version may be.
const clockSkew = time.Hour

// maxResponse bounds how much of a response is read.
const maxResponse = 8 << 20

// Version is one file of an app on APKPure.
type Version struct {
	Name string    // version name, "1.120.0"
	Code int       // version code, 501
	Size int64     // bytes of the XAPK
	URL  string    // where to download the XAPK; good for about two days
	Date time.Time // the date APKPure gives the version, in UTC
}

var (
	blockMark = []byte("version_list")
	pathMark  = []byte("/b/XAPK/")
	datePat   = regexp.MustCompile(`\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d[+-]\d\d:\d\d`)
)

// Parse reads a response of the version API: protobuf, of which only the
// strings that are needed are picked out. Every version is a block that
// starts with "version_list" and holds the download URL of its XAPK and three
// dates: until when the URL is good (days after now), the date of the version, and
// when the app came to APKPure. The name, the code and the size of a version
// are in the last parameter of its URL. A block that lacks any of these is
// left out; Parse returns ErrNoVersions when none is left.
func Parse(body []byte, now time.Time) ([]Version, error) {
	var versions []Version
	blocks := bytes.Split(body, blockMark)
	for _, block := range blocks[1:] {
		if v, ok := parseBlock(block, now); ok {
			versions = append(versions, v)
		}
	}
	if len(versions) == 0 {
		return nil, ErrNoVersions
	}
	return versions, nil
}

func parseBlock(block []byte, now time.Time) (Version, bool) {
	raw, ok := downloadURL(block)
	if !ok {
		return Version{}, false
	}
	v := Version{URL: raw}
	if !v.readMeta() {
		return Version{}, false
	}
	// The date of the version is the latest one that is not in the future.
	// The date until when the URL is good is two days ahead; the date of a
	// version may be a little ahead where the clocks differ.
	for _, m := range datePat.FindAll(block, -1) {
		d, err := time.Parse(time.RFC3339, string(m))
		if err != nil || d.After(now.Add(clockSkew)) {
			continue
		}
		if d = d.UTC(); d.After(v.Date) {
			v.Date = d
		}
	}
	return v, !v.Date.IsZero()
}

// downloadURL returns the URL in block whose path has "/b/XAPK/". Its length
// is the protobuf varint before it; where that is no plausible length, the
// URL ends at the first byte that is not printable ASCII.
func downloadURL(block []byte) (string, bool) {
	mark := bytes.Index(block, pathMark)
	if mark < 0 {
		return "", false
	}
	start := max(bytes.LastIndex(block[:mark], []byte("https://")), bytes.LastIndex(block[:mark], []byte("http://")))
	if start < 0 {
		return "", false
	}
	end := start
	for end < len(block) && block[end] > ' ' && block[end] < 0x7f {
		end++
	}
	if end < mark+len(pathMark) {
		return "", false // not one string: something that is no URL lies between
	}
	n := 0
	switch {
	case start >= 2 && block[start-2]&0x80 != 0 && block[start-1]&0x80 == 0:
		n = int(block[start-2]&0x7f) | int(block[start-1])<<7
	case start >= 1 && block[start-1]&0x80 == 0:
		n = int(block[start-1])
	}
	if start+n > mark+len(pathMark) && start+n <= end {
		end = start + n
	}
	return string(block[start:end]), true
}

// readMeta fills the name, the code and the size of v from its URL: the last
// part of the parameter "c" is base64 of "dev=...&t=xapk&s=<size>&vn=<name>&vc=<code>".
func (v *Version) readMeta() bool {
	u, err := url.Parse(v.URL)
	if err != nil {
		return false
	}
	parts := strings.Split(u.Query().Get("c"), "|")
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[len(parts)-1], "="))
	if err != nil {
		return false
	}
	meta, err := url.ParseQuery(string(raw))
	if err != nil {
		return false
	}
	v.Name = meta.Get("vn")
	v.Code, err = strconv.Atoi(meta.Get("vc"))
	if err != nil || v.Code <= 0 || v.Name == "" {
		return false
	}
	v.Size, err = strconv.ParseInt(meta.Get("s"), 10, 64)
	return err == nil && v.Size > 0
}

// Latest returns the newest of vs, which is not empty: the one with the
// highest version code, of those the one with the latest date, and of those
// the first. Files of one version code are builds of the same update for
// different CPUs.
func Latest(vs []Version) Version {
	best := vs[0]
	for _, v := range vs[1:] {
		if v.Code > best.Code || v.Code == best.Code && v.Date.After(best.Date) {
			best = v
		}
	}
	return best
}

// Client asks the version API.
type Client struct {
	HTTP *http.Client
	// URL is the URL of the API up to and including "package_name=".
	URL string
}

// Versions returns the versions of the app pkg, as Parse reads them. The
// request carries the headers the APKPure app sends, as EFForg/apkeep does.
func (c Client) Versions(ctx context.Context, pkg string, now time.Time) ([]Version, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.URL+url.QueryEscape(pkg), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("x-cv", "3172501")
	req.Header.Set("x-sv", "29")
	req.Header.Set("x-abis", "arm64-v8a")
	req.Header.Set("x-gp", "1")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("ask APKPure for the versions: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ask APKPure for the versions: HTTP %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse))
	if err != nil {
		return nil, fmt.Errorf("read the versions from APKPure: %w", err)
	}
	return Parse(body, now)
}
