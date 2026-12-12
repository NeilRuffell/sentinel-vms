package playback

import (
	"testing"
	"time"
)

func TestExternalCaptureName(t *testing.T) {
	// Use historical DST dates so tzdata updates cannot change the expected
	// offset or remove a transition (Vancouver ended seasonal changes in 2026).
	pacific, err := time.LoadLocation("America/Vancouver")
	if err != nil {
		t.Fatal(err)
	}
	lordHowe, err := time.LoadLocation("Australia/Lord_Howe")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		loc  *time.Location
		want string
	}{
		{"20261211-123456-123456Z.mp4", nil, "20261211-123456-123456000Z.mp4"},
		{"20261211-123456.1Z.mp4", pacific, "20261211-123456-100000000Z.mp4"},
		{"20261211-123456-123456.mp4", time.UTC, "20261211-123456-123456000Z.mp4"},
		{"20251211-123456-123456.mp4", pacific, "20251211-203456-123456000Z.mp4"},
		{"20250711-123456-123456.mp4", pacific, "20250711-193456-123456000Z.mp4"},
		{"20261101-013000-1Z.mp4", pacific, "20261101-013000-100000000Z.mp4"},
		{"20251102-003000-1.mp4", pacific, "20251102-073000-100000000Z.mp4"},
		{"20251102-023000-1.mp4", pacific, "20251102-103000-100000000Z.mp4"},
		{"20251102-013000-1.mp4", pacific, ""},  // repeated hour
		{"20250309-023000-1.mp4", pacific, ""},  // skipped hour
		{"20250406-014500-1.mp4", lordHowe, ""}, // repeated half-hour
		{"20251005-021500-1.mp4", lordHowe, ""}, // skipped half-hour
		{"20261211-123456-123456.mp4", nil, ""}, // timezone unknown
		{"20261211-123456-1234567890.mp4", time.UTC, ""},
		{"20261211-123456-1234567890Z.mp4", nil, ""},
		{"20260230-123456-1Z.mp4", nil, ""},
		{"19691231-235959-1Z.mp4", nil, ""},
		{"25000101-000000-1Z.mp4", nil, ""},
		{"../20261211-123456-1Z.mp4", nil, ""},
		{"clip.mp4", nil, ""},
		{"2026-12-12_01-54-10-703177_Z.mp4", nil, "20261212-015410-703177000Z.mp4"},
		{"2026-07-12_01-54-10-703177_+0100.mp4", pacific, "20260712-005410-703177000Z.mp4"},
		{"2026-12-12_01-54-10-703177_-08:00.mp4", nil, "20261212-095410-703177000Z.mp4"},
		{"2026-11-01_01-30-00-1_-0700.mp4", pacific, "20261101-083000-100000000Z.mp4"},
		{"2026-11-01_01-30-00-1_-0800.mp4", pacific, "20261101-093000-100000000Z.mp4"},
		{"2026-12-12_00-30-00-1_+0530.mp4", nil, "20261211-190000-100000000Z.mp4"},
		{"2026-12-12_01-54-10-703177_+2460.mp4", nil, ""},
		{"2026-12-12_01-54-10-703177_-0000.mp4", nil, ""},
		{"2026-02-30_01-54-10-703177_Z.mp4", nil, ""},
		{"2026-12-12_01-54-10-7031770001_Z.mp4", nil, ""},
		{"2026-12-12_01-54-10-703177.mp4", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, capture, err := ExternalCaptureName(tc.name, tc.loc)
			if tc.want == "" {
				if err == nil {
					t.Fatalf("unexpected acceptance: %s", got)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("got %q, %v; want %q", got, err, tc.want)
			}
			roundtrip, ok := ParseName(got, time.UTC)
			if !ok || !roundtrip.Equal(capture) || capture.Location() != time.UTC {
				t.Fatalf("canonical name does not round-trip: %s %s", got, capture)
			}
		})
	}
}
