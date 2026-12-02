package xapk

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"strings"
	"sync/atomic"
	"testing"
)

const (
	pack  = "UnityDataAssetPack.apk"
	entry = "assets/bin/Data/b7795fcd99db8fe4c8b47c611c67639a"
)

type file struct {
	name   string
	method uint16
	data   []byte
}

func makeZip(t *testing.T, files ...file) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, f := range files {
		fw, err := w.CreateHeader(&zip.FileHeader{Name: f.name, Method: f.method})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write(f.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func random(n int) []byte {
	b := make([]byte, n)
	rand.New(rand.NewSource(int64(n))).Read(b)
	return b
}

var want = []byte("\x00\x00\x00\x16 the file with the token \x00\x00")

func xapk(t *testing.T, outerMethod, entryMethod uint16) []byte {
	inner := makeZip(t,
		file{"AndroidManifest.xml", zip.Deflate, random(500)},
		file{"assets/bin/Data/850cc8970b3051a4babc7a349d7c70bd", zip.Store, random(3000)},
		file{entry, entryMethod, want},
		file{"assets/aa/catalog.bin", zip.Store, random(2000)},
	)
	return makeZip(t,
		file{"com.ProjectMoon.LimbusCompany.apk", zip.Store, random(1000)},
		file{"icon.png", zip.Store, random(300)},
		file{pack, outerMethod, inner},
		file{"manifest.json", zip.Store, []byte("{}")},
	)
}

func read(data []byte, pack, entry string) ([]byte, error) {
	return ReadInner(bytes.NewReader(data), int64(len(data)), pack, entry)
}

func TestReadInner(t *testing.T) {
	got, err := read(xapk(t, zip.Store, zip.Store), pack, entry)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("ReadInner = %q, want %q", got, want)
	}
}

func TestInnerEntryDeflated(t *testing.T) {
	got, err := read(xapk(t, zip.Store, zip.Deflate), pack, entry)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("ReadInner = %q, want %q", got, want)
	}
}

func TestOuterCompressed(t *testing.T) {
	if got, err := read(xapk(t, zip.Deflate, zip.Store), pack, entry); !errors.Is(err, ErrCompressed) {
		t.Errorf("ReadInner = %q, %v, want ErrCompressed", got, err)
	}
}

func TestNoPack(t *testing.T) {
	if _, err := read(xapk(t, zip.Store, zip.Store), "Other.apk", entry); !errors.Is(err, ErrNoPack) {
		t.Errorf("ReadInner = %v, want ErrNoPack", err)
	}
}

func TestNoEntry(t *testing.T) {
	_, err := read(xapk(t, zip.Store, zip.Store), pack, "assets/bin/Data/0000")
	if !errors.Is(err, ErrNoEntry) {
		t.Errorf("ReadInner = %v, want ErrNoEntry", err)
	}
	if err == nil || !strings.Contains(err.Error(), "assets/bin/Data/0000") {
		t.Errorf("the error %q does not name the file", err)
	}
}

func TestEntryTooLarge(t *testing.T) {
	inner := makeZip(t, file{entry, zip.Store, random(2 << 20)})
	outer := makeZip(t, file{pack, zip.Store, inner})
	got, err := read(outer, pack, entry)
	if err == nil || got != nil {
		t.Fatalf("ReadInner of a 2 MiB file = %d bytes, %v, want an error", len(got), err)
	}
	if !strings.Contains(err.Error(), "2097152") {
		t.Errorf("the error %q does not give the size", err)
	}
}

// TestZip64: an archive with more than 65535 files has the zip64 records at
// its end. Both the package and the inner archive may be such.
func TestZip64(t *testing.T) {
	many := func(prefix string, last file) []file {
		files := make([]file, 0, 66001)
		for i := range 66000 {
			files = append(files, file{fmt.Sprintf("%s/%05d", prefix, i), zip.Store, []byte{byte(i)}})
		}
		return append(files, last)
	}
	inner := makeZip(t, many("assets/bin/Data", file{entry, zip.Store, want})...)
	outer := makeZip(t, many("splits", file{pack, zip.Store, inner})...)
	if !bytes.Contains(outer[len(outer)-200:], []byte("PK\x06\x06")) {
		t.Fatal("the test archive has no zip64 record")
	}
	got, err := read(outer, pack, entry)
	if err != nil || !bytes.Equal(got, want) {
		t.Errorf("ReadInner of zip64 archives = %q, %v", got, err)
	}
}

func TestReadOuter(t *testing.T) {
	data := xapk(t, zip.Store, zip.Store)
	got, err := ReadOuter(bytes.NewReader(data), int64(len(data)), "manifest.json")
	if err != nil || string(got) != "{}" {
		t.Errorf("ReadOuter = %q, %v", got, err)
	}
	if _, err := ReadOuter(bytes.NewReader(data), int64(len(data)), "none.json"); !errors.Is(err, ErrNoEntry) {
		t.Errorf("ReadOuter of a missing file = %v, want ErrNoEntry", err)
	}
	big := makeZip(t, file{"manifest.json", zip.Store, random(2 << 20)})
	if got, err := ReadOuter(bytes.NewReader(big), int64(len(big)), "manifest.json"); err == nil {
		t.Errorf("ReadOuter of a 2 MiB file = %d bytes, want an error", len(got))
	}
}

// scanPackage is a package whose inner archive holds small and large files,
// in and outside assets/bin/Data, stored and compressed.
func scanPackage(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	add := func(name string, method uint16, extra, data []byte) {
		fw, err := w.CreateHeader(&zip.FileHeader{Name: name, Method: method, Extra: extra})
		if err != nil {
			t.Fatal(err)
		}
		fw.Write(data)
	}
	add("AndroidManifest.xml", zip.Deflate, nil, random(300))
	add("assets/bin/Data/0aaa", zip.Store, nil, []byte("first small file"))
	add("assets/bin/Data/big.resource", zip.Store, nil, random(5000))
	add("assets/bin/Data/1bbb", zip.Store, []byte{0xfe, 0xca, 3, 0, 0, 0, 0}, want) // with padding, as zipalign adds
	add("assets/bin/Data/2ccc", zip.Deflate, nil, bytes.Repeat([]byte("compressed "), 20))
	add("assets/bin/Data/3ddd", zip.Store, nil, random(2048))
	add("assets/bin/Data/4eee", zip.Store, nil, random(2049))
	add("assets/bin/Data/5empty", zip.Store, nil, nil)
	add("assets/aa/settings.json", zip.Store, nil, []byte("{}"))
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return makeZip(t,
		file{"base.apk", zip.Store, random(700)},
		file{pack, zip.Store, buf.Bytes()},
	)
}

func TestSmallEntries(t *testing.T) {
	data := scanPackage(t)
	entries, err := SmallEntries(bytes.NewReader(data), int64(len(data)), pack, "assets/bin/Data/", 2048)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name)
	}
	// Stored files under the prefix, of 1 to 2048 bytes, in the order they lie in the package.
	if got, want := strings.Join(names, " "), "assets/bin/Data/0aaa assets/bin/Data/1bbb assets/bin/Data/3ddd"; got != want {
		t.Fatalf("SmallEntries = %s\nwant %s", got, want)
	}
	contents := map[string][]byte{"assets/bin/Data/0aaa": []byte("first small file"), "assets/bin/Data/1bbb": want, "assets/bin/Data/3ddd": random(2048)}
	last := int64(-1)
	for _, e := range entries {
		if e.Off <= last {
			t.Errorf("%s at %d is not after the entry before it", e.Name, e.Off)
		}
		last = e.Off
		if e.Off+e.Len > int64(len(data)) {
			t.Fatalf("%s: the span %d+%d runs over the end of the package", e.Name, e.Off, e.Len)
		}
		got, ok := e.Data(data[e.Off : e.Off+e.Len])
		if !ok || !bytes.Equal(got, contents[e.Name]) {
			t.Errorf("%s: Data = %d bytes, %v; want the %d bytes of the file", e.Name, len(got), ok, len(contents[e.Name]))
		}
		// Too few bytes, or bytes that are no local header, give nothing.
		if _, ok := e.Data(data[e.Off : e.Off+40]); ok {
			t.Errorf("%s: Data of 40 bytes succeeded", e.Name)
		}
		if _, ok := e.Data(data[e.Off+1 : e.Off+e.Len]); ok {
			t.Errorf("%s: Data of shifted bytes succeeded", e.Name)
		}
	}
}

func TestSmallEntriesErrors(t *testing.T) {
	data := scanPackage(t)
	if _, err := SmallEntries(bytes.NewReader(data), int64(len(data)), "Other.apk", "assets/", 2048); !errors.Is(err, ErrNoPack) {
		t.Errorf("no such pack: %v, want ErrNoPack", err)
	}
	compressed := xapk(t, zip.Deflate, zip.Store)
	if _, err := SmallEntries(bytes.NewReader(compressed), int64(len(compressed)), pack, "assets/", 2048); !errors.Is(err, ErrCompressed) {
		t.Errorf("a compressed pack: %v, want ErrCompressed", err)
	}
	notZip := makeZip(t, file{pack, zip.Store, random(5000)})
	if _, err := SmallEntries(bytes.NewReader(notZip), int64(len(notZip)), pack, "assets/", 2048); err == nil {
		t.Error("a pack that is no zip: no error")
	}
}

func TestSmallEntriesReadsLittle(t *testing.T) {
	inner := makeZip(t,
		file{"assets/bin/Data/big.resource", zip.Store, random(4 << 20)},
		file{entry, zip.Store, want},
	)
	outer := makeZip(t, file{"config.arm64_v8a.apk", zip.Store, random(4<<20 + 1)}, file{pack, zip.Store, inner})
	c := &countingReaderAt{r: bytes.NewReader(outer)}
	entries, err := SmallEntries(c, int64(len(outer)), pack, "assets/bin/Data/", 2048)
	if err != nil || len(entries) != 1 || entries[0].Name != entry {
		t.Fatalf("SmallEntries = %+v, %v", entries, err)
	}
	if n := c.n.Load(); n > 300<<10 {
		t.Errorf("%d bytes were read: only the two directories are needed", n)
	}
}

func TestNotAZip(t *testing.T) {
	if _, err := read(random(5000), pack, entry); err == nil {
		t.Error("ReadInner of random bytes: no error")
	}
	// The inner archive is not a zip.
	outer := makeZip(t, file{pack, zip.Store, random(5000)})
	if _, err := read(outer, pack, entry); err == nil {
		t.Error("ReadInner with an inner file that is no zip: no error")
	}
}

type countingReaderAt struct {
	r io.ReaderAt
	n atomic.Int64
}

func (c *countingReaderAt) ReadAt(p []byte, off int64) (int, error) {
	n, err := c.r.ReadAt(p, off)
	c.n.Add(int64(n))
	return n, err
}

func TestReadsLittle(t *testing.T) {
	inner := makeZip(t,
		file{"assets/bin/Data/big.resource", zip.Store, random(4 << 20)},
		file{entry, zip.Store, want},
	)
	outer := makeZip(t,
		file{"config.arm64_v8a.apk", zip.Store, random(4<<20 + 1)},
		file{pack, zip.Store, inner},
	)
	c := &countingReaderAt{r: bytes.NewReader(outer)}
	got, err := ReadInner(c, int64(len(outer)), pack, entry)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("ReadInner = %q, %v", got, err)
	}
	if n := c.n.Load(); n > 300<<10 {
		t.Errorf("%d bytes were read of a %d byte package: only the directories and the file are needed", n, len(outer))
	}
}
