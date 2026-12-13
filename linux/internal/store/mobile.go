package store

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"sentinel-linux/internal/link"
	"sentinel-linux/internal/playback"
)

type MobileSettings = link.MobileSettings

// RegisterMobileSegment accepts idempotent replays only from the currently
// assigned, non-revoked recording server. Never take an archive state from
// a device's own assertion.
func (s *Store) RegisterMobileSegment(ctx context.Context, device, camera string, m link.MobileSegment) error {
	digest, err := hex.DecodeString(m.Digest)
	if err != nil || len(digest) != 32 || m.Digest != hex.EncodeToString(digest) || m.ID != m.Identity(camera) || m.Size <= 0 || m.Size > 32<<30 || m.StartNS <= 0 || m.StartNS > time.Now().Add(24*time.Hour).UnixNano() || m.DurationNS <= 0 || m.DurationNS > int64(24*time.Hour) {
		return errors.New("invalid mobile recording metadata")
	}
	start, ok := playback.ParseName(m.Name, time.UTC)
	if !ok || !strings.HasSuffix(m.Name, "Z.mp4") || start.UnixNano() != m.StartNS || !playback.ValidInventoryIndex(m.Fragments, m.Size, time.Duration(m.DurationNS)) {
		return errors.New("invalid mobile index")
	}
	fragments, err := json.Marshal(m.Fragments)
	if err != nil {
		return err
	}
	res, err := s.DB.ExecContext(ctx, `INSERT INTO mobile_segments(camera_id,id,start_ns,duration_ns,size,sha256,low,name,fragments)
 SELECT c.id,?,?,?,?,?,?,?,? FROM cameras c JOIN recording_servers r ON r.id=c.recorder_id
 WHERE c.id=? AND c.mobile_settings!='' AND r.id=? AND r.revoked_at=0 AND r.id!='local'
 ON CONFLICT(camera_id,id) DO UPDATE SET id=excluded.id,
 onboard=CASE WHEN mobile_segments.onboard=0 AND mobile_segments.missing=1 AND mobile_segments.revision=0 AND EXISTS(SELECT 1 FROM mobile_external_archives e WHERE e.camera_id=mobile_segments.camera_id AND e.id=mobile_segments.id) THEN 1 ELSE mobile_segments.onboard END,
 missing=CASE WHEN mobile_segments.onboard=0 AND mobile_segments.missing=1 AND mobile_segments.revision=0 AND EXISTS(SELECT 1 FROM mobile_external_archives e WHERE e.camera_id=mobile_segments.camera_id AND e.id=mobile_segments.id) THEN 0 ELSE mobile_segments.missing END
 WHERE duration_ns=excluded.duration_ns AND size=excluded.size AND sha256=excluded.sha256 AND start_ns=excluded.start_ns AND low=excluded.low AND name=excluded.name AND fragments=excluded.fragments`, m.ID, m.StartNS, m.DurationNS, m.Size, m.Digest, m.Low, m.Name, fragments, camera, device)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil || n != 1 {
		return errors.New("unauthorized or conflicting mobile recording")
	}
	return nil
}

func (s *Store) ReconcileMobile(ctx context.Context, device, camera string, m *link.MobileInventory) error {
	if m == nil || m.Revision <= 0 || len(m.Entries) > 50000 {
		return errors.New("invalid mobile inventory")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var authorized bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM cameras c JOIN recording_servers r ON r.id=c.recorder_id WHERE c.id=? AND c.mobile_settings!='' AND c.recorder_id=? AND r.revoked_at=0)`, camera, device).Scan(&authorized); err != nil || !authorized {
		return errors.New("mobile inventory refused")
	}
	stmt, err := tx.PrepareContext(ctx, `UPDATE mobile_segments SET missing=?, revision=? WHERE camera_id=? AND id=? AND onboard=1 AND revision<?`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for id, present := range m.Entries {
		if len(id) != 64 {
			return errors.New("invalid inventory entry")
		}
		if _, err := stmt.ExecContext(ctx, !present, m.Revision, camera, id, m.Revision); err != nil {
			return err
		}
	}
	return tx.Commit()
}
