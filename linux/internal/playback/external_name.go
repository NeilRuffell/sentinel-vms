package playback

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// MediaMTX recordPath: %Y-%m-%d_%H-%M-%S-%f_%z.
var externalOffsetName = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}_\d{2}-\d{2}-\d{2})-(\d{1,9})_(Z|[+-]\d{2}:?\d{2})\.mp4package playback

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

)

// ExternalCaptureName translates a supported external MediaMTX basename to
// the existing mobile protocol's UTC name without changing the source file.
// A local-time filename needs an explicitly configured capture timezone;
// neither the agent timezone nor mtime is a valid substitute. Ambiguous and
// nonexistent local wall times are refused rather than silently shifted.
func ExternalCaptureName(name string, loc *time.Location) (string, time.Time, error) {
	if m := externalOffsetName.FindStringSubmatch(name); m != nil {
		zone := strings.ReplaceAll(m[3], ":", "")
		if zone != "Z" {
			hours, _ := strconv.Atoi(zone[1:3])
			minutes, _ := strconv.Atoi(zone[3:5])
			if hours > 23 || minutes > 59 || zone == "-0000" {
				return "", time.Time{}, errors.New("invalid or unknown capture offset")
			}
		}
		t, err := time.Parse("2006-01-02_15-04-05.999999999Z0700", m[1]+"."+m[2]+zone)
		if err != nil {
			return "", time.Time{}, err
		}
		return canonicalExternalCapture(t)
	}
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
	return canonicalExternalCapture(t)
}

func canonicalExternalCapture(t time.Time) (string, time.Time, error) {
	t = t.UTC()
	// The existing protocol stores nanosecond Unix timestamps in int64.
	if ns := t.UnixNano(); ns <= 0 || !time.Unix(0, ns).Equal(t) {
		return "", time.Time{}, errors.New("external recording timestamp outside protocol range")
	}
	return fmt.Sprintf("%s-%09dZ.mp4", t.Format("20060102-150405"), t.Nanosecond()), t, nil
}
