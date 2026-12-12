package playback

import (
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestExternalCompletedRecording(t *testing.T) {
	const name = "2026-12-12_01-54-10-703177_Z.mp4"
	for _, mode := range []string{"valid", "no marker", "empty", "stale marker", "symlink video", "symlink marker", "fifo video", "directory marker", "traversal", "changed", "removed", "replaced", "marker removed"} {
		t.Run(mode, func(t *testing.T) {
			base := t.TempDir()
			video, marker := filepath.Join(base, name), filepath.Join(base, name+".complete")
			write := func(path, data string) {
				t.Helper()
				if err := os.WriteFile(path, []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			remove := func(path string) {
				t.Helper()
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			}
			write(video, "test footage")
			write(marker, "")
			now := time.Now()
			if err := os.Chtimes(video, now.Add(-time.Minute), now.Add(-time.Minute)); err != nil {
				t.Fatal(err)
			}
			arg := name
			switch mode {
			case "no marker":
				remove(marker)
			case "empty":
				write(video, "")
			case "stale marker":
				if err := os.Chtimes(marker, now.Add(-time.Hour), now.Add(-time.Hour)); err != nil {
					t.Fatal(err)
				}
			case "symlink video", "symlink marker":
				path := video
				if mode == "symlink marker" {
					path = marker
				}
				target := filepath.Join(t.TempDir(), "outside")
				write(target, "outside")
				remove(path)
				if err := os.Symlink(target, path); err != nil {
					t.Fatal(err)
				}
			case "fifo video":
				remove(video)
				if err := syscall.Mkfifo(video, 0600); err != nil {
					t.Fatal(err)
				}
			case "directory marker":
				remove(marker)
				if err := os.Mkdir(marker, 0700); err != nil {
					t.Fatal(err)
				}
			case "traversal":
				arg = "../" + name
			}
			dir, err := os.Open(base)
			if err != nil {
				t.Fatal(err)
			}
			defer dir.Close()
			r, err := OpenExternalRecording(dir, arg, nil)
			switch mode {
			case "valid", "changed", "removed", "replaced", "marker removed":
				if err != nil {
					t.Fatal(err)
				}
			default:
				if err == nil {
					r.File.Close()
					t.Fatal("unexpected access")
				}
				return
			}
			defer r.File.Close()
			if r.CanonicalName != "20261212-015410-703177000Z.mp4" || r.SourceName != name {
				t.Fatal("incorrect external mapping")
			}
			b, err := io.ReadAll(r.File)
			if err != nil || string(b) != "test footage" {
				t.Fatalf("read %q: %v", b, err)
			}
			switch mode {
			case "changed":
				write(video, "changed contents")
			case "removed":
				remove(video)
			case "replaced":
				remove(video)
				write(video, "test footage")
			case "marker removed":
				remove(marker)
			}
			if err := r.Recheck(dir); (err == nil) != (mode == "valid") {
				t.Fatalf("unexpected recheck: %v", err)
			}
			if mode == "valid" {
				entries, err := os.ReadDir(base)
				if err != nil || len(entries) != 2 {
					t.Fatalf("unexpected source tree modification: %v, %v", entries, err)
				}
				if got, err := os.ReadFile(video); err != nil || string(got) != "test footage" {
					t.Fatalf("original changed: %q, %v", got, err)
				}
			}
		})
	}
}
