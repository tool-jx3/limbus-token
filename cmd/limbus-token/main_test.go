package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tool-jx3/limbus-token/internal/update"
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
	cfg  update.Config
	path string
}

func setup(t *testing.T, versions ...updatetest.Version) *fixture {
	t.Helper()
	w := updatetest.New(t)
	w.Set(versions...)
	return &fixture{
		World: w,
		cfg: update.Config{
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

// cli runs the command and returns its exit code and what it printed.
func (f *fixture) cli(args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = run(context.Background(), args, &out, &errOut, f.cfg)
	return code, out.String(), errOut.String()
}

func TestLatestText(t *testing.T) {
	f := setup(t, v119, v120)
	code, out, errOut := f.cli("latest")
	if code != 0 || errOut != "" {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	if want := "l20261126_CyAvkL3PNEtM8xcoews6 (2026-11-26 03:06:58) from APKPure 1.120.0 (501)\n"; out != want {
		t.Errorf("printed %q\nwant    %q", out, want)
	}
}

func TestLatestJSON(t *testing.T) {
	f := setup(t, v119, v120)
	code, out, errOut := f.cli("latest", "--json")
	if code != 0 || errOut != "" {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%q is not JSON: %v", out, err)
	}
	want := map[string]any{
		"token": "l20261126_CyAvkL3PNEtM8xcoews6", "f_token": "f20261126_L5cWdTOpjwgakDkvp30w",
		"created_at": "2026-11-26 03:06:58", "version": "1.120.0", "version_code": float64(501),
		"file_modified": "2026-11-26T03:51:23Z",
	}
	if len(got) != len(want) {
		t.Errorf("printed %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %v, want %v", k, got[k], v)
		}
	}
	if strings.Count(out, "\n") != 1 || !strings.HasSuffix(out, "\n") {
		t.Errorf("the JSON is not one line: %q", out)
	}
	if _, err := os.Stat(f.path); !os.IsNotExist(err) {
		t.Error("latest wrote a file")
	}
}

func TestUpdateJSON(t *testing.T) {
	f := setup(t, v119, v120)
	code, out, errOut := f.cli("update", "--status", f.path, "--json")
	if code != 0 || errOut != "" {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	want := `{"changed":true,"written":true,"token":"l20261126_CyAvkL3PNEtM8xcoews6","f_token":"f20261126_L5cWdTOpjwgakDkvp30w","created_at":"2026-11-26 03:06:58","version":"1.120.0","version_code":501}` + "\n"
	if out != want {
		t.Errorf("printed %s\nwant    %s", out, want)
	}
	code, out, _ = f.cli("update", "--json", "--status", f.path)
	want = strings.Replace(want, `"changed":true,"written":true`, `"changed":false,"written":false`, 1)
	if code != 0 || out != want {
		t.Errorf("the second update: exit %d, printed %s\nwant %s", code, out, want)
	}
}

func TestUpdateText(t *testing.T) {
	f := setup(t, v119)
	for i, step := range []struct {
		versions []updatetest.Version
		want     string
	}{
		{[]updatetest.Version{v119}, "changed: l20261119_4Eq_wJ8_ZGT2-Y1MVwFc (2026-11-19 03:03:35) from APKPure 1.119.1 (494)\n"},
		{[]updatetest.Version{v119}, "unchanged: l20261119_4Eq_wJ8_ZGT2-Y1MVwFc (2026-11-19 03:03:35) from APKPure 1.119.1 (494)\n"},
		{[]updatetest.Version{v119, again(v119)}, "source updated: l20261119_4Eq_wJ8_ZGT2-Y1MVwFc (2026-11-19 03:03:35) from APKPure 1.119.1 (494)\n"},
		{[]updatetest.Version{v119, again(v119), v120}, "changed: l20261126_CyAvkL3PNEtM8xcoews6 (2026-11-26 03:06:58) from APKPure 1.120.0 (501)\n"},
	} {
		f.Set(step.versions...)
		code, out, errOut := f.cli("update", "--status", f.path)
		if code != 0 || out != step.want || errOut != "" {
			t.Errorf("step %d: exit %d, printed %q, stderr %q\nwant %q", i, code, out, errOut, step.want)
		}
	}
}

// again is the same update as another file.
func again(v updatetest.Version) updatetest.Version {
	v.Padding = 64
	v.Date = v.Date.Add(time.Hour)
	return v
}

func TestUpdatePending(t *testing.T) {
	fresh := v120
	fresh.Date = now.Add(-time.Hour)
	fresh.NoFile = true
	f := setup(t, v119)
	f.cli("update", "--status", f.path)
	f.Set(v119, fresh)

	code, out, errOut := f.cli("update", "--status", f.path, "--json")
	if code != 0 || errOut != "" {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	var got update.Result
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if got.Pending == "" || got.Changed || got.Written || got.Token != v119.Token {
		t.Errorf("printed %s", out)
	}

	code, out, _ = f.cli("update", "--status", f.path)
	if code != 0 || !strings.HasPrefix(out, "pending: ") || strings.Count(out, "\n") != 1 {
		t.Errorf("exit %d, printed %q, want one line that starts with \"pending: \"", code, out)
	}
}

func TestExitCodes(t *testing.T) {
	stale := v120
	stale.NotOnCDN = true // long listed, and the CDN does not have its token

	for name, tc := range map[string]struct {
		versions []updatetest.Version
		prepare  func(f *fixture)
		args     []string
		want     int
	}{
		"no command":                   {args: nil, want: 1},
		"unknown command":              {args: []string{"fetch"}, want: 1},
		"unknown flag":                 {args: []string{"latest", "--nope"}, want: 1},
		"no status":                    {args: []string{"update"}, want: 1},
		"status on latest":             {args: []string{"latest", "--status", "x"}, want: 1},
		"extra argument":               {args: []string{"latest", "more"}, want: 1},
		"bad timeout":                  {args: []string{"latest", "--timeout", "soon"}, want: 1},
		"verify URL without {token}":   {args: []string{"latest", "--verify-url", "VERIFY_FIXED"}, want: 1},
		"not on the CDN":               {versions: []updatetest.Version{stale}, args: []string{"latest"}, want: 1},
		"no versions":                  {prepare: func(f *fixture) { f.EmptyAPI() }, args: []string{"latest", "--latest-url", ""}, want: 1},
		"API down":                     {prepare: func(f *fixture) { f.FailAPI(500) }, args: []string{"latest", "--latest-url", ""}, want: 2},
		"API and latest-file URL down": {prepare: func(f *fixture) { f.FailAPI(500); f.NoLatest() }, args: []string{"latest"}, want: 2},
		"broken status": {
			prepare: func(f *fixture) { os.WriteFile(f.path, []byte("{"), 0o644) },
			args:    []string{"update", "--status", "STATUS"}, want: 2,
		},
		"status in no directory": {args: []string{"update", "--status", filepath.Join("no", "such", "dir", "status.json")}, want: 2},
	} {
		t.Run(name, func(t *testing.T) {
			versions := tc.versions
			if versions == nil {
				versions = []updatetest.Version{v120}
			}
			f := setup(t, versions...)
			if tc.prepare != nil {
				tc.prepare(f)
			}
			args := append([]string(nil), tc.args...)
			for i, a := range args {
				if a == "STATUS" {
					args[i] = f.path
				}
				if a == "VERIFY_FIXED" {
					// A file the fake CDN has for a real token: without the
					// placeholder it would answer for any token.
					args[i] = strings.ReplaceAll(f.VerifyTemplate(), "{token}", v120.Token)
				}
			}
			for _, extra := range [][]string{nil, {"--json"}} {
				if len(args) == 0 && extra != nil {
					continue
				}
				code, out, errOut := f.cli(append(args, extra...)...)
				if code != tc.want {
					t.Errorf("%v: exit %d, want %d (stderr %q)", append(args, extra...), code, tc.want, errOut)
				}
				if out != "" {
					t.Errorf("%v: a failing command printed %q on stdout", append(args, extra...), out)
				}
				if !strings.HasPrefix(errOut, "limbus-token: ") || strings.Count(errOut, "\n") != 1 || !strings.HasSuffix(errOut, "\n") {
					t.Errorf("%v: stderr is %q, want one line that starts with \"limbus-token: \"", append(args, extra...), errOut)
				}
			}
		})
	}
}

func TestFlagsOverride(t *testing.T) {
	f := setup(t, v120)
	good := f.cfg
	// Every default is wrong; the flags put the right values back.
	f.cfg.APIURL = f.URL + "/nowhere?package_name="
	f.cfg.Package = "com.example.other"
	f.cfg.Pack = "Other.apk"
	f.cfg.Entry = "assets/none"
	f.cfg.VerifyTemplate = f.URL + "/nowhere/{token}"
	f.cfg.LatestURL = "" // the version API is the only way to the newest file
	if code, _, _ := f.cli("latest"); code == 0 {
		t.Fatal("latest succeeded with a wrong configuration")
	}
	flags := []string{
		"--api-url", good.APIURL, "--package", good.Package, "--pack", good.Pack,
		"--entry", good.Entry, "--verify-url", good.VerifyTemplate,
	}
	code, out, errOut := f.cli(append([]string{"latest"}, flags...)...)
	if code != 0 || !strings.HasPrefix(out, v120.Token) {
		t.Errorf("exit %d, printed %q, stderr %q", code, out, errOut)
	}
	// One flag at a time back to a wrong value: each one matters.
	for i := 0; i < len(flags); i += 2 {
		args := append([]string{"latest"}, flags...)
		args[i+2] = "wrong"
		if i == 0 {
			args[i+2] = f.URL + "/nowhere?package_name="
		}
		code, _, errOut := f.cli(args...)
		if flags[i] == "--entry" {
			// The token is then found by a search, and the command says so.
			if code != 0 || !strings.Contains(errOut, "warning") || !strings.Contains(errOut, "wrong") {
				t.Errorf("latest with --entry wrong: exit %d, stderr %q", code, errOut)
			}
			continue
		}
		if code == 0 {
			t.Errorf("latest succeeded with %s wrong", flags[i])
		}
	}
	f.cfg = good
	code, _, errOut = f.cli("update", "--status", f.path, "--entry", "assets/none")
	if code != 0 || !strings.HasPrefix(errOut, "limbus-token: warning: ") || !strings.Contains(errOut, "assets/none") {
		t.Errorf("an entry the package lacks: exit %d, stderr %q", code, errOut)
	}
}

func TestTimeout(t *testing.T) {
	f := setup(t, v120)
	f.Delay(2 * time.Second)
	start := time.Now()
	code, _, errOut := f.cli("latest", "--timeout", "50ms")
	if code != 2 {
		t.Errorf("exit %d, want 2 (stderr %q)", code, errOut)
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("the command took %v with a timeout of 50ms", took)
	}
}

func TestHelp(t *testing.T) {
	f := setup(t, v120)
	for _, args := range [][]string{{"--help"}, {"-h"}, {"help"}} {
		code, out, errOut := f.cli(args...)
		if code != 0 || errOut != "" || !strings.Contains(out, "limbus-token latest") || !strings.Contains(out, "limbus-token update --status FILE") {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", args, code, out, errOut)
		}
	}
}

const renamed = "assets/bin/Data/0123456789abcdef0123456789abcdef"

// TestWarnings: a fallback succeeds. The command exits with 0 and says what
// failed: on stderr as text, in "warning" as JSON.
func TestWarnings(t *testing.T) {
	v := v120
	v.EntryName = renamed
	f := setup(t, v)
	f.FailAPI(500)

	code, out, errOut := f.cli("latest")
	if code != 0 || !strings.HasPrefix(out, v120.Token+" ") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if !strings.HasPrefix(errOut, "limbus-token: warning: ") || strings.Count(errOut, "\n") != 1 ||
		!strings.Contains(errOut, "version API") || !strings.Contains(errOut, renamed) {
		t.Errorf("stderr = %q, want one warning line that tells of the API and of the file", errOut)
	}

	code, out, errOut = f.cli("latest", "--json")
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil || code != 0 || errOut != "" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if w, _ := got["warning"].(string); !strings.Contains(w, "version API") || !strings.Contains(w, renamed) {
		t.Errorf("warning = %q", got["warning"])
	}
	if got["entry"] != renamed || got["via"] != "latest-url" {
		t.Errorf("entry = %v, via = %v", got["entry"], got["via"])
	}

	code, out, errOut = f.cli("update", "--status", f.path, "--json")
	var res update.Result
	if err := json.Unmarshal([]byte(out), &res); err != nil || code != 0 || errOut != "" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if !res.Changed || !strings.Contains(res.Warning, "version API") {
		t.Errorf("update printed %s", out)
	}

	code, out, errOut = f.cli("update", "--status", f.path)
	if code != 0 || !strings.HasPrefix(out, "unchanged: ") || !strings.HasPrefix(errOut, "limbus-token: warning: ") {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}

func TestNoWarningWithoutFallback(t *testing.T) {
	f := setup(t, v120)
	_, out, errOut := f.cli("latest", "--json")
	if errOut != "" || strings.Contains(out, "warning") || strings.Contains(out, "entry") || strings.Contains(out, "via") {
		t.Errorf("stdout %q, stderr %q", out, errOut)
	}
}

func TestLatestURLFlag(t *testing.T) {
	f := setup(t, v120)
	f.FailAPI(500)
	good := f.cfg.LatestURL
	f.cfg.LatestURL = f.URL + "/nowhere/{package}"
	if code, _, _ := f.cli("latest"); code != 2 {
		t.Errorf("exit %d with a latest-file URL that leads nowhere, want 2", code)
	}
	if code, out, _ := f.cli("latest", "--latest-url", good); code != 0 || !strings.HasPrefix(out, v120.Token) {
		t.Errorf("exit %d, stdout %q with --latest-url", code, out)
	}
	if code, _, errOut := f.cli("latest", "--latest-url", f.URL+"/latest/XAPK/fixed"); code != 1 || !strings.Contains(errOut, "{package}") {
		t.Errorf("a latest-file URL without {package}: exit %d, stderr %q", code, errOut)
	}
}
