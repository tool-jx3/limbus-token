// Package update finds the token of the latest game update and keeps the
// status file up to date with it. The token is read from the Android package
// of the game on APKPure, of which only a few hundred kilobytes are fetched,
// and checked against the official CDN before it is written anywhere.
package update

import (
	"context"
	"errors"
	"fmt"
	"net/http"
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
	Now            func() time.Time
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
}

// newest asks APKPure for the versions and returns the newest.
func newest(ctx context.Context, cfg Config) (apkpure.Version, error) {
	versions, err := apkpure.Client{HTTP: cfg.HTTP, URL: cfg.APIURL}.Versions(ctx, cfg.Package, cfg.Now())
	if err != nil {
		return apkpure.Version{}, classify(err)
	}
	return apkpure.Latest(versions), nil
}

// read reads the tokens out of the package of v and verifies the token of
// the common CDN. The token of fmod is taken as the package has it.
func read(ctx context.Context, cfg Config, v apkpure.Version) (Found, error) {
	f, err := rangefile.Open(ctx, cfg.HTTP, v.URL, rangefile.Options{})
	if err != nil {
		return Found{}, fmt.Errorf("open the package of %s (%d) on APKPure: %w", v.Name, v.Code, err)
	}
	// The token of another version would verify just as well: what is read
	// must be the file that was listed.
	if f.Size() != v.Size {
		return Found{}, fmt.Errorf("the package of %s (%d): %w: %d bytes, listed with %d", v.Name, v.Code, ErrOtherFile, f.Size(), v.Size)
	}
	data, err := xapk.ReadInner(f, f.Size(), cfg.Pack, cfg.Entry)
	if err != nil {
		return Found{}, fmt.Errorf("the package of %s (%d): %w", v.Name, v.Code, err)
	}
	tokens, err := token.Find(data)
	if err != nil {
		return Found{}, fmt.Errorf("%s in %s of %s (%d): %w", cfg.Entry, cfg.Pack, v.Name, v.Code, err)
	}
	if err := (token.Verifier{HTTP: cfg.HTTP, Template: cfg.VerifyTemplate}).Verify(ctx, tokens.Token); err != nil {
		return Found{}, fmt.Errorf("the token of %s (%d): %w", v.Name, v.Code, err)
	}
	return Found{Tokens: tokens, Version: v, FileModified: f.ModTime()}, nil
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
	v, err := newest(ctx, cfg)
	if err != nil {
		return Found{}, err
	}
	found, err := read(ctx, cfg, v)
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
	v, err := newest(ctx, cfg)
	if err != nil {
		return Result{}, err
	}
	if have && old.Source.VersionCode == v.Code && old.Source.FileSize == v.Size {
		return result(old), nil
	}

	found, err := read(ctx, cfg, v)
	if err != nil {
		if ctx.Err() == nil && notReady(err) && cfg.Now().Sub(v.Date) < cfg.PendingWindow {
			res := result(old)
			res.Pending = err.Error()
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
	res.Changed, res.Written = changed, true
	return res, nil
}
