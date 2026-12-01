package apkpure

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 1, 11, 21, 30, 0, time.UTC)

const (
	expiry  = "2026-12-03T11:21:30+00:00" // now + 2 days: until when the URL is good
	created = "2023-02-04T10:44:36+00:00" // when the app came to APKPure
)

// dlURL is a download URL as the version API gives it.
func dlURL(host, id, name string, code int, size int64) string {
	meta := fmt.Sprintf("dev=Project%%20Moon&t=xapk&s=%d&vn=%s&vc=%d", size, name, code)
	return host + "/b/XAPK/" + id + "?_fn=TGltYnVz&as=d88068&ai=-99274680&at=1796124090&_sa=ai%2Cat&k=23b9e4&c=2%7CGAME_STRATEGY%7C" +
		base64.RawURLEncoding.EncodeToString([]byte(meta))
}

// block is one version of the response, with the bytes that surround the URL
// and the dates in a real one.
func block(url string, dates ...string) []byte {
	var b bytes.Buffer
	b.WriteString("\n\x0cversion_list\x1a\xfd\x12\x12\xfa\x12\n\x0eLimbus Company\"\x1dcom.ProjectMoon.LimbusCompany*\x071.120.0")
	if url != "" {
		b.WriteString("\x05(\x01B\x04XAPKJ")
		b.Write(binary.AppendUvarint(nil, uint64(len(url))))
		b.WriteString(url)
	}
	b.WriteString("\xd2\x01\x90\x02\n\x85\x01\n\x82\x01https://image.winudf.com/v2/image1/banner.jpg?w=150&fakeurl=1")
	for i, d := range dates {
		b.WriteString([]string{"\n\x19", "\x02\x19", "\x02\x19"}[i%3])
		b.WriteString(d)
		b.WriteString("\x1a\x18")
	}
	b.WriteString("63de37140600f9edb02e62e6\x12\x08Strategy")
	return b.Bytes()
}

func response(blocks ...[]byte) []byte {
	return append([]byte("\n\xe1\xba\x06:\xdd\xba\x06\n\x02\x10\x01\x12\x8e\x13"), bytes.Join(blocks, nil)...)
}

const host = "https://download.pureapk.com"

var (
	url120 = dlURL(host, "Y29tLlByb2plY3RNb29u_501_a8842695", "1.120.0", 501, 1479063764)
	url119 = dlURL(host, "Y29tLlByb2plY3RNb29u_494_a7fe41b9", "1.119.1", 494, 1468497151)
	v120   = Version{Name: "1.120.0", Code: 501, Size: 1479063764, URL: url120, Date: time.Date(2026, 11, 26, 3, 6, 58, 0, time.UTC)}
	v119   = Version{Name: "1.119.1", Code: 494, Size: 1468497151, URL: url119, Date: time.Date(2026, 11, 19, 3, 3, 35, 0, time.UTC)}
)

func twoVersions() []byte {
	return response(
		block(url120, expiry, "2026-11-26T03:06:58+00:00", created),
		block(url119, expiry, "2026-11-19T03:03:35+00:00", created),
	)
}

func equal(a, b []Version) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Name != b[i].Name || a[i].Code != b[i].Code || a[i].Size != b[i].Size || a[i].URL != b[i].URL || !a[i].Date.Equal(b[i].Date) {
			return false
		}
	}
	return true
}

func TestParse(t *testing.T) {
	got, err := Parse(twoVersions(), now)
	if err != nil {
		t.Fatal(err)
	}
	if !equal(got, []Version{v120, v119}) {
		t.Errorf("Parse = %+v\nwant %+v", got, []Version{v120, v119})
	}
	for _, v := range got {
		if v.Date.Location() != time.UTC {
			t.Errorf("the date of %s is in %v, want UTC", v.Name, v.Date.Location())
		}
	}
}

func TestParseDateInAnotherZone(t *testing.T) {
	got, err := Parse(response(block(url120, expiry, "2026-11-26T12:06:58+09:00", created)), now)
	if err != nil {
		t.Fatal(err)
	}
	if !got[0].Date.Equal(v120.Date) || got[0].Date.Location() != time.UTC {
		t.Errorf("Date = %v, want %v in UTC", got[0].Date, v120.Date)
	}
}

// TestParseDateAheadOfClock: the clock of APKPure may be ahead of ours. The
// date of a version that is seconds in the future is still its date, and the
// date the app was created is never taken for it.
func TestParseDateAheadOfClock(t *testing.T) {
	ahead := now.Add(30 * time.Second)
	got, err := Parse(response(block(url120, expiry, ahead.Format("2006-01-02T15:04:05+00:00"), created)), now)
	if err != nil {
		t.Fatal(err)
	}
	if !got[0].Date.Equal(ahead) {
		t.Errorf("Date = %v, want %v", got[0].Date, ahead)
	}
}

func TestParseURLExact(t *testing.T) {
	// Printable bytes right after the URL are not a part of it.
	b := block(url120, expiry, "2026-11-26T03:06:58+00:00", created)
	b = bytes.Replace(b, []byte(url120+"\xd2\x01"), []byte(url120+"Zabc\xd2\x01"), 1)
	got, err := Parse(response(b), now)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].URL != url120 {
		t.Errorf("URL = %q\nwant  %q", got[0].URL, url120)
	}
}

func TestParseURLWithoutLength(t *testing.T) {
	// No plausible length before the URL: it ends at the first byte no URL has.
	b := block(url120, expiry, "2026-11-26T03:06:58+00:00", created)
	b = bytes.Replace(b, append([]byte("XAPKJ"), binary.AppendUvarint(nil, uint64(len(url120)))...), []byte("XAPKJ\x00\x00"), 1)
	got, err := Parse(response(b), now)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].URL != url120 {
		t.Errorf("URL = %q\nwant  %q", got[0].URL, url120)
	}
}

func TestParseSkipsBroken(t *testing.T) {
	badMeta := host + "/b/XAPK/abc?c=2%7CGAME_STRATEGY%7C!!!notbase64!!!"
	noCode := host + "/b/XAPK/abc?c=2%7CGAME_STRATEGY%7C" + base64.RawURLEncoding.EncodeToString([]byte("dev=x&t=xapk&s=10&vn=1.0.0"))
	noC := host + "/b/XAPK/abc?_fn=x"
	future := "2026-12-02T00:00:00+00:00"
	got, err := Parse(response(
		block("", expiry, "2026-11-26T03:06:58+00:00", created), // no URL
		block(badMeta, expiry, "2026-11-26T03:06:58+00:00", created),
		block(noCode, expiry, "2026-11-26T03:06:58+00:00", created),
		block(noC, expiry, "2026-11-26T03:06:58+00:00", created),
		block(url120, expiry, future), // no date that is not after now
		block(url120),                 // no date at all
		block(url119, expiry, "2026-11-19T03:03:35+00:00", created),
	), now)
	if err != nil {
		t.Fatal(err)
	}
	if !equal(got, []Version{v119}) {
		t.Errorf("Parse = %+v\nwant only %+v", got, v119)
	}
}

func TestParseNone(t *testing.T) {
	for name, body := range map[string][]byte{
		"empty":       nil,
		"no blocks":   []byte("\n\x02\x10\x01 nothing here"),
		"only broken": response(block("", expiry, created)),
	} {
		if got, err := Parse(body, now); !errors.Is(err, ErrNoVersions) {
			t.Errorf("%s: Parse = %+v, %v, want ErrNoVersions", name, got, err)
		}
	}
}

func TestLatest(t *testing.T) {
	day := func(d, h int) time.Time { return time.Date(2026, 11, d, h, 0, 0, 0, time.UTC) }
	a := Version{Name: "a", Code: 494, Date: day(19, 3)}
	b := Version{Name: "b", Code: 494, Date: day(19, 2)}
	c := Version{Name: "c", Code: 501, Date: day(12, 0)} // a higher code wins over a later date
	d := Version{Name: "d", Code: 494, Date: day(19, 3)}
	for _, tc := range []struct {
		in   []Version
		want string
	}{
		{[]Version{a}, "a"},
		{[]Version{b, a}, "a"},
		{[]Version{a, b}, "a"},
		{[]Version{a, b, c}, "c"},
		{[]Version{c, a}, "c"},
		{[]Version{a, d}, "a"},
		{[]Version{d, a}, "d"},
	} {
		if got := Latest(tc.in); got.Name != tc.want {
			t.Errorf("Latest(%v) = %s, want %s", tc.in, got.Name, tc.want)
		}
	}
}

func TestVersions(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("package_name"); got != "com.ProjectMoon.LimbusCompany" {
			t.Errorf("package_name = %q", got)
		}
		if got := r.URL.Query().Get("hl"); got != "en-US" {
			t.Errorf("hl = %q", got)
		}
		for name, want := range map[string]string{"x-cv": "3172501", "x-sv": "29", "x-abis": "arm64-v8a", "x-gp": "1"} {
			if got := r.Header.Get(name); got != want {
				t.Errorf("header %s = %q, want %q", name, got, want)
			}
		}
		w.Write(twoVersions())
	}))
	defer srv.Close()
	c := Client{HTTP: srv.Client(), URL: srv.URL + "/m/v3/cms/app_version?hl=en-US&package_name="}
	got, err := c.Versions(context.Background(), "com.ProjectMoon.LimbusCompany", now)
	if err != nil {
		t.Fatal(err)
	}
	if !equal(got, []Version{v120, v119}) {
		t.Errorf("Versions = %+v", got)
	}
}

func TestVersionsFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write(twoVersions())
	}))
	c := Client{HTTP: srv.Client(), URL: srv.URL + "/?package_name="}
	if got, err := c.Versions(context.Background(), "x", now); err == nil || errors.Is(err, ErrNoVersions) {
		t.Errorf("a 500: Versions = %+v, %v, want an error that is not ErrNoVersions", got, err)
	}
	srv.Close()
	if _, err := c.Versions(context.Background(), "x", now); err == nil || errors.Is(err, ErrNoVersions) {
		t.Errorf("no server: Versions = %v, want an error that is not ErrNoVersions", err)
	}
}
