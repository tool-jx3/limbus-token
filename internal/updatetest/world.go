// Package updatetest is a fake of the three services an update talks to
// (the version API of APKPure, its download host, the official CDN), for
// tests. Nothing here leaves the machine.
package updatetest

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	Package = "com.ProjectMoon.LimbusCompany"
	Pack    = "UnityDataAssetPack.apk"
	Entry   = "assets/bin/Data/b7795fcd99db8fe4c8b47c611c67639a"
)

// Version is one version of the app in a World.
type Version struct {
	Name     string
	Code     int
	Date     time.Time // the date the version API gives
	Modified time.Time // Last-Modified of the file; zero: none
	Token    string    // "": the file names no token
	FToken   string    // "": the file names no fmod token
	Padding  int       // extra bytes in the package, to tell two files of one version apart by size

	// EntryName, if set, is the name of the file that holds the token, in
	// place of Entry: the game renamed it.
	EntryName string
	// ManifestPackage, if set, is the package name in the manifest of the
	// package, in place of Package.
	ManifestPackage string

	NoFile bool // the download answers 404
	// Serves, if set, is the version whose package the download serves in
	// place of this one: the version is listed before its file is there.
	Serves   *Version
	NoEntry  bool // no file of the inner archive holds the token
	NotOnCDN bool // the CDN does not have Token
}

// World serves the fakes. Change it only through its methods.
type World struct {
	*httptest.Server

	mu        sync.Mutex
	versions  []Version
	files     map[string][]byte // by download id
	apiStatus int
	apiEmpty  bool
	noLatest  bool
	delay     time.Duration
	requests  map[string]int // "api", "latest", "dl", "cdn"
}

// New starts a World with no version. It is closed when the test ends.
func New(t testing.TB) *World {
	w := &World{files: map[string][]byte{}, requests: map[string]int{}}
	w.Server = httptest.NewServer(http.HandlerFunc(w.serve))
	t.Cleanup(w.Close)
	return w
}

// APIURL is the URL of the version API up to "package_name=".
func (w *World) APIURL() string { return w.URL + "/api?hl=en-US&package_name=" }

// LatestURL is the URL that leads to the newest package, with "{package}".
func (w *World) LatestURL() string { return w.URL + "/latest/XAPK/{package}?version=latest" }

// NoLatest makes the latest-file URL answer 404.
func (w *World) NoLatest() { w.mu.Lock(); w.noLatest = true; w.mu.Unlock() }

// VerifyTemplate is the URL of a file of the CDN with "{token}".
func (w *World) VerifyTemplate() string {
	return w.URL + "/cdn/{token}/Assets/Resources_moved/Localize/localize_kr.zip"
}

// Set replaces the versions of the app, the newest in any place.
func (w *World) Set(versions ...Version) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.versions = versions
	w.files = map[string][]byte{}
	for _, v := range versions {
		if v.Serves != nil {
			w.files[id(v)] = buildXAPK(*v.Serves)
		} else {
			w.files[id(v)] = buildXAPK(v)
		}
	}
}

// FailAPI makes the version API answer with status (0: answer normally).
func (w *World) FailAPI(status int) { w.mu.Lock(); w.apiStatus = status; w.mu.Unlock() }

// EmptyAPI makes the version API answer 200 with nothing in it.
func (w *World) EmptyAPI() { w.mu.Lock(); w.apiEmpty = true; w.mu.Unlock() }

// Delay makes every answer wait.
func (w *World) Delay(d time.Duration) { w.mu.Lock(); w.delay = d; w.mu.Unlock() }

// Count is how many requests of a kind ("api", "latest", "dl", "cdn") were made.
func (w *World) Count(kind string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.requests[kind]
}

// Size is the size of the package of v, as the version API reports it.
func Size(v Version) int64 { return int64(len(buildXAPK(v))) }

func id(v Version) string { return fmt.Sprintf("pkg_%d_%d", v.Code, v.Padding) }

func (w *World) serve(rw http.ResponseWriter, r *http.Request) {
	w.mu.Lock()
	delay := w.delay
	w.mu.Unlock()
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-r.Context().Done():
			return
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	switch {
	case r.URL.Path == "/api":
		w.requests["api"]++
		if w.apiStatus != 0 {
			rw.WriteHeader(w.apiStatus)
			return
		}
		if w.apiEmpty || r.URL.Query().Get("package_name") != Package {
			return // APKPure knows no version of another app
		}
		rw.Write(w.apiResponse())
	case r.URL.Path == "/latest/XAPK/"+Package:
		w.requests["latest"]++
		if w.noLatest || len(w.versions) == 0 {
			http.NotFound(rw, r)
			return
		}
		newest := w.versions[0]
		for _, v := range w.versions[1:] {
			if v.Code > newest.Code || v.Code == newest.Code && v.Date.After(newest.Date) {
				newest = v
			}
		}
		http.Redirect(rw, r, "/b/XAPK/"+id(newest)+"?sig=1", http.StatusFound)
	case strings.HasPrefix(r.URL.Path, "/b/XAPK/"):
		w.requests["dl"]++
		name := strings.TrimPrefix(r.URL.Path, "/b/XAPK/")
		for _, v := range w.versions {
			if id(v) != name || v.NoFile {
				continue
			}
			http.ServeContent(rw, r, "", v.Modified, bytes.NewReader(w.files[name]))
			return
		}
		http.NotFound(rw, r)
	case strings.HasPrefix(r.URL.Path, "/cdn/"):
		w.requests["cdn"]++
		token, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/cdn/"), "/")
		for _, v := range w.versions {
			if v.Token == token && !v.NotOnCDN && v.Serves == nil {
				http.ServeContent(rw, r, "", time.Time{}, strings.NewReader("PK\x03\x04 a language pack"))
				return
			}
		}
		http.NotFound(rw, r)
	default:
		http.NotFound(rw, r)
	}
}

// apiResponse has the shape of a real answer of the version API: a block per
// version, with the download URL after a protobuf length and three dates.
func (w *World) apiResponse() []byte {
	var b bytes.Buffer
	b.WriteString("\n\xe1\xba\x06:\xdd\xba\x06\n\x02\x10\x01\x12\x8e\x13")
	for _, v := range w.versions {
		meta := fmt.Sprintf("dev=Project%%20Moon&t=xapk&s=%d&vn=%s&vc=%d", Size(v), v.Name, v.Code)
		url := w.URL + "/b/XAPK/" + id(v) + "?_fn=TGltYnVz&k=23b9e4&c=2%7CGAME_STRATEGY%7C" + base64.RawURLEncoding.EncodeToString([]byte(meta))
		b.WriteString("\n\x0cversion_list\x1a\xfd\x12\x12\xfa\x12\n\x0eLimbus Company\x05(\x01B\x04XAPKJ")
		b.Write(binary.AppendUvarint(nil, uint64(len(url))))
		b.WriteString(url)
		b.WriteString("\xd2\x01\x90\x02\n\x19" + v.Date.Add(100*24*time.Hour).UTC().Format("2006-01-02T15:04:05+00:00"))
		b.WriteString("\x1a\x02\x19" + v.Date.UTC().Format("2006-01-02T15:04:05+00:00"))
		b.WriteString("\x1a\x02\x192023-02-04T10:44:36+00:00\x12\x08Strategy")
	}
	return b.Bytes()
}

// unityString is a string as a Unity serialized file stores it.
func unityString(s string) []byte {
	b := binary.LittleEndian.AppendUint32(nil, uint32(len(s)))
	b = append(b, s...)
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	return b
}

// buildXAPK is the package of v: a zip that stores the zip Pack, which holds
// the file Entry with the download URLs of v.
func buildXAPK(v Version) []byte {
	entry := []byte("\x00\x00\x00\x16\x00\x00\x03\x5c6000.3.12f1\x00")
	if v.Token != "" {
		entry = append(entry, unityString("https://downloadcommon.limbuscompanycdn.org/"+v.Token)...)
	}
	if v.FToken != "" {
		entry = append(entry, unityString("https://downloadfmod.limbuscompanycdn.org/"+v.FToken)...)
	}
	files := []zfile{
		{"assets/bin/Data/850cc8970b3051a4babc7a349d7c70bd", bytes.Repeat([]byte{7}, 2000)},
		// another small file that names the CDN, without a token
		{"assets/bin/Data/abee6f405bd6ff842b4f47de8d3c2534", unityString("https://downloadcommon.limbuscompanycdn.org/serverinfos_nRtXsw5JLHS4z5PsiNio.json")},
		{"assets/bin/Data/4465110297395454f93ddd4713ad8d9a.resource", bytes.Repeat([]byte{5}, 300_000)},
	}
	if !v.NoEntry {
		name := Entry
		if v.EntryName != "" {
			name = v.EntryName
		}
		files = append(files, zfile{name, entry})
	}
	files = append(files,
		zfile{"assets/bin/Data/fda337b88c56132428a362f170f3ad17", bytes.Repeat([]byte{3}, 600)},
		zfile{"assets/aa/catalog.bin", bytes.Repeat([]byte{9}, 1000)},
	)
	pkg := Package
	if v.ManifestPackage != "" {
		pkg = v.ManifestPackage
	}
	// version_code is a string in the manifest of an XAPK
	manifest := fmt.Sprintf(`{"xapk_version":2,"package_name":%q,"name":"LimbusCompany","version_code":"%d","version_name":%q,"total_size":1479002381}`, pkg, v.Code, v.Name)
	return zipOf(
		zfile{Package + ".apk", bytes.Repeat([]byte{1}, 3000+v.Padding)},
		zfile{Pack, zipOf(files...)},
		zfile{"manifest.json", []byte(manifest)},
	)
}

type zfile struct {
	name string
	data []byte
}

func zipOf(files ...zfile) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, f := range files {
		fw, err := zw.CreateHeader(&zip.FileHeader{Name: f.name, Method: zip.Store})
		if err != nil {
			panic(err)
		}
		fw.Write(f.data)
	}
	if err := zw.Close(); err != nil {
		panic(err)
	}
	return buf.Bytes()
}
