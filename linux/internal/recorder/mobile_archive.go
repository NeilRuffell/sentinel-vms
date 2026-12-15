package recorder

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"sentinel-linux/internal/link"
	"sentinel-linux/internal/playback"
)

// archivePart is a sequential, resumable write to a hidden staging file.
// The camera directory and final filename come solely from validated
// metadata. Link publishes without replacing even a competing writer.
func (r *Recorder) archivePart(ctx context.Context, a link.ArchivePart) (link.ArchiveProgress, error) {
	var progress link.ArchiveProgress
	m := a.Segment
	if !cameraIDPattern.MatchString(a.Camera) || m.Identity(a.Camera) != m.ID || m.Size <= 0 || m.Size > 32<<30 || m.StartNS <= 0 || m.Low || len(a.Data) > link.MobileChunk || a.Offset < 0 || a.Offset > m.Size-int64(len(a.Data)) || r.Media != nil && r.Media.Onboard {
		return progress, errors.New("invalid archive part")
	}
	if !r.archiveMu.TryLock() {
		return progress, errors.New("archive busy")
	}
	defer r.archiveMu.Unlock()
	if r.store == nil {
		return progress, errors.New("archive database unavailable")
	}
	var expired bool
	if err := r.store.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM mobile_archives WHERE id=? AND (expired=1 OR managed=0))`, m.ID).Scan(&expired); err != nil || expired {
		return progress, errors.New("archive expired, externally adopted, or unavailable")
	}
	base := r.recordingsRoot()
	if err := os.MkdirAll(base, 0700); err != nil {
		return progress, err
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return progress, err
	}
	defer root.Close()
	if err := root.Mkdir(a.Camera, 0700); err != nil && !os.IsExist(err) {
		return progress, err
	}
	if fi, err := root.Lstat(a.Camera); err != nil || !fi.IsDir() {
		return progress, errors.New("invalid archive folder")
	}
	name := filepath.Join(a.Camera, m.Name)
	start, ok := playback.ParseName(m.Name, time.UTC)
	if !ok || !strings.HasSuffix(m.Name, "Z.mp4") || start.UnixNano() != m.StartNS {
		return progress, errors.New("invalid capture name")
	}
	tmp := filepath.Join(a.Camera, "."+m.ID+".part")
	// A retry after publication re-verifies the bytes before acknowledging.
	_, err = root.Lstat(name)
	published := err == nil
	if err != nil && !os.IsNotExist(err) {
		return progress, err
	}
	target, flags := name, os.O_RDONLY
	if !published {
		target, flags = tmp, os.O_RDWR|os.O_CREATE
		if _, free, ok := diskFreePct(base); !ok || free < 256<<20+uint64(len(a.Data)) {
			return progress, errors.New("archive disk full")
		}
	}
	if fi, err := root.Lstat(target); err == nil && !fi.Mode().IsRegular() {
		return progress, errors.New("invalid archive target")
	}
	f, err := root.OpenFile(target, flags, 0600)
	if err != nil {
		return progress, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return progress, err
	}
	progress.Offset = st.Size()
	if !published && len(a.Data) > 0 && progress.Offset == a.Offset {
		if _, err := f.WriteAt(a.Data, a.Offset); err != nil {
			return progress, err
		}
		progress.Offset += int64(len(a.Data))
	}
	if !published && progress.Offset < m.Size {
		// A retry can observe bytes left by a failed write or sync. Never
		// acknowledge their offset without syncing the file and directories.
		if err := syncMobileArchiveStage(f, root.Open, a.Camera); err != nil {
			return link.ArchiveProgress{}, err
		}
		return progress, nil
	}
	if progress.Offset != m.Size {
		return progress, errors.New("conflicting size")
	}
	// Use the same immutable metadata contract as device registration and import.
	if err := m.Validate(a.Camera, time.Now()); err != nil {
		return progress, err
	}
	hash := sha256.New()
	ix, err := playback.ReadIndex(f, m.Size)
	if err != nil || !ix.Complete(m.Size) || int64(ix.Duration()) != m.DurationNS || !slices.Equal(ix.Fragments, m.Fragments) {
		if !published {
			_ = root.Remove(tmp)
		}
		return progress, errors.New("invalid archive media")
	}
	if _, err = io.CopyN(hash, f, m.Size); err != nil {
		return progress, err
	}
	if hex.EncodeToString(hash.Sum(nil)) != m.Digest {
		if !published {
			_ = root.Remove(tmp)
		}
		return progress, errors.New("archive integrity conflict")
	}
	if err := ctx.Err(); err != nil {
		return progress, err
	}
	if !published {
		if err := f.Sync(); err != nil {
			return progress, err
		}
		if err := root.Link(tmp, name); err != nil {
			return progress, err
		}
	}
	if err := syncMobileArchiveDirs(root.Open, a.Camera); err != nil {
		return progress, err
	}
	_ = root.Remove(tmp)
	if err := r.store.recordArchivePublication(ctx, a.Camera, m, time.Now()); err != nil {
		return progress, err
	}
	progress.Committed = m.ID
	progress.Digest = m.Digest
	return progress, nil
}

