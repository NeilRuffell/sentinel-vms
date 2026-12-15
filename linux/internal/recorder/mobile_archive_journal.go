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
	"syscall"
	"time"

	"sentinel-linux/internal/link"
	"sentinel-linux/internal/playback"
)

// Recorder-side schema upgrade also works with the shared all-role database.
// Keep expired=1 as the permanent tombstone for compatibility with older code.
func ensureArchiveDeletionColumn(db *sql.DB) error {
	rows, err := db.Query("PRAGMA table_info(mobile_archives)")
	if err != nil {
		return err
	}
	found := map[string]bool{}
	for rows.Next() {
		var cid, notnull, pk int
		var name, typ string
		var defaultValue any
		if err := rows.Scan(&cid, &name, &typ, &notnull, &defaultValue, &pk); err != nil {
			rows.Close()
			return err
		}
		found[name] = true
	}
	err = rows.Err()
	rows.Close()
	if err != nil { return err }
	for _, column := range []struct{name, definition string}{
		{"delete_pending", "INTEGER NOT NULL DEFAULT 0"},
		{"managed", "INTEGER NOT NULL DEFAULT 1"},
	} {
		if !found[column.name] {
			if _, err := db.Exec("ALTER TABLE mobile_archives ADD COLUMN "+column.name+" "+column.definition); err != nil { return err }
		}
	}
	return nil
}

// The publication journal is the ownership boundary: a successful retry
// preserves the original commit date; a tombstone or name collision is refused.
func (s *Store) recordArchivePublication(ctx context.Context, camera string, m link.MobileSegment, now time.Time) error {
	res, err := s.DB.ExecContext(ctx, `INSERT INTO mobile_archives(id,camera,name,committed) VALUES(?,?,?,?)
 ON CONFLICT(id) DO UPDATE SET id=excluded.id WHERE mobile_archives.camera=excluded.camera AND mobile_archives.name=excluded.name AND mobile_archives.expired=0 AND mobile_archives.managed=1`,
		m.ID, camera, m.Name, now.Unix())
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errors.New("archive publication conflicts with existing ownership")
	}
	return nil
}

type archiveJournalEntry struct {
	id, camera, name string
	pending bool
}

func (p archiveJournalEntry) capture() (time.Time, bool) {
	t, ok := playback.ParseName(p.name, time.UTC)
	return t, ok && cameraIDPattern.MatchString(p.camera) && strings.HasSuffix(p.name, "Z.mp4")
}

// Read the journal, not the directory tree: unadopted external imports and
// files that merely look like mobile recordings are not deletion candidates.
func (s *Store) archiveEntries(ctx context.Context, query string, args ...any) ([]archiveJournalEntry, error) {
	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var entries []archiveJournalEntry
	for rows.Next() {
		var p archiveJournalEntry
		if err := rows.Scan(&p.id, &p.camera, &p.name, &p.pending); err != nil {
			return nil, err
		}
		entries = append(entries, p)
	}
	return entries, rows.Err()
}

func (r *Recorder) expireArchives(cutoff time.Time) int {
	if !r.archiveMu.TryLock() {
		return 0
	}
	defer r.archiveMu.Unlock()
	ctx := r.ctx()
	entries, err := r.store.archiveEntries(ctx, `SELECT id,camera,name,delete_pending FROM mobile_archives
 WHERE managed=1 AND (delete_pending=1 OR (expired=0 AND committed<?)) ORDER BY delete_pending DESC,committed LIMIT 128`, cutoff.Unix())
	if err != nil || len(entries) == 0 {
		return 0
	}
	count := 0
	base := r.recordingsRoot()
	for _, p := range entries {
		if r.removeJournalArchive(base, p, false) {
			count++
		}
	}
	if count > 0 {
		r.flushSoon()
	}
	return count
}

// A native archive competes with ordinary full-res recordings on the same
// filesystem. Hardlinks and other disks cannot relieve this root's pressure.
func (r *Recorder) archiveSpaceCandidates(base string, now time.Time) []spaceCandidate {
	if r.store == nil || r.Media != nil && r.Media.Onboard {
		return nil
	}
	entries, err := r.store.archiveEntries(r.ctx(), `SELECT id,camera,name,delete_pending FROM mobile_archives WHERE expired=0 AND managed=1`)
	if err != nil {
		return nil
	}
	rootInfo, err := os.Stat(base)
	if err != nil {
		return nil
	}
	var out []spaceCandidate
	for _, p := range entries {
		start, ok := p.capture()
		if !ok {
			continue
		}
		path := filepath.Join(base, p.camera, p.name)
		dir, err := os.Lstat(filepath.Dir(path))
		if err != nil || !dir.IsDir() {
			continue
		}
		fi, err := os.Lstat(path)
		if err != nil || now.Sub(fi.ModTime()) < recentWrite || !ownedFile(path) || !sameArchiveDisk(rootInfo, fi) {
			continue
		}
		entry := p
		out = append(out, spaceCandidate{path: path, start: start, tier: 2, archive: &entry})
	}
	return out
}

func sameArchiveDisk(a,b os.FileInfo) bool {
	x, xok := a.Sys().(*syscall.Stat_t)
	y, yok := b.Sys().(*syscall.Stat_t)
	return xok && yok && x.Dev == y.Dev
}

func (r *Recorder) removeArchiveForSpace(base string, p archiveJournalEntry) bool {
	if !r.archiveMu.TryLock() {
		return false
	}
	defer r.archiveMu.Unlock()
	ok := r.removeJournalArchive(base, p, true)
	if ok {
		r.flushSoon()
	}
	return ok
}

// removeJournalArchive runs under archiveMu, serializing publication and
// deletion. The trusted recorder root must not be modified by another writer.
// Persist the tombstone before unlink; a restart can finish pending removal,
// but a replaced file is never removed just because it shares a filename.
func (r *Recorder) removeJournalArchive(base string, p archiveJournalEntry, pressure bool) bool {
	ctx := r.ctx()
	start, ok := p.capture()
	if !ok {
		return false
	}
	// Prevent an in-process storage configuration change during removal.
	r.rootMu.RLock()
	defer r.rootMu.RUnlock()
	current := r.rootDir
	if current == "" {
		current = r.defaultRecordingsRoot()
	}
	if base != current {
		return false
	}
	var expired, pending bool
	if err := r.store.DB.QueryRowContext(ctx, `SELECT expired,delete_pending FROM mobile_archives WHERE id=? AND camera=? AND name=? AND managed=1`,p.id,p.camera,p.name).Scan(&expired,&pending); err != nil || expired && !pending {
		return false
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return false
	}
	defer root.Close()
	if dir, err := root.Lstat(p.camera); err != nil || !dir.IsDir() {
		return false
	}
	rel := filepath.Join(p.camera,p.name)
	fi, err := root.Lstat(rel)
	missing := os.IsNotExist(err)
	if missing && (!pending || pressure) || err != nil && !missing {
		return false
	}
	if !missing {
		if !fi.Mode().IsRegular() || fi.Size() <= 0 || fi.Size() > 32<<30 {
			return false
		}
		if pressure {
			rootInfo, err := root.Stat(".")
			if err != nil || !sameArchiveDisk(rootInfo, fi) || !ownedFile(filepath.Join(base,rel)) || time.Since(fi.ModTime()) < recentWrite {
				return false
			}
		}
		f, err := root.OpenFile(rel,os.O_RDONLY|syscall.O_NONBLOCK,0)
		if err != nil {
			return false
		}
		st, err := f.Stat()
		if err != nil || !os.SameFile(fi,st) || !st.Mode().IsRegular() {
			f.Close()
			return false
		}
		h := sha256.New()
		n, err := io.CopyN(h,f,st.Size())
		after, statErr := f.Stat()
		f.Close()
		m := link.MobileSegment{StartNS:start.UnixNano(),Digest:hex.EncodeToString(h.Sum(nil))}
		if err != nil || n != st.Size() || statErr != nil || after.Size()!=st.Size() || !after.ModTime().Equal(st.ModTime()) || m.Identity(p.camera)!=p.id || ctx.Err()!=nil {
			slog.Warn("archive removal refused: file identity changed","camera",p.camera,"name",p.name)
			return false
		}
		latest, err := root.Lstat(rel)
		if err != nil || !os.SameFile(st,latest) || latest.Size()!=st.Size() || !latest.ModTime().Equal(st.ModTime()) {
			return false
		}
	}
	if !pending {
		res, err := r.store.DB.ExecContext(ctx,`UPDATE mobile_archives SET expired=1,delete_pending=1 WHERE id=? AND camera=? AND name=? AND expired=0 AND managed=1`,p.id,p.camera,p.name)
		if err != nil {
			return false
		}
		if n, err := res.RowsAffected(); err != nil || n!=1 {
			return false
		}
	}
	if !missing {
		if err := root.Remove(rel); err != nil && !os.IsNotExist(err) {
			slog.Warn("archive removal pending","camera",p.camera,"name",p.name,"err",err)
			return false
		}
	}
	playback.RemoveSidecar(filepath.Join(base,rel))
	if err := syncMobileArchiveDirs(root.Open,p.camera); err != nil {
		return false
	}
	msg := link.Event{Type:link.EventArchiveExpired,ID:"mobile:expired:"+p.id,ServerID:r.ServerID,CameraID:p.camera,Time:time.Now().UnixMilli(),Mobile:&link.MobileSegment{ID:p.id}}
	body,err := json.Marshal(msg)
	if err != nil {
		return false
	}
	tx,err := r.store.DB.BeginTx(ctx,nil)
	if err != nil {
		return false
	}
	defer tx.Rollback()
	if _,err = tx.ExecContext(ctx,`UPDATE mobile_archives SET delete_pending=0 WHERE id=? AND expired=1 AND delete_pending=1 AND managed=1`,p.id); err!=nil {
		return false
	}
	if _,err = tx.ExecContext(ctx,`INSERT INTO outbox(id,created_at,body) VALUES(?,?,?) ON CONFLICT(id) DO NOTHING`,msg.ID,time.Now().Unix(),string(body)); err!=nil {
		return false
	}
	return tx.Commit()==nil
}
