package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"sentinel-linux/internal/link"
)

func (l *Listener) mobilePart(w http.ResponseWriter, r *http.Request) {
	rs, ok := l.identify(w, r)
	if !ok {
		return
	}
	offset, err := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
	if err != nil || r.ContentLength < 0 || r.ContentLength > link.MobileChunk {
		writeError(w, 400, "invalid part")
		return
	}
	if !l.mobileMu.TryLock() {
		writeError(w, 429, "archive busy")
		return
	}
	defer l.mobileMu.Unlock()
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(30 * time.Second))
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, link.MobileChunk))
	if err != nil || int64(len(body)) != r.ContentLength {
		writeError(w, 400, "incomplete part")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	progress, err := l.Server.ArchiveMobile(ctx, rs.ID, r.PathValue("camera"), r.PathValue("id"), offset, body)
	if err != nil {
		writeError(w, 409, "archive unavailable")
		return
	}
	writeJSON(w, 200, progress)
}

// UploadMobile uses a fresh pinned mTLS connection on the approved interface.
// Redirects, proxies and connection reuse could change the actual route.
func (c *Client) UploadMobile(ctx context.Context, camera, id string, offset int64, data []byte, approved []string) (link.ArchiveProgress, error) {
	var out link.ArchiveProgress
	if c.current() == nil {
		return out, errNotConnected
	}
	req, err := http.NewRequestWithContext(ctx, "PUT", c.ID.Management+"/link/v1/mobile/"+camera+"/"+id+"?offset="+strconv.FormatInt(offset, 10), bytes.NewReader(data))
	if err != nil || req.URL.Scheme != "https" {
		return out, errors.New("invalid management address")
	}
	c.idMu.Lock()
	tlsCfg := c.ID.tlsConfig()
	c.idMu.Unlock()
	transport := &http.Transport{TLSClientConfig: tlsCfg, DisableKeepAlives: true, DialContext: approvedDial(ctx, approved)}
	defer transport.CloseIdleConnections()
	resp, err := transport.RoundTrip(req)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return out, errors.New("archive refused")
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&out)
	return out, err
}

// Onboard media must use a site-configured HTTPS origin. An isolated
// loopback site may also use the default local recording HTTP listener.
func onboardVideoOrigin(advertised, configured, peer string) string {
	host, _, err := net.SplitHostPort(peer)
	if u, e := url.Parse(advertised); err == nil && e == nil && net.ParseIP(host).IsLoopback() && net.ParseIP(u.Hostname()).IsLoopback() && u.Scheme == "http" && u.User == nil && u.RawQuery == "" && u.Path == "" && u.Fragment == "" && u.Port() != "" {
		return u.String()
	}
	if u, e := url.Parse(configured); e == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.RawQuery == "" && u.Fragment == "" {
		return configured
	}
	return ""
}

func (c *Conn) onboardEventAllowed(ctx context.Context, e link.Event) bool {
	st := c.l.Server.Store
	rs, err := st.RecordingServer(ctx, c.id)
	if err != nil || rs.Revoked() {
		return false
	}
	if e.CameraID == "" {
		return e.Type == link.EventAudit || e.Type == link.EventStorageLow || e.Type == link.EventStorageRecovered
	}
	cam, err := st.Camera(ctx, e.CameraID)
	if err != nil || cam.RecorderID != c.id || cam.Mobile == nil {
		return false
	}
	if e.Type == link.EventThumbnail && e.Thumbnail != nil {
		ev, err := st.Event(ctx, e.Thumbnail.EventID)
		return err == nil && ev.CameraID == e.CameraID
	}
	return true
}
