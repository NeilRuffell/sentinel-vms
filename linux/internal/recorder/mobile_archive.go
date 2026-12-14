package recorder

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
	if err := r.store.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM mobile_archives WHERE id=? AND expired=1)`, m.ID).Scan(&expired); err != nil || expired {
		return progress, errors.New("archive expired or unavailable")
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
	if _, err := r.store.DB.ExecContext(ctx, `INSERT INTO mobile_archives(id,camera,name,committed) VALUES(?,?,?,?) ON CONFLICT(id) DO NOTHING`, m.ID, a.Camera, m.Name, time.Now().Unix()); err != nil {
		return progress, err
	}
	progress.Committed = m.ID
	progress.Digest = m.Digest
	return progress, nil
}

// expireArchives only touches published server copies recorded in this
// recorder's journal. Age runs from verified publication, so importing an
// old backlog cannot immediately expire it. The tombstone prevents replay.
func (r *Recorder) expireArchives(cutoff time.Time) int {
	if !r.archiveMu.TryLock() {
		return 0
	}
	defer r.archiveMu.Unlock()
	ctx := r.ctx()
	rows, err := r.store.DB.QueryContext(ctx, `SELECT id,camera,name FROM mobile_archives WHERE expired=0 AND committed<? ORDER BY committed LIMIT 128`, cutoff.Unix())
	if err != nil {
		return 0
	}
	type entry struct{ id, cam, name string }
	var pending []entry
	for rows.Next() {
		var p entry
		if rows.Scan(&p.id, &p.cam, &p.name) == nil {
			pending = append(pending, p)
		}
	}
	rows.Close()
	if len(pending) == 0 {
		return 0
	}
	root, err := os.OpenRoot(r.recordingsRoot())
	if err != nil {
		return 0
	}
	defer root.Close()
	count := 0
	for _, p := range pending {
		if _, ok := playback.ParseName(p.name, time.UTC); !ok || !cameraIDPattern.MatchString(p.cam) || !strings.HasSuffix(p.name, "Z.mp4") {
			continue
		}
		if d, err := root.Lstat(p.cam); err != nil || !d.IsDir() {
			continue
		}
		if err := root.Remove(filepath.Join(p.cam, p.name)); err != nil && !os.IsNotExist(err) {
			continue
		}
		playback.RemoveSidecar(filepath.Join(r.recordingsRoot(), p.cam, p.name))
		msg := link.Event{Type: link.EventArchiveExpired, ID: "mobile:expired:" + p.id, ServerID: r.ServerID, CameraID: p.cam, Time: time.Now().UnixMilli(), Mobile: &link.MobileSegment{ID: p.id}}
		body, err := json.Marshal(msg)
		if err != nil {
			continue
		}
		tx, err := r.store.DB.BeginTx(ctx, nil)
		if err != nil {
			continue
		}
		if _, err = tx.ExecContext(ctx, "UPDATE mobile_archives SET expired=1 WHERE id=?", p.id); err == nil {
			_, err = tx.ExecContext(ctx, "INSERT INTO outbox(id,created_at,body) VALUES(?,?,?)", msg.ID, time.Now().Unix(), string(body))
		}
		if err != nil {
			tx.Rollback()
			continue
		}
		if tx.Commit() == nil {
			count++
		}
	}
	if count > 0 {
		r.flushSoon()
	}
	return count
}
