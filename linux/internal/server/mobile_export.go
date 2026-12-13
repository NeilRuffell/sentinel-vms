package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
	"strings"

	"sentinel-linux/internal/detect"
	"sentinel-linux/internal/link"
	"sentinel-linux/internal/media"
	"sentinel-linux/internal/playback"
	"sentinel-linux/internal/store"
	"sentinel-linux/internal/videogw"
)

// mobileCut retrieves only the requested native keyframe runs, never whole
// remote recordings. The normal export pipeline handles masks and watermarks.
func (s *Server) mobileCut(ctx context.Context, cam *store.Camera, a link.ExportArgs, snapshot bool) (out *os.File, jpeg []byte, result link.ExportResult, err error) {
	return s.mobileCutWith(ctx, cam, a, snapshot, "", nil)
}

// mobileCutWith uses the same native source resolution and privacy options for
// short and long jobs. prepared is an internal local recorder export path,
// never a path supplied by an API caller.
func (s *Server) mobileCutWith(ctx context.Context, cam *store.Camera, a link.ExportArgs, snapshot bool, prepared string, progress func(int,int)) (out *os.File, jpeg []byte, result link.ExportResult, err error) {
	if !s.mobileCutMu.TryLock() {
		return nil, nil, result, errors.New("mobile export busy")
	}
	defer s.mobileCutMu.Unlock()
	from, to := time.UnixMilli(a.From), time.UnixMilli(a.To)
	limit := playback.MaxClip
	if progress != nil {
		limit = playback.MaxLongExport
	}
	if !to.After(from) || to.Sub(from) > limit {
		return nil, nil, result, inputError{"invalid mobile export window"}
	}
	// Export cannot hide a known unavailable segment even if the operator
	// disabled offline metadata display. Check the exact plan snapshot too,
	// since the device may reconnect between the plan and source check.
	exportCam := *cam
	policy := *cam.Mobile
	persist := true
	policy.PersistentMetadata = &persist
	exportCam.Mobile = &policy
	plan, timeline, err := s.mobilePlan(ctx, &exportCam, from, to)
	if err != nil {
		return nil, nil, result, err
	}
	if len(timeline.Pending) != 0 {
		return nil,nil,result,inputError{"requested mobile footage unavailable"}
	}
	// Even when offline metadata display is disabled, omitted footage must
	// not be presented as a complete export.
	if _, err := s.mobileRangeSources(ctx, cam, from, to); err != nil {
		return nil, nil, result, err
	}
	if len(plan.Runs) == 0 {
		return nil, nil, result, playback.ErrNoRecording
	}
	var files []playback.File
	seen := map[*playback.File]bool{}
	for _, run := range plan.Runs {
		if !seen[run.File] {
			files = append(files, *run.File)
			seen[run.File] = true
		}
	}
	zones, err := s.Store.CameraZones(ctx, cam.ID)
	if err != nil {
		return nil, nil, result, err
	}
	masks := media.MaskRects(store.LinkZones(zones))
	workRoot := s.Store.DataDir()
	if progress != nil {
		// Only one mobile cut holds mobileCutMu. Sweep scratch from previous
		// crashed long jobs without touching the recorder's other exports.
		workRoot = filepath.Join(workRoot, "mobile-exports-long")
		if err := os.MkdirAll(workRoot, 0700); err != nil {
			return nil,nil,result,err
		}
		entries, err := os.ReadDir(workRoot)
		if err != nil { return nil,nil,result,err }
		for _, entry := range entries {
			if entry.IsDir() && strings.HasPrefix(entry.Name(), "mobile-export-") {
				if err := os.RemoveAll(filepath.Join(workRoot,entry.Name())); err != nil { return nil,nil,result,err }
			}
		}
	}
	work, err := os.MkdirTemp(workRoot, "mobile-export-")
	if err != nil {
		return nil, nil, result, err
	}
	defer os.RemoveAll(work)
	lib := &playback.Library{}
	remaining := int64(4 << 30)
	if progress != nil {
		// Bound total materialized bytes; large jobs still use native
		// disk preflight and chunk-by-chunk temporary files.
		remaining = 64 << 30
	}
	lib.WriteRunContext = func(ctx context.Context, dst io.Writer, run playback.Run) error {
		fetch := func(url string) error {
			if run.File.Low {
				url += "&tier=low"
			}
			if err := ctx.Err(); err != nil { return err }
			reqCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(reqCtx, "GET", url, nil)
			if err != nil {
				return err
			}
			req.Header.Set(videogw.TokenAuthHeader, "1")
			capture := videogw.NewCapture(32 << 20)
			s.mobileVideo(capture, req, cam)
			if capture.Over || capture.Status() != 200 || capture.Buf.Len() == 0 {
				return errors.New("mobile footage unavailable during export")
			}
			remaining -= int64(capture.Buf.Len())
			if remaining < 0 {
				return errors.New("mobile export workspace limit exceeded")
			}
			if progress != nil {
				free, err := playback.FreeBytes(work)
				if err != nil { return err }
				if free < uint64(capture.Buf.Len()) + 256<<20 { return playback.ErrDiskSpace }
			}
			_, err = io.Copy(dst, &capture.Buf)
			return err
		}
		prefix := "/api/v1/cameras/" + cam.ID
		if err := fetch(prefix + "/init/" + run.File.Name + "?original=1"); err != nil {
			return err
		}
		for _, pc := range run.Pieces {
			key := 0
			if pc.EndAtKey {
				key = 1
			}
			if err := fetch(fmt.Sprintf("%s/pieces/%s?first=%d&last=%d&key=%d", prefix, run.File.Name, pc.First, pc.Last, key)); err != nil {
				return err
			}
		}
		return nil
	}
	ffmpeg := detect.Find(s.Store.DataDir())
	if snapshot {
		jpg, err := playback.Snapshot(ctx, ffmpeg, lib, cam.ID, files, from, work)
		if err == nil && len(masks) > 0 {
			jpg, err = media.MaskJPEG(jpg, masks)
		}
		return nil, jpg, result, err
	}
	regions, err := playback.ValidateRegions(a.Blur)
	if err != nil {
		return nil, nil, result, err
	}
	opts := playback.ExportOptions{Blur: regions, PreferSmall: a.Prefer == link.PreferSmall}
	if a.Watermark != "" {
		opts.Watermark = playback.WatermarkText(a.Watermark)
	}
	for _, m := range masks {
		opts.Masks = append(opts.Masks, [4]float64{m.X0, m.Y0, m.X1, m.Y1})
	}
	target := filepath.Join(work, "clip.mp4")
	if progress != nil {
		// Native keyframe splitting, per-piece encoding, and concat; no
		// new media pipeline. Work is central, never on the passive agent.
		if err := playback.LongExport(ctx, playback.LongOptions{
			FFmpeg:ffmpeg, Lib:lib, CameraID:cam.ID, Files:playback.OneTier(files,from,to),
			From:from, To:to, WorkDir:work, Out:target, Export:opts, Progress:progress,
		}); err != nil { return nil,nil,result,err }
	} else if err := playback.ExportWith(ctx, ffmpeg, lib, cam.ID, files, from, to, work, target, opts); err != nil {
		return nil, nil, result, err
	}
	f, err := os.Open(target)
	if err != nil {
		return nil, nil, result, err
	}
	hash := sha256.New()
	n, err := io.Copy(hash, f)
	if err == nil {
		_, err = f.Seek(0, 0)
	}
	if err != nil {
		f.Close()
		return nil, nil, result, err
	}
	if err := ctx.Err(); err != nil {
		f.Close()
		return nil,nil,result,err
	}
	if prepared != "" {
		// Publish without replacing an existing prepared export. The
		// recorder's usual download/adoption/expiry paths own it now.
		if err := os.Link(target,prepared); err != nil {
			f.Close()
			return nil,nil,result,err
		}
	}
	// The caller owns the open descriptor. The temporary pathname is removed
	// on return, even if the client never downloads the result.
	return f, nil, link.ExportResult{Token: randomHex(16), Size: n, SHA256: hex.EncodeToString(hash.Sum(nil))}, nil
}

func (s *Server) mobileRangeSources(ctx context.Context, cam *store.Camera, from, to time.Time) (map[string]bool, error) {
	sources := make(map[string]bool)
	rows, err := s.Store.DB.QueryContext(ctx, `SELECT DISTINCT (m.onboard AND NOT m.missing),COALESCE(m.archive_recorder_id,''),COALESCE(e.root,''),COALESCE(e.available,0) FROM mobile_segments m LEFT JOIN mobile_external_archives e ON e.camera_id=m.camera_id AND e.id=m.id WHERE m.camera_id=? AND m.start_ns<? AND m.start_ns+m.duration_ns>?`, cam.ID, to.UnixNano(), from.UnixNano())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var onboard bool
		var dest, externalRoot string
		var externalAvailable bool
		if err := rows.Scan(&onboard, &dest, &externalRoot, &externalAvailable); err != nil {
			return nil, err
		}
		rid, _ := s.mobileSourceExternal(cam, onboard, dest, externalRoot, externalAvailable)
		sources[rid] = true
		if rid == "" {
			return nil, inputError{"requested mobile footage unavailable"}
		}
	}
	return sources, rows.Err()
}
