package update

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tool-jx3/limbus-token/internal/status"
	"github.com/tool-jx3/limbus-token/internal/updatetest"
)

var (
	now = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	v119 = updatetest.Version{
		Name: "1.119.1", Code: 494,
		Date:     time.Date(2026, 11, 19, 3, 3, 35, 0, time.UTC),
		Modified: time.Date(2026, 11, 19, 3, 6, 15, 0, time.UTC),
		Token:    "l20261119_4Eq_wJ8_ZGT2-Y1MVwFc", FToken: "f20261119_0amASwuJkVvnZlEZ8KTe",
	}
	v120 = updatetest.Version{
		Name: "1.120.0", Code: 501,
		Date:     time.Date(2026, 11, 26, 3, 6, 58, 0, time.UTC),
		Modified: time.Date(2026, 11, 26, 3, 51, 23, 0, time.UTC),
		Token:    "l20261126_CyAvkL3PNEtM8xcoews6", FToken: "f20261126_L5cWdTOpjwgakDkvp30w",
	}
)

type fixture struct {
	*updatetest.World
	cfg  Config
	path string
}

func setup(t *testing.T, versions ...updatetest.Version) *fixture {
	t.Helper()
	w := updatetest.New(t)
	w.Set(versions...)
	return &fixture{
		World: w,
		cfg: Config{
			HTTP:           w.Client(),
			APIURL:         w.APIURL(),
			Package:        updatetest.Package,
			Pack:           updatetest.Pack,
			Entry:          updatetest.Entry,
			VerifyTemplate: w.VerifyTemplate(),
			LatestURL:      w.LatestURL(),
			Now:            func() time.Time { return now },
			PendingWindow:  6 * time.Hour,
		},
		path: filepath.Join(t.TempDir(), "status.json"),
	}
}

func (f *fixture) update(t *testing.T) (Result, error) {
	t.Helper()
	return Update(context.Background(), f.cfg, f.path)
}

func (f *fixture) mustUpdate(t *testing.T) Result {
	t.Helper()
	res, err := f.update(t)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func (f *fixture) file(t *testing.T) string {
	t.Helper()
	text, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

func (f *fixture) status(t *testing.T) status.File {
	t.Helper()
	s, ok, err := status.Load(f.path)
	if err != nil || !ok {
		t.Fatalf("the status file: %v, %v", ok, err)
	}
	return s
}

func statusOf(v updatetest.Version) status.File {
	return status.File{
		LatestToken: status.Latest{Token: v.Token, FToken: v.FToken, CreatedAt: v.Date.Format("2006-01-02 15:04:05")},
		Source: status.Source{
			Name: "apkpure", Package: updatetest.Package, Version: v.Name, VersionCode: v.Code,
			FileSize: updatetest.Size(v), FileModified: v.Modified.Format(time.RFC3339),
		},
	}
}

func TestDefaults(t *testing.T) {
	d := Defaults()
	for name, pair := range map[string][2]string{
		"APIURL":         {d.APIURL, "https://api.pureapk.com/m/v3/cms/app_version?hl=en-US&package_name="},
		"Package":        {d.Package, "com.ProjectMoon.LimbusCompany"},
		"Pack":           {d.Pack, "UnityDataAssetPack.apk"},
		"Entry":          {d.Entry, "assets/bin/Data/b7795fcd99db8fe4c8b47c611c67639a"},
		"VerifyTemplate": {d.VerifyTemplate, "https://downloadcommon.limbuscompanycdn.org/{token}/Assets/Resources_moved/Localize/localize_kr.zip"},
		"LatestURL":      {d.LatestURL, "https://d.apkpure.net/b/XAPK/{package}?version=latest"},
	} {
		if pair[0] != pair[1] {
			t.Errorf("%s = %q, want %q", name, pair[0], pair[1])
		}
	}
	if d.PendingWindow != 6*time.Hour {
		t.Errorf("PendingWindow = %v, want 6h", d.PendingWindow)
	}
	if d.HTTP == nil || d.HTTP.Timeout != 60*time.Second || d.Now == nil {
		t.Errorf("HTTP = %+v, Now set: %v", d.HTTP, d.Now != nil)
	}
}

func TestLatest(t *testing.T) {
	f := setup(t, v119, v120)
	got, err := Latest(context.Background(), f.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got.Tokens.Token != v120.Token || got.Tokens.FToken != v120.FToken {
		t.Errorf("Tokens = %+v", got.Tokens)
	}
	if got.Version.Name != "1.120.0" || got.Version.Code != 501 || !got.Version.Date.Equal(v120.Date) || got.Version.Size != updatetest.Size(v120) {
		t.Errorf("Version = %+v", got.Version)
	}
	if !got.FileModified.Equal(v120.Modified) {
		t.Errorf("FileModified = %v, want %v", got.FileModified, v120.Modified)
	}
}

func TestUpdateFirst(t *testing.T) {
	f := setup(t, v119, v120)
	res := f.mustUpdate(t)
	want := Result{Changed: true, Written: true, Token: v120.Token, FToken: v120.FToken, CreatedAt: "2026-11-26 03:06:58", Version: "1.120.0", VersionCode: 501}
	if res != want {
		t.Errorf("Update = %+v\nwant     %+v", res, want)
	}
	if got := f.status(t); got != statusOf(v120) {
		t.Errorf("the file holds %+v\nwant           %+v", got, statusOf(v120))
	}
	if got := f.status(t).Source.FileModified; got != "2026-11-26T03:51:23Z" {
		t.Errorf("file_modified = %q", got)
	}
}

func TestUpdateSameSource(t *testing.T) {
	f := setup(t, v119, v120)
	f.mustUpdate(t)
	before, dl, cdn := f.file(t), f.Count("dl"), f.Count("cdn")
	res := f.mustUpdate(t)
	want := Result{Token: v120.Token, FToken: v120.FToken, CreatedAt: "2026-11-26 03:06:58", Version: "1.120.0", VersionCode: 501}
	if res != want {
		t.Errorf("Update = %+v\nwant     %+v", res, want)
	}
	if f.file(t) != before {
		t.Error("the file changed")
	}
	if f.Count("dl") != dl || f.Count("cdn") != cdn {
		t.Errorf("an update with nothing new made %d download and %d CDN requests", f.Count("dl")-dl, f.Count("cdn")-cdn)
	}
}

func TestUpdateSameTokenNewSource(t *testing.T) {
	f := setup(t, v120)
	f.mustUpdate(t)
	// The same update comes again as another file: a later date, another size.
	again := v120
	again.Padding = 100
	again.Date = v120.Date.Add(22 * time.Hour)
	again.Modified = v120.Modified.Add(22 * time.Hour)
	f.Set(v120, again)
	res := f.mustUpdate(t)
	if res.Changed || !res.Written || res.Token != v120.Token {
		t.Errorf("Update = %+v, want unchanged but written", res)
	}
	got, want := f.status(t), statusOf(v120)
	want.Source = statusOf(again).Source
	if got != want {
		t.Errorf("the file holds %+v\nwant           %+v", got, want)
	}
	if got.LatestToken.CreatedAt != "2026-11-26 03:06:58" {
		t.Errorf("created_at moved to %q with the same token", got.LatestToken.CreatedAt)
	}
	dl := f.Count("dl")
	if res := f.mustUpdate(t); res.Changed || res.Written {
		t.Errorf("the next Update = %+v, want nothing", res)
	}
	if f.Count("dl") != dl {
		t.Error("the next Update read the package again")
	}
}

func TestUpdateNewToken(t *testing.T) {
	f := setup(t, v119)
	f.mustUpdate(t)
	f.Set(v119, v120)
	res := f.mustUpdate(t)
	if !res.Changed || !res.Written || res.Token != v120.Token || res.CreatedAt != "2026-11-26 03:06:58" {
		t.Errorf("Update = %+v", res)
	}
	if got := f.status(t); got != statusOf(v120) {
		t.Errorf("the file holds %+v", got)
	}
}

func TestUpdateOlderToken(t *testing.T) {
	f := setup(t, v120)
	f.mustUpdate(t)
	before := f.file(t)
	// A higher version code that carries an older token.
	odd := v119
	odd.Code = 502
	f.Set(v120, odd)
	res, err := f.update(t)
	if !errors.Is(err, ErrFinding) {
		t.Errorf("Update = %+v, %v, want ErrFinding", res, err)
	}
	if f.file(t) != before {
		t.Error("an older token replaced a newer one")
	}
}

func TestUpdateSameDayToken(t *testing.T) {
	f := setup(t, v120)
	f.mustUpdate(t)
	fix := v120
	fix.Code = 502
	fix.Name = "1.120.1"
	fix.Token = "l20261126_AAAAAAAAAAAAAAAAAAAA"
	f.Set(v120, fix)
	res := f.mustUpdate(t)
	if !res.Changed || res.Token != fix.Token {
		t.Errorf("Update = %+v, want the token of the same day", res)
	}
}

// notReadyVersions are the ways a version is listed before it can be used: APKPure
// does not have its file yet, still serves the file of the version before, or
// the CDN does not have its token yet.
func notReadyVersions(base updatetest.Version) map[string]updatetest.Version {
	noFile, oldFile, notOnCDN := base, base, base
	noFile.NoFile = true
	before := v119
	before.Padding = 512 // another size than the listed version
	oldFile.Serves = &before
	notOnCDN.NotOnCDN = true
	return map[string]updatetest.Version{"no file": noFile, "the file of the version before": oldFile, "not on the CDN": notOnCDN}
}

// brokenVersions are the ways the package of a version is not what is expected, which
// waiting does not mend.
func brokenVersions(base updatetest.Version) map[string]updatetest.Version {
	noEntry, noToken := base, base
	noEntry.NoEntry = true
	noToken.Token, noToken.FToken = "", ""
	return map[string]updatetest.Version{"no entry": noEntry, "no token": noToken}
}

// TestBrokenIsNeverPending: a package without the file or without a token
// fails at once, also on the day the version came out.
func TestBrokenIsNeverPending(t *testing.T) {
	fresh := v120
	fresh.Date = now.Add(-time.Hour)
	for name, v := range brokenVersions(fresh) {
		t.Run(name, func(t *testing.T) {
			f := setup(t, v119)
			f.mustUpdate(t)
			before := f.file(t)
			f.Set(v119, v)
			res, err := f.update(t)
			if !errors.Is(err, ErrFinding) || res.Pending != "" {
				t.Errorf("Update = %+v, %v, want ErrFinding", res, err)
			}
			if f.file(t) != before {
				t.Error("the file changed")
			}
		})
	}
}

// TestOldFileIsNotTaken: APKPure lists the new version while its URL still
// serves the package of the version before. The token of that package is a
// real one and would verify; it must not be recorded as the new version's.
func TestOldFileIsNotTaken(t *testing.T) {
	before := v119
	before.Padding = 512
	listed := v120
	listed.Date = now.Add(-7 * time.Hour) // past the window: an error, not pending
	listed.Serves = &before
	f := setup(t, v119)
	f.mustUpdate(t)
	old := f.file(t)
	f.Set(v119, listed)
	res, err := f.update(t)
	if !errors.Is(err, ErrFinding) {
		t.Errorf("Update = %+v, %v, want ErrFinding", res, err)
	}
	if f.file(t) != old {
		t.Errorf("the status file was rewritten from the wrong package:\n%s", f.file(t))
	}
	if got, err := Latest(context.Background(), f.cfg); !errors.Is(err, ErrFinding) {
		t.Errorf("Latest = %+v, %v, want ErrFinding", got, err)
	}
}

func TestPending(t *testing.T) {
	fresh := v120
	fresh.Date = now.Add(-time.Hour)
	for name, v := range notReadyVersions(fresh) {
		t.Run(name, func(t *testing.T) {
			f := setup(t, v119)
			f.mustUpdate(t)
			before := f.file(t)
			f.Set(v119, v)
			res, err := f.update(t)
			if err != nil {
				t.Fatalf("Update = %v, want pending", err)
			}
			if res.Pending == "" || res.Changed || res.Written {
				t.Errorf("Update = %+v, want pending and nothing written", res)
			}
			if res.Token != v119.Token {
				t.Errorf("Token = %q, want the one of the file", res.Token)
			}
			if f.file(t) != before {
				t.Error("the file changed")
			}
			// Once the version is ready, the next update takes it.
			ready := fresh
			f.Set(v119, ready)
			if res := f.mustUpdate(t); !res.Changed || res.Token != v120.Token || res.Pending != "" {
				t.Errorf("Update once ready = %+v", res)
			}
		})
	}
}

func TestPendingWithoutStatus(t *testing.T) {
	fresh := v120
	fresh.Date = now.Add(-time.Hour)
	fresh.NoFile = true
	f := setup(t, fresh)
	res, err := f.update(t)
	if err != nil || res.Pending == "" || res.Written {
		t.Errorf("Update = %+v, %v, want pending", res, err)
	}
	if _, err := os.Stat(f.path); !os.IsNotExist(err) {
		t.Error("a status file was written")
	}
}

func TestNotPendingAfterWindow(t *testing.T) {
	old := v120
	old.Date = now.Add(-7 * time.Hour)
	for name, v := range notReadyVersions(old) {
		t.Run(name, func(t *testing.T) {
			f := setup(t, v119)
			f.mustUpdate(t)
			before := f.file(t)
			f.Set(v119, v)
			res, err := f.update(t)
			if err == nil {
				t.Fatalf("Update = %+v, want an error", res)
			}
			// A download that answers 404 is a failure to look, not a finding.
			if wantFinding := name != "no file"; errors.Is(err, ErrFinding) != wantFinding {
				t.Errorf("Update = %v; is a finding: %v, want %v", err, !wantFinding, wantFinding)
			}
			if f.file(t) != before {
				t.Error("the file changed")
			}
		})
	}
}

func TestNoToken(t *testing.T) {
	v := v120
	v.Token, v.FToken = "", ""
	f := setup(t, v)
	if res, err := f.update(t); !errors.Is(err, ErrFinding) {
		t.Errorf("Update = %+v, %v, want ErrFinding", res, err)
	}
	if _, err := Latest(context.Background(), f.cfg); !errors.Is(err, ErrFinding) {
		t.Errorf("Latest = %v, want ErrFinding", err)
	}
}

func TestAPIFails(t *testing.T) {
	f := setup(t, v120)
	f.cfg.LatestURL = "" // no other way to the newest file
	f.FailAPI(500)
	if res, err := f.update(t); err == nil || errors.Is(err, ErrFinding) || res.Pending != "" {
		t.Errorf("a 500: Update = %+v, %v, want an error that is no finding", res, err)
	}
	f.FailAPI(0)
	f.EmptyAPI()
	if res, err := f.update(t); !errors.Is(err, ErrFinding) {
		t.Errorf("an empty answer: Update = %+v, %v, want ErrFinding", res, err)
	}
	if _, err := os.Stat(f.path); !os.IsNotExist(err) {
		t.Error("a status file was written")
	}
}

func TestBrokenStatus(t *testing.T) {
	f := setup(t, v120)
	if err := os.WriteFile(f.path, []byte(`{"latest_token":`), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := f.update(t)
	if err == nil || errors.Is(err, ErrFinding) {
		t.Errorf("Update = %+v, %v, want an error that is no finding", res, err)
	}
	if f.file(t) != `{"latest_token":` {
		t.Error("the broken file was replaced")
	}
	if n := f.Count("api") + f.Count("dl") + f.Count("cdn"); n != 0 {
		t.Errorf("%d requests were made with a broken status file", n)
	}
}

func TestNoFToken(t *testing.T) {
	v := v120
	v.FToken = ""
	f := setup(t, v)
	res := f.mustUpdate(t)
	if !res.Changed || res.FToken != "" {
		t.Errorf("Update = %+v", res)
	}
	if got := f.status(t).LatestToken.FToken; got != "" {
		t.Errorf("f_token = %q", got)
	}
}

func TestNoLastModified(t *testing.T) {
	v := v120
	v.Modified = time.Time{}
	f := setup(t, v)
	f.mustUpdate(t)
	if got := f.status(t).Source.FileModified; got != "" {
		t.Errorf("file_modified = %q without a Last-Modified", got)
	}
}

func TestCancelled(t *testing.T) {
	f := setup(t, v120)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := Update(ctx, f.cfg, f.path)
	if err == nil || errors.Is(err, ErrFinding) || res.Pending != "" {
		t.Errorf("Update with a cancelled context = %+v, %v, want an error that is no finding", res, err)
	}
}

const renamed = "assets/bin/Data/0123456789abcdef0123456789abcdef"

// TestLatestURL: the version API fails; the newest file is found through the
// URL that leads to it, and its version is read from its own manifest.
func TestLatestURL(t *testing.T) {
	for name, breakAPI := range map[string]func(f *fixture){
		"the API answers 500":     func(f *fixture) { f.FailAPI(500) },
		"the API answers nothing": func(f *fixture) { f.EmptyAPI() },
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t, v119, v120)
			breakAPI(f)
			res := f.mustUpdate(t)
			if !res.Changed || !res.Written || res.Token != v120.Token || res.Version != "1.120.0" || res.VersionCode != 501 {
				t.Errorf("Update = %+v", res)
			}
			if !strings.Contains(res.Warning, "version API") {
				t.Errorf("Warning = %q, want it to say that the version API failed", res.Warning)
			}
			// No date from the API: the time the file was last modified stands in.
			if res.CreatedAt != "2026-11-26 03:51:23" {
				t.Errorf("CreatedAt = %q, want the Last-Modified of the file", res.CreatedAt)
			}
			want := statusOf(v120)
			want.LatestToken.CreatedAt = "2026-11-26 03:51:23"
			want.Source.Via = "latest-url"
			if got := f.status(t); got != want {
				t.Errorf("the file holds %+v\nwant           %+v", got, want)
			}
			if f.Count("latest") != 1 {
				t.Errorf("%d requests to the latest-file URL, want 1", f.Count("latest"))
			}

			// Nothing new: the package is not read again, and the warning stays.
			cdn := f.Count("cdn")
			res = f.mustUpdate(t)
			if res.Changed || res.Written || res.Token != v120.Token || !strings.Contains(res.Warning, "version API") {
				t.Errorf("the second Update = %+v", res)
			}
			if f.Count("cdn") != cdn {
				t.Error("the second Update verified a token again")
			}
		})
	}
}

func TestLatestURLWithoutLastModified(t *testing.T) {
	v := v120
	v.Modified = time.Time{}
	f := setup(t, v)
	f.FailAPI(500)
	res := f.mustUpdate(t)
	if want := now.Format("2006-01-02 15:04:05"); res.CreatedAt != want {
		t.Errorf("CreatedAt = %q, want the time of the update %q", res.CreatedAt, want)
	}
}

func TestLatestURLFailsToo(t *testing.T) {
	f := setup(t, v120)
	f.FailAPI(500)
	f.NoLatest()
	res, err := f.update(t)
	if err == nil || errors.Is(err, ErrFinding) {
		t.Fatalf("Update = %+v, %v, want an error that is no finding", res, err)
	}
	if !strings.Contains(err.Error(), "500") || !strings.Contains(err.Error(), "404") {
		t.Errorf("the error %q does not tell of both failures", err)
	}
	// An API that answers, but with nothing, stays a finding.
	f.FailAPI(0)
	f.EmptyAPI()
	if _, err := f.update(t); !errors.Is(err, ErrFinding) {
		t.Errorf("Update = %v, want ErrFinding", err)
	}
}

func TestLatestURLOtherPackage(t *testing.T) {
	v := v120
	v.ManifestPackage = "com.example.other"
	f := setup(t, v)
	f.FailAPI(500)
	res, err := f.update(t)
	if err == nil || !strings.Contains(err.Error(), "com.example.other") {
		t.Errorf("Update = %+v, %v, want an error that names the package", res, err)
	}
	if _, err := os.Stat(f.path); !os.IsNotExist(err) {
		t.Error("a status file was written")
	}
}

func TestLatestURLNotUsedWhenTheAPIWorks(t *testing.T) {
	f := setup(t, v120)
	if res := f.mustUpdate(t); res.Warning != "" {
		t.Errorf("Warning = %q", res.Warning)
	}
	if f.Count("latest") != 0 {
		t.Errorf("%d requests to the latest-file URL while the API works", f.Count("latest"))
	}
	if got := f.status(t).Source.Via; got != "" {
		t.Errorf("via = %q", got)
	}
}

// TestRenamedEntry: the file that holds the token has another name. It is
// found by reading the small files of the package, and its name is kept.
func TestRenamedEntry(t *testing.T) {
	v := v120
	v.EntryName = renamed
	f := setup(t, v119)
	f.mustUpdate(t)
	f.Set(v119, v)
	dl := f.Count("dl")
	res := f.mustUpdate(t)
	if !res.Changed || res.Token != v120.Token || res.FToken != v120.FToken {
		t.Errorf("Update = %+v", res)
	}
	if !strings.Contains(res.Warning, updatetest.Entry) || !strings.Contains(res.Warning, renamed) {
		t.Errorf("Warning = %q, want the name that failed and the name that was found", res.Warning)
	}
	if got := f.status(t).Source.Entry; got != renamed {
		t.Errorf("entry = %q, want %q", got, renamed)
	}
	searched := f.Count("dl") - dl
	if searched > 12 {
		t.Errorf("the search made %d requests to the package", searched)
	}

	// The next version has the same name: it is read at once, without a search.
	next := v
	next.Name, next.Code = "1.121.0", 505
	next.Date = v.Date.Add(7 * 24 * time.Hour)
	next.Token = "l20261203_AAAAAAAAAAAAAAAAAAAA"
	f.Set(v119, v, next)
	dl = f.Count("dl")
	res = f.mustUpdate(t)
	if !res.Changed || res.Token != next.Token || f.status(t).Source.Entry != renamed {
		t.Errorf("Update of the next version = %+v, entry %q", res, f.status(t).Source.Entry)
	}
	if !strings.Contains(res.Warning, renamed) {
		t.Errorf("Warning = %q, want it to keep saying that the default name is outdated", res.Warning)
	}
	if n := f.Count("dl") - dl; n >= searched {
		t.Errorf("the update with a remembered name made %d requests, the search made %d", n, searched)
	}
}

func TestRenamedEntryLatest(t *testing.T) {
	v := v120
	v.EntryName = renamed
	f := setup(t, v)
	got, err := Latest(context.Background(), f.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got.Tokens.Token != v120.Token || got.Entry != renamed || !strings.Contains(got.Warning, renamed) {
		t.Errorf("Latest = %+v", got)
	}
}

// TestDefaultEntryIsNotRecorded: the name of the file is kept in the status
// only when it is not the default one.
func TestDefaultEntryIsNotRecorded(t *testing.T) {
	f := setup(t, v120)
	f.mustUpdate(t)
	if got := f.status(t).Source.Entry; got != "" {
		t.Errorf("entry = %q", got)
	}
}

// TestBothFallbacks: the version API fails and the file is renamed.
func TestBothFallbacks(t *testing.T) {
	v := v120
	v.EntryName = renamed
	f := setup(t, v)
	f.FailAPI(500)
	res := f.mustUpdate(t)
	if res.Token != v120.Token || !strings.Contains(res.Warning, "version API") || !strings.Contains(res.Warning, renamed) {
		t.Errorf("Update = %+v", res)
	}
}
