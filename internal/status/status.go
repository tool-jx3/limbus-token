// Package status reads and writes status.json, the file that publishes the
// latest token. Its "latest_token" has the shape of the status API that
// limbus-translate reads.
package status

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Latest is the latest game update.
type Latest struct {
	Token     string `json:"token"`
	FToken    string `json:"f_token,omitempty"`
	CreatedAt string `json:"created_at"` // "2006-01-02 15:04:05", UTC
}

// Source is the file the token was read from.
type Source struct {
	Name         string `json:"name"` // "apkpure"
	Package      string `json:"package"`
	Version      string `json:"version"`
	VersionCode  int    `json:"version_code"`
	FileSize     int64  `json:"file_size"`
	FileModified string `json:"file_modified,omitempty"` // RFC 3339, UTC
	// Via is "latest-url" when the file was not found through the version
	// API of APKPure but through the URL that leads to the newest file.
	Via string `json:"via,omitempty"`
	// Entry is the file of the package the token was read from, when it is
	// not the one the token is expected in.
	Entry string `json:"entry,omitempty"`
}

// File is the content of status.json.
type File struct {
	LatestToken Latest `json:"latest_token"`
	Source      Source `json:"source"`
}

// Load reads the file at path. ok is false, with no error, when there is no
// such file. A file that cannot be read as a status, or that names no token
// or no creation time, is an error: it is never taken for no file.
func Load(path string) (f File, ok bool, err error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return File{}, false, nil
	}
	if err != nil {
		return File{}, false, err
	}
	if err := json.Unmarshal(data, &f); err != nil {
		return File{}, false, fmt.Errorf("%s is not a status file: %w", path, err)
	}
	if f.LatestToken.Token == "" || f.LatestToken.CreatedAt == "" {
		return File{}, false, fmt.Errorf("%s is not a status file: it has no token or no created_at", path)
	}
	return f, true, nil
}

// Save writes f to path, indented by two spaces and with a final newline. It
// writes a temporary file beside path and renames it, so that path is never
// half written.
func Save(path string, f File) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(f); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no file of that name is left after the rename
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
