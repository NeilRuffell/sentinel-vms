package link

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"sentinel-linux/internal/playback"
)

const EventArchiveExpired = "mobile.archive.expired"
const EventMobileRemoved = "mobile.removed"
const EventMobileSegment = "mobile.segment"

// MobileSegment describes an immutable closed file. No paths cross the link.
// The device derives the ID before enqueueing. Upload time, location and
// recorder clock at reconciliation do not enter the identity.
type MobileSegment struct {
	Name       string              `json:"name"`
	Fragments  []playback.Fragment `json:"fragments"`
	ID         string              `json:"id"`
	StartNS    int64               `json:"startNs"`
	DurationNS int64               `json:"durationNs"`
	Size       int64               `json:"size"`
	Digest     string              `json:"sha256"`
	Low        bool                `json:"low"`
}

func (m MobileSegment) Identity(camera string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("mobile/v1/%s/%d/%t/%s", camera, m.StartNS, m.Low, m.Digest))))
}

const CmdMobileArchive = "mobile.archive"
const MobileChunk = 1 << 20

type ArchivePart struct {
	Camera  string
	Segment MobileSegment
	Offset  int64
	Data    []byte
}

// Bind each offset and commit to the management policy. A device using
// an older offline snapshot must stop before sending data or deleting.
func (p MobileSettings) Fingerprint() string {
	b, _ := json.Marshal(p)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

type ArchiveProgress struct {
	Policy    string
	Offset    int64
	Committed string
	Digest    string
}

// MobileSettings is absent for ordinary network and phone cameras.
// RecorderID remains the device identity. ApprovedNetworks contains
// NetworkManager connection UUIDs only, never credentials.
type MobileSettings struct {
	AutomaticArchive   bool     `json:"automaticArchive"`
	ArchiveRecorderID  string   `json:"archiveRecorderId,omitempty"`
	ApprovedNetworks   []string `json:"approvedNetworks,omitempty"`
	Retention          string   `json:"retention"`
	DelayHours         int      `json:"delayHours"`
	PersistentMetadata *bool    `json:"persistentMetadata"`
}

// ArchiveHealth contains no filenames, hostnames or network identifiers.
type ArchiveHealth struct {
	Backlog    int   `json:"backlog"`
	LastCommit int64 `json:"lastCommit"`
	Paused     bool  `json:"paused"`
}

const EventMobileInventory = "mobile.inventory"

// Inventory entries describe only positively checked identities. Missing
// files remain known and never count as verified retention deletions.
type MobileInventory struct {
	Revision int64           `json:"revision"`
	Entries  map[string]bool `json:"entries"`
}
