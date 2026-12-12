package recorder

import (
	"bytes"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"sentinel-linux/internal/playback"
	"sentinel-linux/internal/videogw"
)

func TestMobileUTCPlayback(t *testing.T) {
	r := New(t.TempDir(), nil, nil, "test", "")
	cam := "6F1C2D3E-4A5B-4C6D-8E9F-0A1B2C3D4E5F"
	dir := filepath.Join(r.RecordingsRoot(), cam)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	r.library().Loc = loc
	start := time.Date(2025, 11, 2, 5, 30, 0, 123456000, time.UTC)
	const name = "20251102-053000-123456Z.mp4"
	for _, n := range []string{name, "20251102-053000.123456Z.mp4"} {
		got, ok := playback.ParseName(n, loc)
		if !ok || !got.Equal(start) || !videogw.ValidSegmentName(n) {
			t.Fatal(n, got)
		}
	}
	for _, n := range []string{"../" + name, "20251102-053000-1234567890Z.mp4", "20251102-053000.123456.mp4"} {
		if _, ok := playback.ParseName(n, loc); ok || videogw.ValidSegmentName(n) {
			t.Fatal(n)
		}
	}
	f := filepath.Join(dir, name)
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("requires FFmpeg")
	}
	if out, err := exec.Command("ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=size=160x90:rate=10", "-t", "4", "-c:v", "libx264", "-bf", "0", "-g", "10", "-movflags", "+frag_keyframe+empty_moov+default_base_moof", f).CombinedOutput(); err != nil {
		t.Fatalf("%s %v", out, err)
	}
	old := start.Add(-24 * time.Hour)
	if err := os.Chtimes(f, old, old); err != nil {
		t.Fatal(err)
	}
	if n := deleteOlder(dir, time.Now()); n != 0 {
		t.Fatal("unverified footage removed")
	}
	segs, err := r.listSegments(cam)
	if err != nil || len(segs) != 1 || segs[0].Start != start.Unix() || segs[0].End != start.Unix()+4 {
		t.Fatal(segs, err)
	}
	h := r.videoHandler()
	get := func(path string) []byte {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 200 {
			t.Fatalf("%s %d", path, w.Code)
		}
		return w.Body.Bytes()
	}
	pl := get(fmt.Sprintf("/api/v1/cameras/%s/playback.m3u8?from=%d&to=%d", cam, start.UnixMilli(), start.Add(5*time.Second).UnixMilli()))
	piece := regexp.MustCompile(`(?m)^/api/v1/cameras/\S+/pieces/\S+$`).Find(pl)
	if len(piece) == 0 || !bytes.Contains(get(string(piece)), []byte("mdat")) {
		t.Fatalf("missing playable piece %s", pl)
	}
	original, err := os.ReadFile(f)
	if err != nil || !bytes.Equal(get("/recordings/"+cam+"/"+name), original) {
		t.Fatal("recording mismatch")
	}
}
