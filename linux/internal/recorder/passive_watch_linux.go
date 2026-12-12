package recorder

import (
	"context"
	"errors"
	"syscall"
	"time"
)

// The existing touch hook is the primary notification. The watcher never
// opens the source for writing and never changes MediaMTX's configuration.
func (a *PassiveAgent) watchMarkers(ctx context.Context) {
	for ctx.Err() == nil {
		a.watchMarkerSession(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

func (a *PassiveAgent) watchMarkerSession(ctx context.Context) {
	fd, err := syscall.InotifyInit1(syscall.IN_NONBLOCK | syscall.IN_CLOEXEC)
	if err != nil {
		return
	}
	defer syscall.Close(fd)
	_, err = syscall.InotifyAddWatch(fd, a.source, syscall.IN_CLOSE_WRITE|syscall.IN_MOVED_TO|syscall.IN_ATTRIB|syscall.IN_DELETE_SELF|syscall.IN_MOVE_SELF|syscall.IN_ONLYDIR|syscall.IN_DONT_FOLLOW)
	if err != nil {
		return
	}
	// Recover markers written before the watch was established.
	a.ReconcileMobile(ctx)
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	buf := make([]byte, 64<<10)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		for ctx.Err() == nil {
			n, err := syscall.Read(fd, buf)
			if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EWOULDBLOCK) {
				break
			}
			if errors.Is(err, syscall.EINTR) {
				continue
			}
			if err != nil || n <= 0 {
				return
			}
			names, recoverScan, invalid := passiveMarkerEvents(buf[:n])
			if invalid {
				return
			}
			if recoverScan {
				a.ReconcileMobile(ctx)
			}
			for _, name := range names {
				a.registerMarker(ctx, name)
			}
		}
	}
}

func (a *PassiveAgent) registerMarker(ctx context.Context, name string) {
	if !a.scanMu.TryLock() {
		return // periodic recovery covers concurrent scans
	}
	defer a.scanMu.Unlock()
	cam, ok := a.camera()
	if !ok {
		return
	}
	dir, err := a.openSource()
	if err != nil {
		return
	}
	defer dir.Close()
	if _, err := a.register(ctx, cam.ID, dir, name); err == nil {
		a.Replay(ctx)
	}
}
