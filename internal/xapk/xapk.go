// Package xapk reads one file out of an XAPK without reading the rest of it.
// An XAPK is a zip of APKs, and an APK is a zip; when the outer zip stores an
// APK uncompressed, the APK can be read where it lies.
package xapk

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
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
	outer, err := open(r, size)
	if err != nil {
		return nil, fmt.Errorf("read the package: %w", err)
	}
	pf := find(outer, pack)
	if pf == nil {
		return nil, fmt.Errorf("%w: %s", ErrNoPack, pack)
	}
	if pf.Method != zip.Store {
		return nil, fmt.Errorf("%w: %s", ErrCompressed, pack)
	}
	off, err := pf.DataOffset()
	if err != nil {
		return nil, fmt.Errorf("find %s in the package: %w", pack, err)
	}
	innerSize := int64(pf.UncompressedSize64)
	inner, err := open(io.NewSectionReader(r, off, innerSize), innerSize)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", pack, err)
	}
	ef := find(inner, entry)
	if ef == nil {
		return nil, fmt.Errorf("%w: %s in %s", ErrNoEntry, entry, pack)
	}
	if ef.UncompressedSize64 > MaxEntry {
		return nil, fmt.Errorf("%s in %s is %d bytes, more than the %d that are read", entry, pack, ef.UncompressedSize64, MaxEntry)
	}
	rc, err := ef.Open()
	if err != nil {
		return nil, fmt.Errorf("open %s in %s: %w", entry, pack, err)
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, MaxEntry+1))
	if err != nil {
		return nil, fmt.Errorf("read %s in %s: %w", entry, pack, err)
	}
	if len(data) > MaxEntry {
		return nil, fmt.Errorf("%s in %s is more than the %d bytes that are read", entry, pack, MaxEntry)
	}
	return data, nil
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
