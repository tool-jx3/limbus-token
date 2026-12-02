// Package update finds the token of the latest game update and keeps the
// status file up to date with it. The token is read from the Android package
// of the game on APKPure, of which only a few hundred kilobytes are fetched,
// and checked against the official CDN before it is written anywhere.
package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/tool-jx3/limbus-token/internal/apkpure"
	"github.com/tool-jx3/limbus-token/internal/rangefile"
	"github.com/tool-jx3/limbus-token/internal/status"
	"github.com/tool-jx3/limbus-token/internal/token"
	"github.com/tool-jx3/limbus-token/internal/xapk"
)

// ErrFinding marks the errors that say something about what was looked at:
// no version, no token in the package, a token the CDN does not have, an
// older token than the one already published. Every other error is a failure
// to look (the network, a file).
var ErrFinding = errors.New("finding")

// ErrOtherFile reports that the file APKPure serves for a version is not of
// the size the version is listed with: it is the file of another version,
// usually the one before, while the new one is not there yet.
var ErrOtherFile = errors.New("APKPure serves another file than the version it lists")

// findings are the errors of the packages below that are findings.
var findings = []error{
	apkpure.ErrNoVersions,
	ErrOtherFile,
	xapk.ErrNoPack, xapk.ErrNoEntry, xapk.ErrCompressed,
	token.ErrNotFound, token.ErrNotOnCDN,
	rangefile.ErrNoRange,
}

// classify makes err an ErrFinding if it is one of the findings.
func classify(err error) error {
	for _, f := range findings {
		if errors.Is(err, f) {
			return fmt.Errorf("%w: %w", ErrFinding, err)
		}
	}
	return err
}

// Config says where to look.
type Config struct {
	HTTP *http.Client
	// APIURL is the version API of APKPure up to and including "package_name=".
	APIURL string
	// Package is the Android package name of the game.
	Package string
	// Pack is the APK inside the XAPK that holds the game data, and Entry
	// the file in it that holds the download URLs.
	Pack, Entry string
	// VerifyTemplate is the URL of a file every update has on the official
	// CDN, with "{token}".
	VerifyTemplate string
	// LatestURL is a URL of APKPure that leads to the newest package, with
	// "{package}". It is used when the version API fails; empty: never.
	LatestURL string
	Now       func() time.Time
	// PendingWindow is for how long after the date of a version it counts
	// as "not ready yet", rather than as an error, that its file is not on
	// APKPure or its token not on the CDN.
	PendingWindow time.Duration
}

// Defaults is the Config of the real services.
func Defaults() Config {
	return Config{
		HTTP:           &http.Client{Timeout: 60 * time.Second},
		APIURL:         "https://api.pureapk.com/m/v3/cms/app_version?hl=en-US&package_name=",
		Package:        "com.ProjectMoon.LimbusCompany",
		Pack:           "UnityDataAssetPack.apk",
		Entry:          "assets/bin/Data/b7795fcd99db8fe4c8b47c611c67639a",
		VerifyTemplate: "https://downloadcommon.limbuscompanycdn.org/{token}/Assets/Resources_moved/Localize/localize_kr.zip",
		LatestURL:      "https://d.apkpure.net/b/XAPK/{package}?version=latest",
		Now:            time.Now,
		PendingWindow:  6 * time.Hour,
	}
}

// Found is the token of a version, verified.
type Found struct {
	Tokens  token.Tokens
	Version apkpure.Version
	// FileModified is the Last-Modified of the package on APKPure, or zero.
	FileModified time.Time
	// Via is "latest-url" if the package was found through Config.LatestURL.
	Via string
	// Entry is the file the token was read from, if not Config.Entry.
	Entry string
	// Warning says which of the usual ways failed and what was done in its
	// place; empty when none did.
	Warning string
}

// candidate is the newest package APKPure has.
type candidate struct {
	v apkpure.Version
	// file is the package, when finding it meant opening it.
	file    *rangefile.File
	via     string
	warning string
}

// newest returns the newest package: the newest version the version API
// lists or, when the API fails, the file Config.LatestURL leads to.
func newest(ctx context.Context, cfg Config) (candidate, error) {
	versions, err := apkpure.Client{HTTP: cfg.HTTP, URL: cfg.APIURL}.Versions(ctx, cfg.Package, cfg.Now())
	if err == nil {
		return candidate{v: apkpure.Latest(versions)}, nil
	}
	if cfg.LatestURL == "" || ctx.Err() != nil {
		return candidate{}, classify(err)
	}
	c, latestErr := fromLatestURL(ctx, cfg)
	if latestErr != nil {
		return candidate{}, fmt.Errorf("%w; the latest-file URL did not help: %v", classify(err), latestErr)
	}
	c.warning = fmt.Sprintf("the version API of APKPure failed (%v); the newest package was taken from the latest-file URL", err)
	return c, nil
}

// fromLatestURL opens the package Config.LatestURL leads to. What version it
// is, is read from its manifest.json; for the date of the version stands the
// time the file was last modified, or the present time if the server gives
// none.
func fromLatestURL(ctx context.Context, cfg Config) (candidate, error) {
	link := strings.ReplaceAll(cfg.LatestURL, "{package}", url.PathEscape(cfg.Package))
	f, err := rangefile.Open(ctx, cfg.HTTP, link, rangefile.Options{})
	if err != nil {
		return candidate{}, fmt.Errorf("open %s: %w", link, err)
	}
	raw, err := xapk.ReadOuter(f, f.Size(), "manifest.json")
	if err != nil {
		return candidate{}, err
	}
	var manifest struct {
		Package string `json:"package_name"`
		Name    string `json:"version_name"`
		Code    any    `json:"version_code"` // a string in the files of APKPure
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return candidate{}, fmt.Errorf("the manifest of the package: %w", err)
	}
	if manifest.Package != cfg.Package {
		return candidate{}, fmt.Errorf("%w: the latest-file URL leads to the package %q", ErrOtherFile, manifest.Package)
	}
	code, err := strconv.Atoi(strings.TrimSuffix(fmt.Sprint(manifest.Code), ".0"))
	if err != nil || code <= 0 || manifest.Name == "" {
		return candidate{}, fmt.Errorf("the manifest of the package names no version: version_name %q, version_code %v", manifest.Name, manifest.Code)
	}
	date := f.ModTime()
	if date.IsZero() {
		date = cfg.Now().UTC().Truncate(time.Second)
	}
	return candidate{
		v:    apkpure.Version{Name: manifest.Name, Code: code, Size: f.Size(), URL: link, Date: date},
		file: f,
		via:  "latest-url",
	}, nil
}

const (
	// The search for a renamed file reads the files of the package that are
	// stored under scanPrefix and hold at most scanMaxSize bytes (the file
	// with the URLs has 860), and fetches files that lie within scanGap
	// bytes of each other as one range.
	scanPrefix  = "assets/bin/Data/"
	scanMaxSize = 2048
	scanGap     = 64 << 10
)

// read reads the tokens out of the package of c and verifies the token of
// the common CDN. The token of fmod is taken as the package has it. The
// token is looked for in the files named entries, in that order, and if none
// of them has it, in every small file of the package.
func read(ctx context.Context, cfg Config, c candidate, entries ...string) (Found, error) {
	v, f := c.v, c.file
	if f == nil {
		var err error
		if f, err = rangefile.Open(ctx, cfg.HTTP, v.URL, rangefile.Options{}); err != nil {
			return Found{}, fmt.Errorf("open the package of %s (%d) on APKPure: %w", v.Name, v.Code, err)
		}
		// The token of another version would verify just as well: what is
		// read must be the file that was listed.
		if f.Size() != v.Size {
			return Found{}, fmt.Errorf("the package of %s (%d): %w: %d bytes, listed with %d", v.Name, v.Code, ErrOtherFile, f.Size(), v.Size)
		}
	}
	found := Found{Version: v, FileModified: f.ModTime(), Via: c.via}
	entry, how := "", ""
	tried := map[string]bool{"": true}
	for _, name := range entries {
		if tried[name] {
			continue
		}
		tried[name] = true
		data, err := xapk.ReadInner(f, f.Size(), cfg.Pack, name)
		if errors.Is(err, xapk.ErrNoEntry) {
			continue
		}
		if err != nil {
			return Found{}, fmt.Errorf("the package of %s (%d): %w", v.Name, v.Code, err)
		}
		if tokens, err := token.Find(data); err == nil {
			found.Tokens, entry, how = tokens, name, "the name kept from an earlier search"
			break
		}
	}
	if entry == "" {
		var err error
		var searched int
		if found.Tokens, entry, searched, err = search(f, cfg); err != nil {
			return Found{}, fmt.Errorf("the package of %s (%d): %w", v.Name, v.Code, err)
		}
		how = fmt.Sprintf("a search of %d small files", searched)
	}
	warnings := []string{c.warning}
	if entry != cfg.Entry {
		found.Entry = entry
		warnings = append(warnings, fmt.Sprintf("the token is not in %s; it was read from %s (%s): the default name needs updating", cfg.Entry, entry, how))
	}
	found.Warning = join(warnings...)
	if err := (token.Verifier{HTTP: cfg.HTTP, Template: cfg.VerifyTemplate}).Verify(ctx, found.Tokens.Token); err != nil {
		return Found{}, fmt.Errorf("the token of %s (%d): %w", v.Name, v.Code, err)
	}
	return found, nil
}

// search looks for the tokens in every small file of the package: the game
// may have given the file with the URLs another name. It returns the tokens
// with the newest date, the name of their file and how many files were read.
func search(f *rangefile.File, cfg Config) (tokens token.Tokens, entry string, searched int, err error) {
	files, err := xapk.SmallEntries(f, f.Size(), cfg.Pack, scanPrefix, scanMaxSize)
	if err != nil {
		return token.Tokens{}, "", 0, err
	}
	// Files that lie close to each other are fetched as one span.
	var spans []rangefile.Span
	where := make([]int, len(files)) // the span each file is in
	for i, file := range files {
		if n := len(spans); n > 0 && file.Off-(spans[n-1].Off+spans[n-1].Len) <= scanGap {
			spans[n-1].Len = max(spans[n-1].Len, file.Off+file.Len-spans[n-1].Off)
		} else {
			spans = append(spans, rangefile.Span{Off: file.Off, Len: file.Len})
		}
		where[i] = len(spans) - 1
	}
	chunks, err := f.Fetch(spans)
	if err != nil {
		return token.Tokens{}, "", 0, fmt.Errorf("read the small files of %s: %w", cfg.Pack, err)
	}
	best := ""
	for i, file := range files {
		chunk, start := chunks[where[i]], file.Off-spans[where[i]].Off
		data, ok := file.Data(chunk[start:])
		if !ok {
			continue
		}
		found, err := token.Find(data)
		if err != nil {
			continue
		}
		if date, _ := token.Date(found.Token); entry == "" || date > best {
			tokens, entry, best = found, file.Name, date
		}
	}
	if entry == "" {
		return token.Tokens{}, "", 0, fmt.Errorf("%w: neither in %s nor in any of the %d small files under %s of %s",
			token.ErrNotFound, cfg.Entry, len(files), scanPrefix, cfg.Pack)
	}
	return tokens, entry, len(files), nil
}

// join joins the warnings that are not empty.
func join(warnings ...string) string {
	var out []string
	for _, w := range warnings {
		if w != "" {
			out = append(out, w)
		}
	}
	return strings.Join(out, "; ")
}

// notReady reports whether err is how a version looks that APKPure lists
// before it can be used: its file is not there (the download host refuses
// it), the file of another version is still served in its place, or the
// official CDN does not have its token yet. Anything else (a package without
// the file, a file without a token) is not mended by waiting.
func notReady(err error) bool {
	var status *rangefile.StatusError
	if errors.As(err, &status) && status.Code >= 400 && status.Code < 500 {
		return true
	}
	return errors.Is(err, ErrOtherFile) || errors.Is(err, token.ErrNotOnCDN)
}

// Latest returns the verified token of the newest version on APKPure.
func Latest(ctx context.Context, cfg Config) (Found, error) {
	c, err := newest(ctx, cfg)
	if err != nil {
		return Found{}, err
	}
	found, err := read(ctx, cfg, c, cfg.Entry)
	return found, classify(err)
}

// Result is what an update did.
type Result struct {
	// Changed: the status file has a new token.
	Changed bool `json:"changed"`
	// Written: the status file was rewritten, for a new token or only for a
	// new source of the same token.
	Written bool `json:"written"`
	// Pending: the newest version is listed but its token could not be read
	// or verified yet; this is why. Nothing was written.
	Pending string `json:"pending,omitempty"`
	// Warning: a usual way failed and another was taken (the version API
	// failed, the file with the token has another name). The update is good,
	// but something needs a look.
	Warning string `json:"warning,omitempty"`
	// The token the status file holds after the update, and its source.
	Token       string `json:"token,omitempty"`
	FToken      string `json:"f_token,omitempty"`
	CreatedAt   string `json:"created_at,omitempty"`
	Version     string `json:"version,omitempty"`
	VersionCode int    `json:"version_code,omitempty"`
}

// result describes what the status file s holds.
func result(s status.File) Result {
	return Result{
		Token: s.LatestToken.Token, FToken: s.LatestToken.FToken, CreatedAt: s.LatestToken.CreatedAt,
		Version: s.Source.Version, VersionCode: s.Source.VersionCode,
	}
}

// Update brings the status file at statusPath, which need not exist, up to
// date:
//
//   - The newest version on APKPure is the one the file was made from (the
//     same version code and file size): nothing is read or written.
//   - Its token is the token of the file: only the source in the file is
//     rewritten, so that the next update stops at the first case.
//   - Its token is new: the file is rewritten. A token with an older date
//     than the one in the file is an ErrFinding and is not written.
//   - The version is not ready (see notReady) and younger than
//     cfg.PendingWindow: nothing is written and Result.Pending says why.
//     APKPure lists a version before its file is there.
func Update(ctx context.Context, cfg Config, statusPath string) (Result, error) {
	old, have, err := status.Load(statusPath)
	if err != nil {
		return Result{}, err
	}
	c, err := newest(ctx, cfg)
	if err != nil {
		return Result{}, err
	}
	v := c.v
	if have && old.Source.VersionCode == v.Code && old.Source.FileSize == v.Size {
		res := result(old)
		res.Warning = c.warning
		return res, nil
	}

	// The name a search found before is tried before searching again.
	found, err := read(ctx, cfg, c, cfg.Entry, old.Source.Entry)
	if err != nil {
		if ctx.Err() == nil && notReady(err) && cfg.Now().Sub(v.Date) < cfg.PendingWindow {
			res := result(old)
			res.Pending, res.Warning = err.Error(), c.warning
			return res, nil
		}
		return Result{}, classify(err)
	}

	next := status.File{
		LatestToken: status.Latest{
			Token:     found.Tokens.Token,
			FToken:    found.Tokens.FToken,
			CreatedAt: v.Date.UTC().Format("2006-01-02 15:04:05"),
		},
		Source: status.Source{
			Name: "apkpure", Package: cfg.Package, Version: v.Name, VersionCode: v.Code, FileSize: v.Size,
			Via: found.Via, Entry: found.Entry,
		},
	}
	if !found.FileModified.IsZero() {
		next.Source.FileModified = found.FileModified.UTC().Format(time.RFC3339)
	}
	changed := !have || old.LatestToken.Token != next.LatestToken.Token
	if have && changed {
		oldDate, _ := token.Date(old.LatestToken.Token)
		newDate, _ := token.Date(next.LatestToken.Token)
		if newDate < oldDate {
			return Result{}, fmt.Errorf("%w: %s (%d) on APKPure has the token %s, older than the published %s",
				ErrFinding, v.Name, v.Code, next.LatestToken.Token, old.LatestToken.Token)
		}
	}
	if !changed {
		// The same update from another file: the token keeps the time it
		// was first given.
		next.LatestToken = old.LatestToken
	}
	if err := status.Save(statusPath, next); err != nil {
		return Result{}, err
	}
	res := result(next)
	res.Changed, res.Written, res.Warning = changed, true, found.Warning
	return res, nil
}
