package recorder

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// ValidatePassivePaths requires existing, disjoint source and private state
// directories. Resolve symlinks before checking ancestry.
func ValidatePassivePaths(data, source string) (string, string, error) {
	if !filepath.IsAbs(data) || !filepath.IsAbs(source) {
		return "", "", errors.New("agent data and source must be absolute directories")
	}
	d, err := filepath.EvalSymlinks(data)
	if err != nil {
		return "", "", err
	}
	s, err := filepath.EvalSymlinks(source)
	if err != nil {
		return "", "", err
	}
	inside := func(parent, child string) bool {
		rel, err := filepath.Rel(parent, child)
		return err != nil || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
	}
	if inside(d, s) || inside(s, d) {
		return "", "", errors.New("agent data and recording source must be disjoint")
	}
	for _, p := range []string{d, s} {
		st, err := os.Stat(p)
		if err != nil || !st.IsDir() {
			return "", "", errors.New("agent data or recording source is not a directory")
		}
		if p == d && st.Mode().Perm()&0077 != 0 {
			return "", "", errors.New("agent data directory must be private (0700)")
		}
	}
	return d, s, nil
}

type passiveReader struct {
	ctx context.Context
	r   io.Reader
}

func (r passiveReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func passiveDigest(ctx context.Context, f *os.File, size int64) (string, error) {
	h := sha256.New()
	if _, err := io.CopyN(h, passiveReader{ctx, io.NewSectionReader(f, 0, size)}, size); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// passiveMarkerEvents reads Linux inotify records. Only actual completed
// marker names trigger targeted work. Overflow or invalidation requires a
// recovery scan rather than assuming the inventory is current.
func passiveMarkerEvents(b []byte) (names []string, recoverScan, invalidated bool) {
	for len(b) > 0 {
		if len(b) < syscall.SizeofInotifyEvent {
			return names, true, invalidated
		}
		mask := binary.NativeEndian.Uint32(b[4:8])
		n := uint64(binary.NativeEndian.Uint32(b[12:16]))
		if n > uint64(len(b)-syscall.SizeofInotifyEvent) {
			return names, true, invalidated
		}
		end := syscall.SizeofInotifyEvent + int(n)
		raw := b[syscall.SizeofInotifyEvent:end]
		b = b[end:]
		if mask&syscall.IN_Q_OVERFLOW != 0 {
			recoverScan = true
		}
		if mask&(syscall.IN_IGNORED|syscall.IN_DELETE_SELF|syscall.IN_MOVE_SELF|syscall.IN_UNMOUNT) != 0 {
			invalidated, recoverScan = true, true
		}
		if mask&syscall.IN_ISDIR != 0 || mask&(syscall.IN_CLOSE_WRITE|syscall.IN_MOVED_TO|syscall.IN_ATTRIB) == 0 {
			continue
		}
		i := bytes.IndexByte(raw, 0)
		if i < 0 {
			continue
		}
		name := string(raw[:i])
		if filepath.Base(name) == name && strings.HasSuffix(name, ".mp4.complete") {
			names = append(names, strings.TrimSuffix(name, ".complete"))
		}
	}
	return
}
