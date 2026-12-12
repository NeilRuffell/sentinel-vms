package recorder

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"
)

func TestPassivePaths(t *testing.T) {
	root := t.TempDir()
	data, source := filepath.Join(root, "data"), filepath.Join(root, "source")
	for _, p := range []string{data, source, filepath.Join(source, "child"), filepath.Join(data, "child")} {
		if err := os.Mkdir(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(source, alias); err != nil {
		t.Fatal(err)
	}
	public := filepath.Join(root, "public")
	if err := os.Mkdir(public, 0755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, data, source string
		ok                 bool
	}{
		{"separate", data, source, true},
		{"same", data, data, false},
		{"state within source", filepath.Join(source, "child"), source, false},
		{"source within state", data, filepath.Join(data, "child"), false},
		{"symlink overlap", alias, source, false},
		{"relative source", data, "source", false},
		{"missing source", data, filepath.Join(root, "missing"), false},
		{"public state", public, source, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := ValidatePassivePaths(tc.data, tc.source)
			if (err == nil) != tc.ok {
				t.Fatalf("unexpected path decision: %v", err)
			}
		})
	}
}

func TestPassiveDigest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "segment.mp4")
	b := []byte("unchanged original bytes")
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Seek(3, 0); err != nil {
		t.Fatal(err)
	}
	got, err := passiveDigest(context.Background(), f, int64(len(b)))
	if err != nil || got != fmt.Sprintf("%x", sha256.Sum256(b)) {
		t.Fatalf("digest %s: %v", got, err)
	}
	if off, err := f.Seek(0, 1); err != nil || off != 3 {
		t.Fatalf("changed descriptor offset: %d, %v", off, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := passiveDigest(ctx, f, int64(len(b))); err == nil {
		t.Fatal("canceled digest succeeded")
	}
	if _, err := passiveDigest(context.Background(), f, int64(len(b)+1)); err == nil {
		t.Fatal("truncated digest succeeded")
	}
}

func TestPassiveMarkerEvents(t *testing.T) {
	const name = "2026-12-12_01-54-10-703177_Z.mp4"
	event := func(mask uint32, name string) []byte {
		n := (len(name) + 1 + 3) &^ 3
		b := make([]byte, syscall.SizeofInotifyEvent+n)
		binary.NativeEndian.PutUint32(b[4:8], mask)
		binary.NativeEndian.PutUint32(b[12:16], uint32(n))
		copy(b[syscall.SizeofInotifyEvent:], name)
		return b
	}
	for _, tc := range []struct {
		name    string
		data    []byte
		want    []string
		recover bool
		invalid bool
	}{
		{"close marker", event(syscall.IN_CLOSE_WRITE, name+".complete"), []string{name}, false, false},
		{"rename marker", event(syscall.IN_MOVED_TO, name+".complete"), []string{name}, false, false},
		{"touch existing marker", event(syscall.IN_ATTRIB, name+".complete"), []string{name}, false, false},
		{"video close without marker", event(syscall.IN_CLOSE_WRITE, name), nil, false, false},
		{"marker creation alone", event(syscall.IN_CREATE, name+".complete"), nil, false, false},
		{"directory marker", event(syscall.IN_CLOSE_WRITE|syscall.IN_ISDIR, name+".complete"), nil, false, false},
		{"traversal", event(syscall.IN_CLOSE_WRITE, "../"+name+".complete"), nil, false, false},
		{"overflow", event(syscall.IN_Q_OVERFLOW, ""), nil, true, false},
		{"unmount", event(syscall.IN_UNMOUNT, ""), nil, true, true},
		{"truncated header", []byte{0, 0, 0}, nil, true, false},
		{"truncated payload", event(syscall.IN_CLOSE_WRITE, name+".complete")[:17], nil, true, false},
		{"multiple", append(event(syscall.IN_CLOSE_WRITE, name), event(syscall.IN_CLOSE_WRITE, name+".complete")...), []string{name}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, recoverScan, invalid := passiveMarkerEvents(tc.data)
			if !reflect.DeepEqual(got, tc.want) || recoverScan != tc.recover || invalid != tc.invalid {
				t.Fatalf("unexpected events: %v %t %t", got, recoverScan, invalid)
			}
		})
	}
}
