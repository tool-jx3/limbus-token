// Package token finds the CDN tokens of a game update in the bytes of a game
// file and checks a token against the official CDN.
package token

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

// ErrNotFound reports that the bytes hold no token of the common CDN.
var ErrNotFound = errors.New("no CDN token in the file")

// ErrNotOnCDN reports that the official CDN does not serve the token.
var ErrNotOnCDN = errors.New("the CDN does not have this token")

// Tokens are the tokens one game update carries.
type Tokens struct {
	// Token is the token of downloadcommon.limbuscompanycdn.org, the one
	// the language packs are under ("l20261126_...").
	Token string
	// FToken is the token of downloadfmod.limbuscompanycdn.org
	// ("f20261126_..."), or empty when the file has none.
	FToken string
}

const (
	commonHost = "downloadcommon.limbuscompanycdn.org/"
	fmodHost   = "downloadfmod.limbuscompanycdn.org/"
	// maxURL bounds the length a string holding one of the URLs may claim.
	maxURL = 256
)

var (
	commonPattern = regexp.MustCompile(`^l(\d{8})_[A-Za-z0-9_-]{8,40}$`)
	fmodPattern   = regexp.MustCompile(`^f(\d{8})_[A-Za-z0-9_-]{8,40}$`)
)

// Find returns the tokens in data, the bytes of the game file that holds the
// download URLs. A URL is read as the game stores it, a string with its
// length in the four bytes before it, so that bytes that happen to follow the
// string are not taken for a part of the token; where those four bytes are no
// plausible length, the token ends at the first byte no token has. Of several
// tokens of one host the one with the latest date is returned.
func Find(data []byte) (Tokens, error) {
	t := Tokens{
		Token:  newest(data, commonHost, commonPattern),
		FToken: newest(data, fmodHost, fmodPattern),
	}
	if t.Token == "" {
		return Tokens{}, ErrNotFound
	}
	return t, nil
}

// Date returns the eight digits of the date in a token: "20261126" of
// "l20261126_CyAvkL3PNEtM8xcoews6".
func Date(token string) (string, bool) {
	for _, p := range []*regexp.Regexp{commonPattern, fmodPattern} {
		if m := p.FindStringSubmatch(token); m != nil {
			return m[1], true
		}
	}
	return "", false
}

// newest returns the token with the latest date among the URLs of host in
// data that match pattern, the first of them on a tie, or "".
func newest(data []byte, host string, pattern *regexp.Regexp) string {
	best, bestDate := "", ""
	for from := 0; ; {
		i := bytes.Index(data[from:], []byte(host))
		if i < 0 {
			return best
		}
		i += from
		from = i + len(host)

		start := i
		for _, scheme := range []string{"https://", "http://"} {
			if bytes.HasSuffix(data[:i], []byte(scheme)) {
				start = i - len(scheme)
				break
			}
		}
		limit := len(data)
		if start >= 4 {
			n := int(binary.LittleEndian.Uint32(data[start-4 : start]))
			if n > from-start && n <= maxURL && start+n <= len(data) {
				limit = start + n
			}
		}
		end := from
		for end < limit && isTokenByte(data[end]) {
			end++
		}
		m := pattern.FindSubmatch(data[from:end])
		if m == nil {
			continue
		}
		if date := string(m[1]); best == "" || date > bestDate {
			best, bestDate = string(m[0]), date
		}
	}
}

func isTokenByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-'
}

// Verifier checks tokens against the official CDN.
type Verifier struct {
	HTTP *http.Client
	// Template is the URL of a file every update has, with "{token}" where
	// the token goes.
	Template string
}

// Verify asks the CDN for the first byte of the file of Template under token.
// It returns nil when the CDN has it, an error that is ErrNotOnCDN when the
// CDN says it does not (or token is not of the shape of a token, which is
// never sent), and any other error when the CDN could not be asked.
func (v Verifier) Verify(ctx context.Context, token string) error {
	if !commonPattern.MatchString(token) {
		return fmt.Errorf("%w: %q is not of the shape of a token", ErrNotOnCDN, token)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.ReplaceAll(v.Template, "{token}", token), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Range", "bytes=0-0")
	resp, err := v.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("ask the CDN for %s: %w", token, err)
	}
	// The body is not read: a CDN that ignores the range sends the whole file.
	resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusPartialContent:
		return nil
	case resp.StatusCode >= 500:
		return fmt.Errorf("ask the CDN for %s: HTTP %s", token, resp.Status)
	default:
		return fmt.Errorf("%w: %s, HTTP %s", ErrNotOnCDN, token, resp.Status)
	}
}
