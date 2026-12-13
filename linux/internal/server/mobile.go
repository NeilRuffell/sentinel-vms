package server

import (
	"context"
	"regexp"
	"strings"

	"sentinel-linux/internal/link"
	"sentinel-linux/internal/store"
)

// A passive onboard agent has no managed media engine. Its Ready bit only
// records recent successful on-demand live reads, so using that bit as the
// client admission gate prevents the first request (and every idle restart).
// Require a reported camera assignment; callers must check connectivity first.
func passiveMobileConnected(c *store.Camera, rs link.ServerStatus) bool {
	_, assigned := rs.Cameras[c.ID]
	return c.Mobile != nil && rs.Capabilities.Onboard && !rs.Media.Running && assigned
}

func passiveMobileMessage(ready bool) string {
	if ready {
		return "Online"
	}
	return "Connected; live on demand"
}

var networkUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func (s *Server) mobilePolicy(ctx context.Context, in *store.CameraInput, m *store.MobileSettings, cur *store.Camera) error {
	if cur != nil {
		if cur.Mobile == nil && m != nil {
			return inputError{"camera kind cannot change"}
		}
		if cur.Mobile != nil && in.RecorderID != cur.RecorderID {
			return inputError{"cannot move an onboard camera"}
		}
		if m == nil {
			m = cur.Mobile
		}
	}
	if m == nil {
		if cur == nil || cur.RecorderID != in.RecorderID {
			if st, _ := s.statusOf(in.RecorderID); st.Capabilities.Onboard {
				return inputError{"onboard devices only accept mobile cameras"}
			}
		}
		return nil
	}
	if cur == nil {
		st, online := s.statusOf(in.RecorderID)
		if !online || !st.Capabilities.Onboard || in.RecorderID == store.LocalRecorderID {
			return inputError{"connect an enrolled onboard recorder first"}
		}
		cams, err := s.Store.Cameras(ctx)
		if err != nil {
			return err
		}
		for _, cam := range cams {
			if cam.RecorderID == in.RecorderID {
				return inputError{"onboard recorder already assigned"}
			}
		}
	}
	if m.PersistentMetadata == nil {
		v := true
		m.PersistentMetadata = &v
	}
	if m.Retention == "" {
		m.Retention = "keep"
	}
	switch m.Retention {
	case "keep", "delete":
		if m.DelayHours != 0 {
			return inputError{"delay requires delayed retention"}
		}
	case "delay":
		if m.DelayHours < 1 || m.DelayHours > 87600 {
			return inputError{"invalid retention delay"}
		}
	default:
		return inputError{"invalid onboard retention"}
	}
	if m.AutomaticArchive && (m.ArchiveRecorderID == "" || len(m.ApprovedNetworks) == 0) {
		return inputError{"select an archive recorder and approved networks"}
	}
	if m.ArchiveRecorderID != "" {
		if m.ArchiveRecorderID == in.RecorderID {
			return inputError{"archive must be a different recorder"}
		}
		if err := s.v2RecorderChoice(ctx, m.ArchiveRecorderID); err != nil {
			return err
		}
		if st, _ := s.statusOf(m.ArchiveRecorderID); st.Capabilities.Onboard {
			return inputError{"cannot archive to an onboard device"}
		}
	}
	if len(m.ApprovedNetworks) > 32 {
		return inputError{"too many approved networks"}
	}
	seen := map[string]bool{}
	for i, n := range m.ApprovedNetworks {
		n = strings.ToLower(n)
		if !networkUUID.MatchString(n) || seen[n] {
			return inputError{"use distinct NetworkManager connection UUIDs"}
		}
		seen[n] = true
		m.ApprovedNetworks[i] = n
	}
	mode := link.RecordContinuous
	in.Mobile = m
	in.Recording = true
	in.RecordingMode = &mode
	return nil
}
