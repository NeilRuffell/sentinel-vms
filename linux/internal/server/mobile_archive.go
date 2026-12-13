package server

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"sentinel-linux/internal/bus"
	"sentinel-linux/internal/link"
)

// ArchiveMobile authorizes each part against the enrolled identity and
// current policy. Neither the destination nor any path comes from the PUT.
func (s *Server) ArchiveMobile(ctx context.Context, device, camera, id string, offset int64, data []byte) (link.ArchiveProgress, error) {
	var out link.ArchiveProgress
	denied := errors.New("mobile archive refused")
	if len(data) > link.MobileChunk || !cameraIDPattern.MatchString(camera) || len(id) != 64 || offset < 0 || !s.mobileUpload.TryLock() {
		return out, denied
	}
	defer s.mobileUpload.Unlock()
	cam, err := s.Store.Camera(ctx, camera)
	if err != nil || cam.RecorderID != device || cam.Mobile == nil || !cam.Mobile.AutomaticArchive || len(cam.Mobile.ApprovedNetworks) == 0 {
		return out, denied
	}
	dest := cam.Mobile.ArchiveRecorderID
	if dest == "" || dest == device || !s.recorderConnected(dest) || s.v2RecorderChoice(ctx, dest) != nil || s.v2RecorderChoice(ctx, device) != nil {
		return out, denied
	}
	var m link.MobileSegment
	m.ID = id
	var encoded []byte
	err = s.Store.DB.QueryRowContext(ctx, `SELECT name,start_ns,duration_ns,size,sha256,low,fragments FROM mobile_segments
 WHERE camera_id=? AND id=? AND onboard=1 AND expired=0 AND (archive_recorder_id IS NULL OR archive_recorder_id=?)`, camera, id, dest).Scan(&m.Name, &m.StartNS, &m.DurationNS, &m.Size, &m.Digest, &m.Low, &encoded)
	if err != nil || json.Unmarshal(encoded, &m.Fragments) != nil {
		return out, denied
	}
	// A historical in-place archive is never copied into the managed
	// retention tree. Acknowledge only after re-verifying the local bytes.
	var external bool
	if err := s.Store.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM mobile_external_archives WHERE camera_id=? AND id=?)", camera, id).Scan(&external); err != nil {
		return out, denied
	}
	if external {
		if dest != "local" || s.verifyExternalArchive(ctx, camera, m.Name) != nil { return out, denied }
		return link.ArchiveProgress{Offset:m.Size, Committed:m.ID, Digest:m.Digest, Policy:cam.Mobile.Fingerprint()}, nil
	}
	part := link.ArchivePart{Camera: camera, Segment: m, Offset: offset, Data: data}
	if err := s.command(ctx, dest, link.CmdMobileArchive, part, &out); err != nil {
		return link.ArchiveProgress{}, denied
	}
	if out.Committed != "" {
		if out.Committed != id || out.Offset != m.Size || out.Digest != m.Digest {
			return link.ArchiveProgress{}, denied
		}
		res, err := s.Store.DB.ExecContext(ctx, `UPDATE mobile_segments SET archive_recorder_id=?, committed_at=COALESCE(committed_at,?) WHERE camera_id=? AND id=? AND expired=0 AND (archive_recorder_id IS NULL OR archive_recorder_id=?)`, dest, time.Now().UnixMilli(), camera, id, dest)
		if err != nil {
			return link.ArchiveProgress{}, denied
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return link.ArchiveProgress{}, denied
		}
		if err := s.Store.Audit(ctx, "System", "Recordings", "Verified mobile archive", camera+" "+id+" "+dest); err != nil {
			return link.ArchiveProgress{}, denied
		}
		bus.Publish(s.Bus, TopicRecordingChanged, camera)
	}
	out.Policy = cam.Mobile.Fingerprint()
	return out, nil
}
