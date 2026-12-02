// Package xapk reads one file out of an XAPK without reading the rest of it.
// An XAPK is a zip of APKs, and an APK is a zip; when the outer zip stores an
// APK uncompressed, the APK can be read where it lies.
package xapk

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
)

var (
	// ErrNoPack reports that the package has no inner archive of the name.
	ErrNoPack = errors.New("the package has no such inner archive")
	// ErrNoEntry reports that the inner archive has no file of the name.
	ErrNoEntry = errors.New("the inner archive has no such file")
	// ErrCompressed reports that the package compresses the inner archive,
	// so that it can only be read by reading all of it.
	ErrCompressed = errors.New("the inner archive is compressed and cannot be read in place")
)

// MaxEntry is the largest file ReadInner reads.
const MaxEntry = 1 << 20

// ReadInner returns the file named entry of the zip named pack inside the zip
// r of size bytes. Only the two directories and the file itself are read from
// r. The file may be compressed; pack must not be.
func ReadInner(r io.ReaderAt, size int64, pack, entry string) ([]byte, error) {
	off, innerSize, err := locate(r, size, pack)
	if err != nil {
		return nil, err
	}
	inner, err := open(io.NewSectionReader(r, off, innerSize), innerSize)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", pack, err)
	}
	return readFile(inner, entry, pack)
}

// ReadOuter returns the file named name of the zip r itself, such as the
// manifest.json of an XAPK.
func ReadOuter(r io.ReaderAt, size int64, name string) ([]byte, error) {
	outer, err := open(r, size)
	if err != nil {
		return nil, fmt.Errorf("read the package: %w", err)
	}
	return readFile(outer, name, "the package")
}

// locate returns where the zip named pack lies in the zip r and how long it
// is. pack must be stored uncompressed.
func locate(r io.ReaderAt, size int64, pack string) (off, length int64, err error) {
	outer, err := open(r, size)
	if err != nil {
		return 0, 0, fmt.Errorf("read the package: %w", err)
	}
	pf := find(outer, pack)
	if pf == nil {
		return 0, 0, fmt.Errorf("%w: %s", ErrNoPack, pack)
	}
	if pf.Method != zip.Store {
		return 0, 0, fmt.Errorf("%w: %s", ErrCompressed, pack)
	}
	if off, err = pf.DataOffset(); err != nil {
		return 0, 0, fmt.Errorf("find %s in the package: %w", pack, err)
	}
	return off, int64(pf.UncompressedSize64), nil
}

// readFile returns the file named name of z, which is called where in errors.
func readFile(z *zip.Reader, name, where string) ([]byte, error) {
	ef := find(z, name)
	if ef == nil {
		return nil, fmt.Errorf("%w: %s in %s", ErrNoEntry, name, where)
	}
	if ef.UncompressedSize64 > MaxEntry {
		return nil, fmt.Errorf("%s in %s is %d bytes, more than the %d that are read", name, where, ef.UncompressedSize64, MaxEntry)
	}
	rc, err := ef.Open()
	if err != nil {
		return nil, fmt.Errorf("open %s in %s: %w", name, where, err)
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, MaxEntry+1))
	if err != nil {
		return nil, fmt.Errorf("read %s in %s: %w", name, where, err)
	}
	if len(data) > MaxEntry {
		return nil, fmt.Errorf("%s in %s is more than the %d bytes that are read", name, where, MaxEntry)
	}
	return data, nil
}

// Small is a small file of the inner archive that can be read with one range
// of the package: its local header and its data lie in the Len bytes at Off.
type Small struct {
	Name string
	Off  int64 // where the local header of the file starts in the package
	Len  int64 // bytes from Off that hold the header and the data
	size int64 // bytes of the file
}

// headerSlack is how much room is left for the extra field of a local header,
// which the directory does not give the length of. zipalign pads there.
const headerSlack = 256

// SmallEntries lists the files of the zip named pack inside the zip r that
// are stored uncompressed, have a name that starts with prefix and hold 1 to
// maxSize bytes, in the order they lie in the package. Only the two
// directories are read. It is for finding a file whose name is not known:
// fetch the spans, then cut each file out with Data.
func SmallEntries(r io.ReaderAt, size int64, pack, prefix string, maxSize int64) ([]Small, error) {
	base, length, err := locate(r, size, pack)
	if err != nil {
		return nil, err
	}
	// The end of central directory record is the last thing in a zip, after
	// which only a comment of up to 65535 bytes may follow.
	tail := make([]byte, min(length, 22+65535))
	if _, err := r.ReadAt(tail, base+length-int64(len(tail))); err != nil {
		return nil, fmt.Errorf("read the end of %s: %w", pack, err)
	}
	end := bytes.LastIndex(tail, []byte("PK\x05\x06"))
	if end < 0 || end+22 > len(tail) {
		return nil, fmt.Errorf("read %s: %w", pack, zip.ErrFormat)
	}
	count := int64(binary.LittleEndian.Uint16(tail[end+10:]))
	dirSize := int64(binary.LittleEndian.Uint32(tail[end+12:]))
	dirOff := int64(binary.LittleEndian.Uint32(tail[end+16:]))
	if count == 0xFFFF || dirSize == 0xFFFFFFFF || dirOff == 0xFFFFFFFF {
		return nil, fmt.Errorf("%s is a zip64 archive, which the search for small files does not read", pack)
	}
	if dirOff+dirSize > length {
		return nil, fmt.Errorf("read %s: %w", pack, zip.ErrFormat)
	}
	dir := make([]byte, dirSize)
	if _, err := r.ReadAt(dir, base+dirOff); err != nil {
		return nil, fmt.Errorf("read the directory of %s: %w", pack, err)
	}
	var out []Small
	for p := 0; p+46 <= len(dir) && string(dir[p:p+4]) == "PK\x01\x02"; {
		method := binary.LittleEndian.Uint16(dir[p+10:])
		csize := int64(binary.LittleEndian.Uint32(dir[p+20:]))
		usize := int64(binary.LittleEndian.Uint32(dir[p+24:]))
		nameLen := int(binary.LittleEndian.Uint16(dir[p+28:]))
		extraLen := int(binary.LittleEndian.Uint16(dir[p+30:]))
		commentLen := int(binary.LittleEndian.Uint16(dir[p+32:]))
		headerOff := int64(binary.LittleEndian.Uint32(dir[p+42:]))
		if p+46+nameLen > len(dir) {
			return nil, fmt.Errorf("read the directory of %s: %w", pack, zip.ErrFormat)
		}
		name := string(dir[p+46 : p+46+nameLen])
		p += 46 + nameLen + extraLen + commentLen
		if method != zip.Store || csize != usize || usize < 1 || usize > maxSize || !strings.HasPrefix(name, prefix) {
			continue
		}
		span := min(30+int64(nameLen)+headerSlack+usize, length-headerOff)
		out = append(out, Small{Name: name, Off: base + headerOff, Len: span, size: usize})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Off < out[j].Off })
	return out, nil
}

// Data cuts the file out of raw, the bytes of the package at Off (Len of
// them, or more). ok is false if raw does not start with the local header of
// a file or does not reach to the end of its data.
func (s Small) Data(raw []byte) (data []byte, ok bool) {
	if len(raw) < 30 || string(raw[:4]) != "PK\x03\x04" {
		return nil, false
	}
	start := 30 + int64(binary.LittleEndian.Uint16(raw[26:])) + int64(binary.LittleEndian.Uint16(raw[28:]))
	if start+s.size > int64(len(raw)) {
		return nil, false
	}
	return raw[start : start+s.size], true
}

// open reads the directory of a zip. Names that would be unsafe to extract
// are no error: nothing is written to disk.
func open(r io.ReaderAt, size int64) (*zip.Reader, error) {
	z, err := zip.NewReader(r, size)
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) {
		return nil, err
	}
	return z, nil
}

func find(z *zip.Reader, name string) *zip.File {
	for _, f := range z.File {
		if f.Name == name {
			return f
		}
	}
	return nil
}
