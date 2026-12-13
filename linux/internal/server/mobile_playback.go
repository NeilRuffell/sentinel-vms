package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"strings"
	"time"

	"sentinel-linux/internal/link"
	"sentinel-linux/internal/playback"
	"sentinel-linux/internal/store"
)

// The camera owner remains the logical playback audience. Each media
// request resolves the immutable name again, so a handoff after playlist
// generation does not leave a stale device URL.
func (s *Server) mobileSource(cam *store.Camera, onboard bool, archive string) (string, string) {
	if archive != "" && s.recorderConnected(archive) {
		if onboard {
			return archive, "both"
		}
		return archive, "archive"
	}
	if onboard && s.recorderConnected(cam.RecorderID) {
		return cam.RecorderID, "onboard"
	}
	return "", "unavailable"
}

// External archives use the local archive location but are only available
// with their explicitly configured read-only root and verified registry row.
func (s *Server) mobileSourceExternal(cam *store.Camera, onboard bool, archive, root string, available bool) (string, string) {
	if root != "" && (s.externalArchive == nil || s.externalArchive.camera != cam.ID || s.externalArchive.path != root || !available) {
		archive = ""
	}
	return s.mobileSource(cam, onboard, archive)
}

func (s *Server) mobilePlan(ctx context.Context, cam *store.Camera, from, to time.Time) (playback.Plan, footageTimeline, error) {
	tl := footageTimeline{Spans: []footageSpan{}, Pending: []footageSpan{}}
	var plan playback.Plan
	rows, err := s.Store.DB.QueryContext(ctx, `SELECT m.name,m.start_ns,m.duration_ns,m.size,m.low,(m.onboard AND NOT m.missing),COALESCE(m.archive_recorder_id,''),m.fragments,COALESCE(e.root,''),COALESCE(e.available,0)
 FROM mobile_segments m LEFT JOIN mobile_external_archives e ON e.camera_id=m.camera_id AND e.id=m.id
 WHERE m.camera_id=? AND m.start_ns<? AND m.start_ns+m.duration_ns>? ORDER BY m.start_ns,m.low,m.id LIMIT 10001`, cam.ID, to.UnixNano(), from.UnixNano())
	if err != nil {
		return plan, tl, err
	}
	defer rows.Close()
	var files []playback.File
	states := map[string]string{}
	total := 0
	for rows.Next() {
		var f playback.File
		var start, duration int64
		var onboard bool
		var archive, externalRoot string
		var externalAvailable bool
		var raw []byte
		if err := rows.Scan(&f.Name, &start, &duration, &f.Size, &f.Low, &onboard, &archive, &raw, &externalRoot, &externalAvailable); err != nil {
			return plan, tl, err
		}
		total += len(raw)
		if total > 64<<20 || len(files)+len(tl.Pending) >= 10000 {
			return plan, tl, errors.New("mobile timeline too large")
		}
		f.Start = time.Unix(0, start)
		_, loc := s.mobileSourceExternal(cam, onboard, archive, externalRoot, externalAvailable)
		quality := f.Quality()
		if loc == "unavailable" {
			if archive != "" || cam.Mobile.PersistentMetadata == nil || *cam.Mobile.PersistentMetadata {
				tl.Pending = append(tl.Pending, footageSpan{RecorderID: cam.RecorderID, Span: link.Span{Start: max(ms(from), ms(f.Start)), End: min(ms(to), ms(f.Start.Add(time.Duration(duration)))), Location: loc, Quality: quality}})
			}
			continue
		}
		var fragments []playback.Fragment
		if err := json.Unmarshal(raw, &fragments); err != nil {
			return plan, tl, err
		}
		f.Index = playback.PlanningIndex(fragments)
		states[f.Quality()+f.Name] = loc
		files = append(files, f)
	}
	if err := rows.Err(); err != nil {
		return plan, tl, err
	}
	plan = playback.BuildMobilePlan(files, from, to)
	for i, sp := range plan.Spans {
		f := plan.Runs[i].File
		tl.Spans = append(tl.Spans, footageSpan{RecorderID: cam.RecorderID, Span: link.Span{Start: ms(sp.Start), End: ms(sp.End), Media: sp.Media.Seconds(), Quality: f.Quality(), Location: states[f.Quality()+f.Name]}})
	}
	return plan, tl, nil
}

func (s *Server) mobileVideo(w http.ResponseWriter, r *http.Request, cam *store.Camera) {
	id := cam.ID
	if strings.HasSuffix(r.URL.Path, "/playback.m3u8") {
		from, to, err := parseWindow(r, maxTimelineWindow)
		if err != nil {
			writeError(w, 400, "invalid window")
			return
		}
		plan, _, err := s.mobilePlan(r.Context(), cam, from, to)
		if err != nil || len(plan.Runs) == 0 {
			writeError(w, 404, "recording unavailable")
			return
		}
		prefix := "/api/v1/cameras/" + id
		body := plan.M3U8(func(f *playback.File) (string, bool) {
			u := prefix + "/init/" + f.Name
			if f.Low {
				u += "?tier=low"
			}
			return u, false
		}, func(f *playback.File, p playback.Piece) string {
			key := 0
			if p.EndAtKey {
				key = 1
			}
			u := fmt.Sprintf("%s/pieces/%s?first=%d&last=%d&key=%d", prefix, f.Name, p.First, p.Last, key)
			if f.Low {
				u += "&tier=low"
			}
			return u
		})
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(body))
		return
	}
	name := path.Base(r.URL.Path)
	low := r.URL.Query().Get("tier") == "low" && !strings.HasPrefix(r.URL.Path, "/recordings/")
	var onboard bool
	var dest, externalRoot string
	var externalAvailable bool
	err := s.Store.DB.QueryRowContext(r.Context(), `SELECT (m.onboard AND NOT m.missing),COALESCE(m.archive_recorder_id,''),COALESCE(e.root,''),COALESCE(e.available,0)
 FROM mobile_segments m LEFT JOIN mobile_external_archives e ON e.camera_id=m.camera_id AND e.id=m.id WHERE m.camera_id=? AND m.name=? AND m.low=?`, id, name, low).Scan(&onboard, &dest, &externalRoot, &externalAvailable)
	rid, _ := s.mobileSourceExternal(cam, onboard, dest, externalRoot, externalAvailable)
	if err != nil || rid == "" {
		writeError(w, 404, "recording unavailable")
		return
	}
	if externalRoot != "" && rid == store.LocalRecorderID {
		if s.serveExternalArchive(w, r, cam.ID, name) { return }
		// An independently managed source can disappear between requests.
		// Fall back to a known onboard copy, never to an unrelated local file.
		rid, _ = s.mobileSource(cam, onboard, "")
		if rid == "" { writeError(w, 404, "recording unavailable"); return }
	}
	if rid == cam.RecorderID {
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		r = r.WithContext(ctx)
	}
	s.serveVideo(w, r, rid)
}

func (s *Server) mobileRecordings(ctx context.Context, cam *store.Camera) ([]segment, error) {
	rows, err := s.Store.DB.QueryContext(ctx, `SELECT m.name,m.start_ns,m.duration_ns,m.size,(m.onboard AND NOT m.missing),COALESCE(m.archive_recorder_id,''),COALESCE(e.root,''),COALESCE(e.available,0) FROM mobile_segments m LEFT JOIN mobile_external_archives e ON e.camera_id=m.camera_id AND e.id=m.id WHERE m.camera_id=? AND m.low=0 ORDER BY m.start_ns DESC,m.id`, cam.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []segment{}
	for rows.Next() {
		var g segment
		var start, dur int64
		var onboard bool
		var archive, externalRoot string
		var externalAvailable bool
		if err := rows.Scan(&g.Name, &start, &dur, &g.Size, &onboard, &archive, &externalRoot, &externalAvailable); err != nil {
			return nil, err
		}
		if rid, _ := s.mobileSourceExternal(cam, onboard, archive, externalRoot, externalAvailable); rid == "" {
			continue
		}
		g.Start = time.Unix(0, start).Unix()
		g.End = time.Unix(0, start+dur).Unix()
		g.RecorderID = cam.RecorderID
		g.URL = "/recordings/" + cam.ID + "/" + g.Name
		out = append(out, g)
	}
	return out, rows.Err()
}
