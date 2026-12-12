package playback

import (
	"errors"
	"fmt"
	"time"
)

// ExternalCaptureName translates a supported external MediaMTX basename to
// the existing mobile protocol's UTC name without changing the source file.
// A local-time filename needs an explicitly configured capture timezone;
// neither the agent timezone nor mtime is a valid substitute. Ambiguous and
// nonexistent local wall times are refused rather than silently shifted.
func ExternalCaptureName(name string, loc *time.Location) (string, time.Time, error) {
	m := namePattern.FindStringSubmatch(name)
	if m == nil || len(m[2]) > 9 || (m[3] == "" && loc == nil) {
		return "", time.Time{}, errors.New("unsupported external recording timestamp")
	}
	t, ok := ParseName(name, loc)
	if !ok {
		return "", time.Time{}, errors.New("invalid external recording timestamp")
	}
	if m[3] == "" {
		const wall = "20060102-150405"
		if t.In(loc).Format(wall) != m[1] {
			return "", time.Time{}, errors.New("nonexistent local recording timestamp")
		}
		// Compare with the offsets on either side of the containing zone
		// interval. A repeated wall time has another valid UTC instant.
		_, offset := t.Zone()
		start, end := t.ZoneBounds()
		for _, boundary := range []time.Time{start, end} {
			if boundary.IsZero() {
				continue
			}
			if boundary.Equal(start) {
				boundary = boundary.Add(-time.Nanosecond)
			}
			_, other := boundary.In(loc).Zone()
			if other != offset && t.Add(time.Duration(offset-other)*time.Second).In(loc).Format(wall) == m[1] {
				return "", time.Time{}, errors.New("ambiguous local recording timestamp")
			}
		}
	}
	t = t.UTC()
	// The existing protocol stores nanosecond Unix timestamps in int64.
	if ns := t.UnixNano(); ns <= 0 || !time.Unix(0, ns).Equal(t) {
		return "", time.Time{}, errors.New("external recording timestamp outside protocol range")
	}
	return fmt.Sprintf("%s-%09dZ.mp4", t.Format("20060102-150405"), t.Nanosecond()), t, nil
}
