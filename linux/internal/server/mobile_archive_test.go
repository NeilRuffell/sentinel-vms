package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"sentinel-linux/internal/link"
	"sentinel-linux/internal/playback"
	"sentinel-linux/internal/store"
)

type stalledMobile struct {
	link.Recorder
	reads atomic.Int32
}

func (d *stalledMobile) Video() http.Handler {
	d.reads.Add(1)
	time.Sleep(time.Second)
	return d.Recorder.Video()
}
func (d *stalledMobile) Command(ctx context.Context, c link.Command) (link.Result, error) {
	d.reads.Add(1)
	time.Sleep(time.Second)
	return d.Recorder.Command(ctx, c)
}

func TestMobileArchivePlayback(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("needs ffmpeg")
	}
	s := newCompanionServer(t)
	dev := addRecorder(t, s, "device", "Test onboard")
	dev.Media.Onboard = true
	dst := addRecorder(t, s, "archive", "Test archive")
	h := s.Handler()
	admin := v2Token(t, s, "owner", "Admin")
	ctx := context.Background()
	code, resp := v2Call(t, h, "POST", "/api/v2/cameras", admin, `{"name":"Road","recorderId":"device","rtspUrl":"rtsp://127.0.0.1:18554/test","mobile":{"automaticArchive":true,"archiveRecorderId":"archive","approvedNetworks":["84c49eb4-7813-4b43-a908-e5643d83ba29"]}}`)
	if code != 201 {
		t.Fatal(code, resp)
	}
	id := resp["id"].(string)
	start := time.Now().UTC().Add(-time.Hour).Truncate(time.Second).Add(123456 * time.Microsecond)
	dir := filepath.Join(dev.RecordingsRoot(), id)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	mark := &store.Bookmark{CameraID: id, AtMs: ms(start.Add(6 * time.Second)), Title: "Mobile marker", CreatedBy: "owner"}
	if err := s.Store.AddBookmark(ctx, mark); err != nil {
		t.Fatal(err)
	}
	var names []string
	var middle link.MobileSegment
	var archive []byte
	for i := 0; i < 3; i++ {
		capture := start.Add(time.Duration(i) * 5 * time.Second)
		name := capture.Format("20060102-150405") + "-123456Z.mp4"
		names = append(names, name)
		file := filepath.Join(dir, name)
		if b, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", fmt.Sprintf("testsrc2=size=160x90:rate=10,eq=brightness=%.2f", float64(i)*.1), "-t", "4", "-c:v", "libx264", "-bf", "0", "-g", "10", "-movflags", "+frag_keyframe+empty_moov+default_base_moof", file).CombinedOutput(); err != nil {
			t.Fatalf("%s %v", b, err)
		}
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		ix, err := playback.ReadIndex(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		m := link.MobileSegment{Name: name, StartNS: capture.UnixNano(), Size: int64(len(data)), Digest: fmt.Sprintf("%x", sha256.Sum256(data)), DurationNS: int64(ix.Duration()), Fragments: ix.Fragments}
		m.ID = m.Identity(id)
		if err := s.Store.RegisterMobileSegment(ctx, "archive", id, m); err == nil {
			t.Fatal("foreign registration")
		}
		for range 2 {
			if err := s.Store.RegisterMobileSegment(ctx, "device", id, m); err != nil {
				t.Fatal(err)
			}
		}
		if i == 1 {
			middle = m
			archive = data
		}
	}
	upload := func(off int64, b []byte) link.ArchiveProgress {
		p, err := s.ArchiveMobile(ctx, "device", id, middle.ID, off, b)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if _, err := s.ArchiveMobile(ctx, "archive", id, middle.ID, 0, archive); err == nil {
		t.Fatal("foreign upload")
	}
	corrupted := bytes.Clone(archive)
	corrupted[len(corrupted)/2] ^= 1
	if _, err := s.ArchiveMobile(ctx, "device", id, middle.ID, 0, corrupted); err == nil {
		t.Fatal("corruption accepted")
	}
	if p := upload(0, archive[:1024]); p.Committed != "" || p.Offset != 1024 {
		t.Fatal(p)
	}
	if _, err := os.Stat(filepath.Join(dst.RecordingsRoot(), id, middle.Name)); !os.IsNotExist(err) {
		t.Fatal("partial publication")
	}
	if p := upload(0, nil); p.Offset != 1024 {
		t.Fatal(p)
	}
	ack := upload(1024, archive[1024:])
	if ack.Policy == "" || ack.Committed != middle.ID || ack.Digest != middle.Digest || upload(0, nil) != ack {
		t.Fatal("commit mismatch")
	}
	// If the selected bytes come from the onboard copy, this will fail.
	if err := os.Remove(filepath.Join(dir, middle.Name)); err != nil {
		t.Fatal(err)
	}
	from, to := start.Add(-time.Second), start.Add(16*time.Second)
	tl, err := s.recordedTimeline(ctx, id, from, to)
	if err != nil || len(tl.Spans) != 3 || tl.Spans[1].Location != "both" {
		t.Fatal(tl, err)
	}
	token := mustVideoToken(t, s, admin, id, "playback")
	get := func(url string) []byte {
		w := gatewayGet(h, url)
		if w.Code != 200 {
			t.Fatalf("media HTTP %d: %.120s", w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	url := fmt.Sprintf("%s/api/v1/cameras/%s/playback.m3u8?from=%d&to=%d", token, id, ms(from), ms(to))
	pl := string(get(url))
	if strings.Count(pl, "#EXT-X-DISCONTINUITY") != 2 {
		t.Fatalf("playlist %.120s", pl)
	}
	for _, name := range names {
		if !strings.Contains(pl, name) {
			t.Fatal("missing segment", name)
		}
	}
	for _, m := range regexp.MustCompile(`#EXT-X-MAP:URI="([^"]+)"`).FindAllStringSubmatch(pl, -1) {
		if !bytes.Contains(get(m[1]), []byte("moov")) {
			t.Fatal("init")
		}
	}
	pieces := regexp.MustCompile(`(?m)^/[^\n]+/pieces/[^\n]+`).FindAllString(pl, -1)
	if len(pieces) < 3 {
		t.Fatal("no pieces")
	}
	for _, u := range pieces {
		if !bytes.Contains(get(u), []byte("mdat")) {
			t.Fatal("empty media")
		}
	}
	cam, err := s.Store.Camera(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	args := link.ExportArgs{CameraID: id, From: ms(start), To: ms(start.Add(14 * time.Second))}
	// A long job must now combine sources centrally, never dispatch a
	// recorder-only command that would silently omit onboard footage.
	// A fourth run 31 minutes earlier forces a second native long-export
	// chunk without generating half an hour of test footage.
	early := start.Add(-31*time.Minute)
	earlyName := early.Format("20060102-150405")+"-123456Z.mp4"
	data,err := os.ReadFile(filepath.Join(dir,names[0]))
	if err!=nil {t.Fatal(err)}
	if err:=os.WriteFile(filepath.Join(dir,earlyName),data,0600);err!=nil {t.Fatal(err)}
	earlyIndex,err:=playback.ReadIndex(bytes.NewReader(data),int64(len(data)))
	if err!=nil {t.Fatal(err)}
	earlySegment:=link.MobileSegment{Name:earlyName,StartNS:early.UnixNano(),Size:int64(len(data)),Digest:fmt.Sprintf("%x",sha256.Sum256(data)),DurationNS:int64(earlyIndex.Duration()),Fragments:earlyIndex.Fragments}
	earlySegment.ID=earlySegment.Identity(id)
	if err:=s.Store.RegisterMobileSegment(ctx,"device",id,earlySegment);err!=nil {t.Fatal(err)}
	code, job := v2Call(t,h,"POST","/api/v2/export-jobs",admin,jobBody(id,early,start.Add(14*time.Second),"download"))
	if code != 201 { t.Fatalf("mixed long job start: %d %v",code,job) }
	waitJobs(t,s)
	_,job = v2Call(t,h,"GET","/api/v2/export-jobs/"+job["taskId"].(string),admin,"")
	if job["state"]!="done" { t.Fatalf("mixed long job: %v",job) }
	dl:=do(t,h,"GET",job["downloadUrl"].(string),admin,"")
	if dl.Code!=200 || dl.Header().Get("X-Content-SHA256")=="" { t.Fatalf("long download: %d",dl.Code) }
	sum:=fmt.Sprintf("%x",sha256.Sum256(dl.Body.Bytes()))
	if dl.Header().Get("X-Content-SHA256")!=sum {t.Fatal("long download checksum mismatch")}
	longDecode:=exec.Command("ffmpeg","-v","error","-xerror","-i","pipe:0","-map","0:v:0","-f","framemd5","-")
	longDecode.Stdin=bytes.NewReader(dl.Body.Bytes())
	decoded,err:=longDecode.CombinedOutput()
	if err!=nil {t.Fatalf("long export decode: %s %v",decoded,err)}
	frames:=0
	for _,line:=range strings.Split(string(decoded),"\n") {
		if strings.TrimSpace(line)!="" && !strings.HasPrefix(line,"#") {frames++}
	}
	// Four 40-frame runs. Small boundary tolerance, never allow a whole
	// run to vanish. A mere decodable output is insufficient.
	if frames<156 || frames>164 {t.Fatalf("long export lost or repeated footage: %d frames",frames)}
	code,job=v2Call(t,h,"POST","/api/v2/export-jobs",admin,jobBody(id,early,start.Add(14*time.Second),"evidence"))
	if code!=201 {t.Fatalf("long evidence start: %d %v",code,job)}
	waitJobs(t,s)
	_,job=v2Call(t,h,"GET","/api/v2/export-jobs/"+job["taskId"].(string),admin,"")
	if job["state"]!="done" {t.Fatalf("long evidence job: %v",job)}
	if code,v:=v2Call(t,h,"POST","/api/v2/evidence/"+job["evidenceId"].(string)+"/verify",admin,"");code!=200 || v["ok"]!=true {t.Fatal(code,v)}
	clip, _, res, err := s.mobileCut(ctx, cam, args, false)
	if err != nil {
		t.Fatal(err)
	}
	verify := exec.Command("ffmpeg", "-v", "error", "-xerror", "-i", "pipe:0", "-f", "null", "-")
	verify.Stdin = clip
	b, err := verify.CombinedOutput()
	clip.Close()
	if err != nil || res.Size <= 0 {
		t.Fatalf("export %s %v", b, err)
	}
	snap := args
	snap.From += 6000
	snap.To = snap.From + 1
	_, jpg, _, err := s.mobileCut(ctx, cam, snap, true)
	if err != nil || !bytes.HasPrefix(jpg, []byte{0xff, 0xd8}) {
		t.Fatalf("snapshot %v", err)
	}
	code, ev := v2Call(t, h, "POST", "/api/v2/evidence", admin, evBody(id, start, start.Add(14*time.Second), ""))
	if code != 201 {
		t.Fatalf("cross-source evidence %d %v", code, ev)
	}
	if code, v := v2Call(t, h, "POST", "/api/v2/evidence/"+ev["id"].(string)+"/verify", admin, ""); code != 200 || v["ok"] != true {
		t.Fatal(code, v)
	}
	fileURL := token + "/recordings/" + id + "/" + middle.Name
	before := time.Now()
	if !bytes.Equal(get(fileURL), archive) {
		t.Fatal("archive hash mismatch")
	}
	t.Log("connected archive read", time.Since(before))
	s.ConnectRecorder("device", nil)
	if code,_:=v2Call(t,h,"POST","/api/v2/export-jobs",admin,jobBody(id,early,start.Add(14*time.Second),"download"));code==201 {t.Fatal("accepted incomplete long export with onboard offline")}
	before = time.Now()
	if !bytes.Equal(get(fileURL), archive) {
		t.Fatal("offline archive hash mismatch")
	}
	t.Log("offline archive read", time.Since(before))
	tl, err = s.recordedTimeline(ctx, id, from, to)
	if err != nil || len(tl.Spans) != 1 || len(tl.Pending) != 2 || tl.Pending[0].Location != "unavailable" {
		t.Fatal(tl, err)
	}
	if _, _, _, err := s.mobileCut(ctx, cam, args, false); err == nil {
		t.Fatal("silently exported unavailable range")
	}
	if got, err := s.Store.BookmarkByID(ctx, mark.ID); err != nil || got.AtMs != mark.AtMs || got.CameraID != id {
		t.Fatal("bookmark lost", err)
	}
	args.From += 5000
	args.To = args.From + 4000
	clip, _, _, err = s.mobileCut(ctx, cam, args, false)
	if err != nil {
		t.Fatal("archive-only export", err)
	}
	clip.Close()
	if strings.Contains(string(get(url)), names[0]) {
		t.Fatal("offline segment advertised")
	}
	slow := &stalledMobile{Recorder: dev}
	s.ConnectRecorder("device", slow)
	defer s.ConnectRecorder("device", nil)
	before = time.Now()
	if !bytes.Equal(get(fileURL), archive) {
		t.Fatal("stalled device affected archive")
	}
	t.Log("stalled device archive read", time.Since(before))
	clip, _, _, err = s.mobileCut(ctx, cam, args, false)
	if err != nil {
		t.Fatal(err)
	}
	clip.Close()
	if n := slow.reads.Load(); n != 0 {
		t.Fatalf("archive contacted stalled device %d times", n)
	}
}
