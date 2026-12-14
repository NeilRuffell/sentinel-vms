package link

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"testing"
	"time"

	"sentinel-linux/internal/playback"
)

func TestMobileSegmentSharedValidation(t *testing.T) {
	const camera = "80F1123D-BEF9-48E7-B096-A82A9E3E7E65"
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	start := now.Add(-time.Hour)
	data := playback.SynthSegment(400, 1)
	ix, err := playback.ReadIndex(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	m := MobileSegment{
		Name: start.Format("20060102-150405") + "-000000Z.mp4",
		StartNS: start.UnixNano(),
		DurationNS: int64(ix.Duration()),
		Size: int64(len(data)),
		Digest: fmt.Sprintf("%x", sha256.Sum256(data)),
		Fragments: ix.Fragments,
	}
	m.ID = m.Identity(camera)
	if err := m.Validate(camera, now); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		edit func(*MobileSegment)
	}{
		{"wrong identity", func(m *MobileSegment) { m.ID = "bad" }},
		{"wrong timestamp", func(m *MobileSegment) { m.StartNS++ }},
		{"invalid filename", func(m *MobileSegment) { m.Name = "../file.mp4" }},
		{"invalid digest", func(m *MobileSegment) { m.Digest = "bad"; m.ID = m.Identity(camera) }},
		{"empty file", func(m *MobileSegment) { m.Size = 0 }},
		{"empty index", func(m *MobileSegment) { m.Fragments = nil }},
		{"zero duration", func(m *MobileSegment) { m.DurationNS = 0 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := m
			tc.edit(&bad)
			if err := bad.Validate(camera, now); err == nil {
				t.Fatal("invalid segment accepted")
			}
		})
	}
	if err := m.Validate("another-camera", now); err == nil {
		t.Fatal("foreign identity accepted")
	}
}
