package recorder

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"sentinel-linux/internal/link"
	"sentinel-linux/internal/playback"
)

type mobileUploader interface {
	UploadMobile(context.Context, string, string, int64, []byte, []string) (link.ArchiveProgress, error)
}

// One worker per onboard recorder. A zero-byte probe asks the destination
// for its durable offset, including after a process restart or a lost ACK.
func (r *Recorder) runArchive(ctx context.Context) {
	delay := time.Second
	recovered := ""
	var nextScan time.Time
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		cfg := r.config()
		if len(cfg.Cameras) != 1 {
			continue
		}
		cam := cfg.Cameras[0]
		if recovered != cam.ID || time.Now().After(nextScan) {
			nextScan = time.Now().Add(30 * time.Minute)
			r.recoverClosed(ctx, cam.ID)
			recovered = cam.ID
		}
		uploader, ok := r.currentSink().(mobileUploader)
		if !ok || cam.Mobile == nil || !cam.Mobile.AutomaticArchive {
			delay = 2 * time.Second
			continue
		}
		err := r.transferNext(ctx, cam, uploader)
		r.archivePaused.Store(err != nil && !errors.Is(err, sql.ErrNoRows))
		switch {
		case errors.Is(err, sql.ErrNoRows):
			delay = 3 * time.Second
		case err != nil:
			slog.Warn("mobile archive paused; retaining original")
			delay = min(max(delay*2, 2*time.Second), time.Minute)
		default:
			delay = 100 * time.Millisecond
		}
	}
}

func (r *Recorder) recoverClosed(ctx context.Context, camera string) {
	if !cameraIDPattern.MatchString(camera) {
		return
	}
	dir := filepath.Join(r.recordingsRoot(), camera)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if ctx.Err() != nil {
			return
		}
		if !strings.HasSuffix(e.Name(), "Z.mp4") || !e.Type().IsRegular() {
			continue
		}
		info, err := e.Info()
		if err != nil || time.Since(info.ModTime()) < time.Minute {
			continue
		}
		var exists bool
		if err := r.store.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM onboard_files WHERE camera=? AND name=?)`, camera, e.Name()).Scan(&exists); err != nil || exists {
			continue
		}
		if err := r.queueSegment(ctx, camera, e.Name()); err != nil {
			slog.Warn("mobile backlog entry unavailable")
		}
	}
}

func (r *Recorder) transferNext(ctx context.Context, cam link.CameraConfig, up mobileUploader) error {
	policy := cam.Mobile
	if policy == nil || !policy.AutomaticArchive || len(policy.ApprovedNetworks) == 0 || policy.ArchiveRecorderID == "" {
		return sql.ErrNoRows
	}
	var id, name, digest string
	var size, committed int64
	cutoff := int64(0)
	if policy.Retention == "delete" {
		cutoff = time.Now().UnixMilli()
	}
	if policy.Retention == "delay" && policy.DelayHours > 0 && policy.DelayHours <= 87600 {
		cutoff = time.Now().Add(-time.Duration(policy.DelayHours) * time.Hour).UnixMilli()
	}
	err := r.store.DB.QueryRowContext(ctx, `SELECT id,name,size,digest,committed FROM onboard_files
 WHERE camera=? AND removed=0 AND committed<=? AND NOT EXISTS(SELECT 1 FROM outbox WHERE outbox.id='mobile:'||onboard_files.id)
 ORDER BY last_attempt,committed DESC,name LIMIT 1`, cam.ID, cutoff).Scan(&id, &name, &size, &digest, &committed)
	if err != nil {
		return err
	}
	if _, err := r.store.DB.ExecContext(ctx, `UPDATE onboard_files SET last_attempt=? WHERE id=?`, time.Now().UnixMilli(), id); err != nil {
		return err
	}
	if _, ok := playback.ParseName(name, time.UTC); !ok || !strings.HasSuffix(name, "Z.mp4") || !cameraIDPattern.MatchString(cam.ID) {
		return errors.New("invalid onboard identity")
	}
	root, err := os.OpenRoot(r.recordingsRoot())
	if err != nil {
		return err
	}
	defer root.Close()
	rel := filepath.Join(cam.ID, name)
	st, err := root.Lstat(rel)
	if err != nil || !st.Mode().IsRegular() || st.Size() != size {
		return errors.New("original unavailable")
	}
	f, err := root.Open(rel)
	if err != nil {
		return err
	}
	defer f.Close()
	var offset int64
	var part []byte
	for {
		current, ok := r.camera(cam.ID)
		if !ok || current.Mobile != policy {
			return errors.New("policy changed")
		}
		request, cancel := context.WithTimeout(ctx, 2*time.Minute)
		progress, err := up.UploadMobile(request, cam.ID, id, offset, part, policy.ApprovedNetworks)
		cancel()
		if err != nil {
			return err
		}
		if progress.Policy != policy.Fingerprint() {
			return errors.New("archive policy out of date")
		}
		if progress.Committed != "" {
			if progress.Committed != id || progress.Digest != digest || progress.Offset != size {
				return errors.New("bad archive acknowledgment")
			}
			if committed == 0 {
				_, err := r.store.DB.ExecContext(ctx, `UPDATE onboard_files SET committed=? WHERE id=? AND committed=0`, time.Now().UnixMilli(), id)
				return err
			}
			// Re-verify the committed copy on a new request after the delay. Only
			// the exact original can be removed. Never delete an edited file.
			h := sha256.New()
			if _, err := io.CopyN(h, f, size); err != nil || hex.EncodeToString(h.Sum(nil)) != digest {
				return errors.New("original changed")
			}
			now, err := root.Lstat(rel)
			if err != nil || !os.SameFile(st, now) || now.Size() != size || !now.ModTime().Equal(st.ModTime()) {
				return errors.New("original replaced")
			}
			r.cfgMu.RLock()
			defer r.cfgMu.RUnlock()
			if r.cams[cam.ID].Mobile != policy || ctx.Err() != nil {
				return errors.New("policy no longer active")
			}
			if err := root.Remove(rel); err != nil {
				return err
			}
			playback.RemoveSidecar(filepath.Join(r.recordingsRoot(), rel))
			return r.noteRemoval(ctx, cam.ID, id)
		}
		if committed != 0 {
			return errors.New("archive no longer verified")
		}
		if progress.Offset < 0 || progress.Offset >= size || len(part) > 0 && progress.Offset <= offset {
			return errors.New("invalid resume offset")
		}
		offset = progress.Offset
		part = make([]byte, min(int64(link.MobileChunk), size-offset))
		if _, err := f.ReadAt(part, offset); err != nil {
			return err
		}
	}
}

func (r *Recorder) noteRemoval(ctx context.Context, camera, id string) error {
	msg := link.Event{Type: link.EventMobileRemoved, ID: "mobile:removed:" + id, ServerID: r.ServerID, CameraID: camera, Time: time.Now().UnixMilli(), Mobile: &link.MobileSegment{ID: id}}
	body, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	tx, err := r.store.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "UPDATE onboard_files SET removed=1 WHERE id=? AND committed>0", id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO outbox(id,created_at,body) VALUES(?,?,?)", msg.ID, time.Now().Unix(), string(body)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	r.flushSoon()
	return nil
}

// ReconcileMobile runs on reconnect after the durable outbox has replayed.
// A failed listing produces no availability assertion. Never transmit paths.
func (r *Recorder) ReconcileMobile(ctx context.Context) {
	cfg := r.config()
	if len(cfg.Cameras) != 1 || !cfg.Cameras[0].Onboard || r.store == nil {
		return
	}
	camera := cfg.Cameras[0].ID
	if !cameraIDPattern.MatchString(camera) {
		return
	}
	r.recoverClosed(ctx, camera)
	dir := filepath.Join(r.recordingsRoot(), camera)
	listing, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	sizes := map[string]int64{}
	for _, entry := range listing {
		if !strings.HasSuffix(entry.Name(), "Z.mp4") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return
		}
		if info.Mode().IsRegular() {
			sizes[entry.Name()] = info.Size()
		}
	}
	inv := link.MobileInventory{Entries: map[string]bool{}}
	err = r.store.DB.QueryRowContext(ctx, `INSERT INTO onboard_revisions(camera,revision) VALUES(?,1) ON CONFLICT(camera) DO UPDATE SET revision=revision+1 RETURNING revision`, camera).Scan(&inv.Revision)
	if err != nil {
		return
	}
	rows, err := r.store.DB.QueryContext(ctx, `SELECT id,name,size FROM onboard_files WHERE camera=? AND removed=0 LIMIT 50001`, camera)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id, name string
		var size int64
		if rows.Scan(&id, &name, &size) != nil || len(inv.Entries) >= 50000 {
			return
		}
		inv.Entries[id] = sizes[name] == size
	}
	if rows.Err() != nil || len(inv.Entries) == 0 {
		return
	}
	if sink := r.currentSink(); sink != nil {
		err := sink.Event(ctx, link.Event{ID: link.NewID(), CameraID: camera, ServerID: r.ServerID, Type: link.EventMobileInventory, Inventory: &inv, Time: time.Now().UnixMilli()})
		if err != nil {
			slog.Warn("mobile inventory refresh deferred")
		}
	}
}
