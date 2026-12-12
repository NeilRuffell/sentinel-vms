package playback

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// ExternalRecording is a read-only descriptor for one locally authorized
// source file. Its canonical name is metadata only, never a disk path.
// The caller must validate the fMP4 index and hash and call Recheck before
// publishing an inventory entry. A marker alone does not validate media.
type ExternalRecording struct {
	File          *os.File
	SourceName    string
	CanonicalName string
	Start         time.Time
	info          os.FileInfo
	marker        os.FileInfo
}

// OpenExternalRecording opens a completed recording relative to an already
// open, locally configured source directory. It never follows basename
// symlinks, blocks on FIFOs, creates sidecars or changes source files.
func OpenExternalRecording(dir *os.File, name string, loc *time.Location) (*ExternalRecording, error) {
	if filepath.Base(name) != name {
		return nil, errors.New("invalid external source basename")
	}
	canonical, start, err := ExternalCaptureName(name, loc)
	if err != nil {
		return nil, err
	}
	marker, mi, err := openExternalRegular(dir, name+".complete")
	if err != nil {
		return nil, err
	}
	defer marker.Close()
	f, fi, err := openExternalRegular(dir, name)
	if err != nil {
		return nil, err
	}
	if fi.Size() <= 0 || fi.Size() > 32<<30 || mi.ModTime().Before(fi.ModTime()) {
		f.Close()
		return nil, errors.New("external recording empty, oversized or newer than completion marker")
	}
	return &ExternalRecording{File: f, SourceName: name, CanonicalName: canonical, Start: start, info: fi, marker: mi}, nil
}

func openExternalRegular(dir *os.File, name string) (*os.File, os.FileInfo, error) {
	fd, err := syscall.Openat(int(dir.Fd()), name, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	f := os.NewFile(uintptr(fd), name)
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil, nil, errors.New("external source is not a regular file")
	}
	return f, info, nil
}

// Recheck detects ordinary file/marker changes, removal and replacement
// during indexing or hashing. This is not a lock on an independent writer.
func (r *ExternalRecording) Recheck(dir *os.File) error {
	current, err := r.File.Stat()
	if err != nil || !sameExternalInfo(r.info, current) {
		return errors.New("external recording changed")
	}
	for _, item := range []struct {
		name string
		info os.FileInfo
	}{{r.SourceName, r.info}, {r.SourceName + ".complete", r.marker}} {
		f, info, err := openExternalRegular(dir, item.name)
		if err != nil {
			return err
		}
		f.Close()
		if !sameExternalInfo(item.info, info) {
			return errors.New("external source or completion marker changed")
		}
	}
	return nil
}

func sameExternalInfo(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}
