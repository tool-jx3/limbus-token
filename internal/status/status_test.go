package status

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var sample = File{
	LatestToken: Latest{
		Token:     "l20261126_CyAvkL3PNEtM8xcoews6",
		FToken:    "f20261126_L5cWdTOpjwgakDkvp30w",
		CreatedAt: "2026-11-26 03:06:58",
	},
	Source: Source{
		Name:         "apkpure",
		Package:      "com.ProjectMoon.LimbusCompany",
		Version:      "1.120.0",
		VersionCode:  501,
		FileSize:     1479063764,
		FileModified: "2026-11-26T03:51:23Z",
	},
}

// sampleText is the example of the design, section 5.4.
const sampleText = `{
  "latest_token": {
    "token": "l20261126_CyAvkL3PNEtM8xcoews6",
    "f_token": "f20261126_L5cWdTOpjwgakDkvp30w",
    "created_at": "2026-11-26 03:06:58"
  },
  "source": {
    "name": "apkpure",
    "package": "com.ProjectMoon.LimbusCompany",
    "version": "1.120.0",
    "version_code": 501,
    "file_size": 1479063764,
    "file_modified": "2026-11-26T03:51:23Z"
  }
}
`

func TestSaveLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "status.json")
	if err := Save(path, sample); err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(text) != sampleText {
		t.Errorf("the file is\n%s\nwant\n%s", text, sampleText)
	}
	got, ok, err := Load(path)
	if err != nil || !ok {
		t.Fatalf("Load = %v, %v", ok, err)
	}
	if got != sample {
		t.Errorf("Load = %+v, want %+v", got, sample)
	}
}

func TestSaveReplaces(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "status.json")
	if err := os.WriteFile(path, []byte(strings.Repeat("old ", 1000)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Save(path, sample); err != nil {
		t.Fatal(err)
	}
	if text, _ := os.ReadFile(path); string(text) != sampleText {
		t.Errorf("the file was not replaced: %d bytes", len(text))
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("%d files in the directory after Save, want only status.json", len(entries))
	}
}

func TestSaveInMissingDirectory(t *testing.T) {
	if err := Save(filepath.Join(t.TempDir(), "none", "status.json"), sample); err == nil {
		t.Error("Save into a directory that does not exist: no error")
	}
}

func TestOmitEmpty(t *testing.T) {
	f := sample
	f.LatestToken.FToken = ""
	f.Source.FileModified = ""
	path := filepath.Join(t.TempDir(), "status.json")
	if err := Save(path, f); err != nil {
		t.Fatal(err)
	}
	text, _ := os.ReadFile(path)
	for _, key := range []string{"f_token", "file_modified"} {
		if strings.Contains(string(text), key) {
			t.Errorf("the file has %q though the value is empty:\n%s", key, text)
		}
	}
}

func TestLoadMissing(t *testing.T) {
	got, ok, err := Load(filepath.Join(t.TempDir(), "status.json"))
	if ok || err != nil || got != (File{}) {
		t.Errorf("Load of no file = %+v, %v, %v, want nothing and no error", got, ok, err)
	}
}

func TestLoadBroken(t *testing.T) {
	for name, text := range map[string]string{
		"empty":         "",
		"cut off":       `{"latest_token": {"token": "l2026`,
		"no token":      `{"latest_token":{}}`,
		"no created_at": `{"latest_token":{"token":"l20261126_CyAvkL3PNEtM8xcoews6"}}`,
		"null":          `null`,
		"not an object": `[]`,
	} {
		path := filepath.Join(t.TempDir(), "status.json")
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		if got, ok, err := Load(path); err == nil {
			t.Errorf("%s: Load = %+v, %v, want an error", name, got, ok)
		}
	}
}

// TestDownstreamShape reads the file the way limbus-translate reads the
// status API (internal/fetch.ParseStatus).
func TestDownstreamShape(t *testing.T) {
	path := filepath.Join(t.TempDir(), "status.json")
	if err := Save(path, sample); err != nil {
		t.Fatal(err)
	}
	text, _ := os.ReadFile(path)
	var doc struct {
		LatestToken *struct {
			Token     string `json:"token"`
			CreatedAt string `json:"created_at"`
		} `json:"latest_token"`
	}
	if err := json.Unmarshal(text, &doc); err != nil || doc.LatestToken == nil {
		t.Fatalf("the file does not read as a status: %v", err)
	}
	if doc.LatestToken.Token != sample.LatestToken.Token {
		t.Errorf("token = %q", doc.LatestToken.Token)
	}
	if !regexp.MustCompile(`^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$`).MatchString(doc.LatestToken.CreatedAt) {
		t.Errorf("created_at = %q", doc.LatestToken.CreatedAt)
	}
}
