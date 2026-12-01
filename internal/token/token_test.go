package token

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const (
	lURL = "https://downloadcommon.limbuscompanycdn.org/l20261126_CyAvkL3PNEtM8xcoews6"
	fURL = "https://downloadfmod.limbuscompanycdn.org/f20261126_L5cWdTOpjwgakDkvp30w"
	lTok = "l20261126_CyAvkL3PNEtM8xcoews6"
	fTok = "f20261126_L5cWdTOpjwgakDkvp30w"
)

// unityString is how a Unity serialized file stores a string: a 4-byte
// little-endian length, the bytes, and zeros up to a multiple of 4.
func unityString(s string) []byte {
	b := binary.LittleEndian.AppendUint32(nil, uint32(len(s)))
	b = append(b, s...)
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	return b
}

// rawString is a string with its length but without the padding.
func rawString(s string) []byte {
	return append(binary.LittleEndian.AppendUint32(nil, uint32(len(s))), s...)
}

func join(parts ...[]byte) []byte { return bytes.Join(parts, nil) }

func TestFind(t *testing.T) {
	noise := []byte{0, 0, 0, 0x16, 0, 0, 3, 0x5c, '6', '0', '0', '0', '.', '3', 0}
	data := join(noise, unityString(lURL), unityString(fURL), noise)
	got, err := Find(data)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Tokens{Token: lTok, FToken: fTok}); got != want {
		t.Errorf("Find = %+v, want %+v", got, want)
	}
}

func TestFindLengthPrefix(t *testing.T) {
	if len(fURL)%4 != 0 {
		t.Fatalf("the fmod URL is %d bytes: the test needs a multiple of 4", len(fURL))
	}
	// Both strings are followed at once by bytes that could belong to a token.
	data := join(rawString(lURL), []byte("AB"), rawString(fURL), []byte("K\x00\x00\x00"))
	got, err := Find(data)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Tokens{Token: lTok, FToken: fTok}); got != want {
		t.Errorf("Find = %+v, want %+v", got, want)
	}
}

func TestFindWithoutPrefix(t *testing.T) {
	data := join([]byte{0xff, 0xff, 0xff, 0xff}, []byte(lURL), []byte{0, 0}, []byte("xx"), []byte(fURL), []byte("\n"))
	got, err := Find(data)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Tokens{Token: lTok, FToken: fTok}); got != want {
		t.Errorf("Find = %+v, want %+v", got, want)
	}
}

func TestFindWithoutScheme(t *testing.T) {
	got, err := Find([]byte("\x00downloadcommon.limbuscompanycdn.org/" + lTok + "\x00"))
	if err != nil {
		t.Fatal(err)
	}
	if got.Token != lTok {
		t.Errorf("Token = %q, want %q", got.Token, lTok)
	}
}

func TestFindNewest(t *testing.T) {
	older := "https://downloadcommon.limbuscompanycdn.org/l20261119_4Eq_wJ8_ZGT2-Y1MVwFc"
	for _, data := range [][]byte{
		join(unityString(older), unityString(lURL)),
		join(unityString(lURL), unityString(older)),
	} {
		got, err := Find(data)
		if err != nil {
			t.Fatal(err)
		}
		if got.Token != lTok {
			t.Errorf("Token = %q, want the newer %q", got.Token, lTok)
		}
	}
}

func TestFindPathAfterToken(t *testing.T) {
	got, err := Find(unityString(lURL + "/Assets/x.json"))
	if err != nil {
		t.Fatal(err)
	}
	if got.Token != lTok {
		t.Errorf("Token = %q, want %q", got.Token, lTok)
	}
}

func TestFindNoFmod(t *testing.T) {
	got, err := Find(unityString(lURL))
	if err != nil {
		t.Fatal(err)
	}
	if want := (Tokens{Token: lTok}); got != want {
		t.Errorf("Find = %+v, want %+v", got, want)
	}
	// An fmod token of another shape counts as none.
	got, err = Find(join(unityString(lURL), unityString("https://downloadfmod.limbuscompanycdn.org/serverinfos.json")))
	if err != nil || got.FToken != "" {
		t.Errorf("Find = %+v, %v, want no FToken and no error", got, err)
	}
}

func TestFindNone(t *testing.T) {
	for name, data := range map[string][]byte{
		"empty":       nil,
		"other host":  unityString(fURL),
		"not a token": unityString("https://downloadcommon.limbuscompanycdn.org/serverinfos_nRtXsw5JLHS4z5PsiNio.json"),
		"short":       unityString("https://downloadcommon.limbuscompanycdn.org/l20261126_abc"),
		"bad date":    unityString("https://downloadcommon.limbuscompanycdn.org/l2026112x_CyAvkL3PNEtM8xcoews6"),
		"host only":   unityString("https://downloadcommon.limbuscompanycdn.org/"),
	} {
		if got, err := Find(data); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: Find = %+v, %v, want ErrNotFound", name, got, err)
		}
	}
}

func TestDate(t *testing.T) {
	if d, ok := Date(lTok); d != "20261126" || !ok {
		t.Errorf("Date(%q) = %q, %v", lTok, d, ok)
	}
	if d, ok := Date(fTok); d != "20261126" || !ok {
		t.Errorf("Date(%q) = %q, %v", fTok, d, ok)
	}
	for _, bad := range []string{"", "x", "l2026112", "l2026112x_abcdefgh"} {
		if d, ok := Date(bad); d != "" || ok {
			t.Errorf("Date(%q) = %q, %v, want none", bad, d, ok)
		}
	}
}

func TestVerify(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodGet || r.Header.Get("Range") != "bytes=0-0" {
			t.Errorf("request %s with Range %q, want GET with bytes=0-0", r.Method, r.Header.Get("Range"))
		}
		switch {
		case strings.HasPrefix(r.URL.Path, "/l20261126_partialAAAAAAAAAA/"):
			w.Header().Set("Content-Range", "bytes 0-0/100")
			w.WriteHeader(http.StatusPartialContent)
			w.Write([]byte("P"))
		case strings.HasPrefix(r.URL.Path, "/l20261126_fullAAAAAAAAAAAAA/"):
			w.Write([]byte("PK"))
		case strings.HasPrefix(r.URL.Path, "/l20261126_brokenAAAAAAAAAAA/"):
			w.WriteHeader(http.StatusBadGateway)
		default:
			http.NotFound(w, r)
		}
	}))
	v := Verifier{HTTP: srv.Client(), Template: srv.URL + "/{token}/Assets/localize_kr.zip"}
	ctx := context.Background()

	for _, good := range []string{"l20261126_partialAAAAAAAAAA", "l20261126_fullAAAAAAAAAAAAA"} {
		if err := v.Verify(ctx, good); err != nil {
			t.Errorf("Verify(%s) = %v, want nil", good, err)
		}
	}
	if err := v.Verify(ctx, "l20261126_missingAAAAAAAAAA"); !errors.Is(err, ErrNotOnCDN) {
		t.Errorf("a 404: Verify = %v, want ErrNotOnCDN", err)
	}
	if err := v.Verify(ctx, "l20261126_brokenAAAAAAAAAAA"); err == nil || errors.Is(err, ErrNotOnCDN) {
		t.Errorf("a 502: Verify = %v, want an error that is not ErrNotOnCDN", err)
	}

	before := requests.Load()
	for _, bad := range []string{"", "../../etc", "l20261126_abc/def", "f20261126_L5cWdTOpjwgakDkvp30w"} {
		if err := v.Verify(ctx, bad); !errors.Is(err, ErrNotOnCDN) {
			t.Errorf("Verify(%q) = %v, want ErrNotOnCDN", bad, err)
		}
	}
	if requests.Load() != before {
		t.Error("a token of the wrong shape was sent to the CDN")
	}

	srv.Close()
	if err := v.Verify(ctx, "l20261126_partialAAAAAAAAAA"); err == nil || errors.Is(err, ErrNotOnCDN) {
		t.Errorf("no server: Verify = %v, want an error that is not ErrNotOnCDN", err)
	}
}
