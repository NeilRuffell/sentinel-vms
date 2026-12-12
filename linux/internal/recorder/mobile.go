package recorder

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"sentinel-linux/internal/link"
	"sentinel-linux/internal/playback"
)

// NotifyClosed is invoked by MediaMTX's segment completion hook. Only a
// basename crosses the private local socket. The recorder chooses the root.
func NotifyClosed() error {
	name := filepath.Base(os.Getenv("MTX_SEGMENT_PATH"))
	conn, err := net.DialTimeout("unixgram", os.Getenv("SENTINEL_CLOSE_SOCKET"), time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	conn.SetWriteDeadline(time.Now().Add(time.Second))
	_, err = io.WriteString(conn, os.Getenv("MTX_PATH")+"/"+name)
	return err
}

func (r *Recorder) ListenForSegments(ctx context.Context) error {
	dir, err := os.MkdirTemp("", "sentinel-close-")
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "notify")
	conn, err := net.ListenPacket("unixgram", path)
	if err != nil {
		os.Remove(dir)
		return err
	}
	r.Media.CloseSocket = path
	r.background(func() {
		defer os.Remove(dir)
		defer os.Remove(path)
		defer conn.Close()
		stop := context.AfterFunc(ctx, func() { conn.Close() })
		defer stop()
		buf := make([]byte, 256)
		for ctx.Err() == nil {
			n, _, err := conn.ReadFrom(buf)
			if err != nil {
				return
			}
			camera, name, ok := strings.Cut(string(buf[:n]), "/")
			if !ok || n == len(buf) {
				continue
			}
			if err := r.queueSegment(ctx, camera, name); err != nil {
				slog.Warn("mobile recording registration failed", "err", err)
			}
		}
	})
	return nil
}

func (r *Recorder) queueSegment(ctx context.Context, camera, name string) error {
	c, ok := r.camera(camera)
	start, valid := playback.ParseName(name, time.UTC)
	if !ok || !c.Onboard || !cameraIDPattern.MatchString(camera) || !valid || !strings.HasSuffix(name, "Z.mp4") {
		return errors.New("invalid onboard segment")
	}
	root, err := os.OpenRoot(r.recordingsRoot())
	if err != nil {
		return err
	}
	defer root.Close()
	rel := filepath.Join(camera, name)
	info, err := root.Lstat(rel)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 32<<30 {
		return errors.New("invalid onboard file")
	}
	f, err := root.Open(rel)
	if err != nil {
		return err
	}
	defer f.Close()
	ix, err := playback.ReadIndex(f, info.Size())
	if err != nil || !ix.Complete(info.Size()) || ix.Duration() <= 0 || ix.Duration() > 24*time.Hour {
		return errors.New("incomplete onboard file")
	}
	hash := sha256.New()
	if _, err := io.CopyN(hash, f, info.Size()); err != nil {
		return err
	}
	after, err := f.Stat()
	if err != nil || !os.SameFile(info, after) || after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
		return errors.New("onboard file changed")
	}
	m := link.MobileSegment{Name: name, Fragments: ix.Fragments, StartNS: start.UnixNano(), DurationNS: int64(ix.Duration()), Size: info.Size(), Digest: hex.EncodeToString(hash.Sum(nil))}
	m.ID = m.Identity(camera)
	msg := link.Event{Type: link.EventMobileSegment, ID: "mobile:" + m.ID, Mobile: &m, ServerID: r.ServerID, CameraID: camera, Time: time.Now().UnixMilli()}
	if !playback.ValidInventoryIndex(m.Fragments, m.Size, ix.Duration()) {
		return errors.New("invalid completed recording")
	}
	body, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	tx, err := r.store.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT INTO onboard_files(id,camera,name,size,digest) VALUES(?,?,?,?,?) ON CONFLICT(id) DO NOTHING`, m.ID, camera, name, m.Size, m.Digest)
	if err != nil {
		return errors.New("onboard identity conflict")
	}
	if count, _ := res.RowsAffected(); count == 0 {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO outbox(id,created_at,body) VALUES(?,?,?)`, msg.ID, time.Now().Unix(), string(body)); err != nil {
		return fmt.Errorf("queue recording: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	r.deliver(msg)
	return nil
}
