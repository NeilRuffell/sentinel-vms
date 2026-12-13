package recorder

// Live viewing is strictly request driven, through the existing video-token
// gateway. No MediaMTX supervisor, polling or remote URL configuration.
import (
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"sentinel-linux/internal/link"
	"sentinel-linux/internal/videogw"
)

type passiveLive struct {
	base *url.URL
	client *http.Client
	slots chan struct{}
	lastOK atomic.Int64
}

var passiveStreamPath = regexp.MustCompile(`^/[A-Za-z0-9_-]+(?:/[A-Za-z0-9_-]+)*$`)
var passiveURI = regexp.MustCompile(`URI="([^"]+)"`)

// ConfigureLiveHLS must be called before starting the agent. An empty
// argument disables live viewing. Only an explicit local MediaMTX path
// is accepted; management snapshots cannot alter this setting.
func (a *PassiveAgent) ConfigureLiveHLS(raw string) error {
	l,err:=newPassiveLive(raw)
	if err!=nil {return err}
	a.live=l
	return nil
}

func newPassiveLive(raw string)(*passiveLive,error) {
	if raw=="" {return nil,nil}
	u,err:=url.Parse(raw)
	if err!=nil || u.Scheme!="http" || !net.ParseIP(u.Hostname()).IsLoopback() ||
		u.User!=nil || u.RawQuery!="" || u.ForceQuery || u.Fragment!="" ||
		u.RawPath!="" || !passiveStreamPath.MatchString(u.Path) {
		return nil,errors.New("live origin must be an HTTP loopback IP, explicit port and stream path")
	}
	port,err:=strconv.Atoi(u.Port())
	if err!=nil || port<1 || port>65535 {return nil,errors.New("live origin requires a valid port")}
	return &passiveLive{base:u,slots:make(chan struct{},4),client:&http.Client{
		Timeout:20*time.Second,
		Transport:&http.Transport{Proxy:nil,DialContext:(&net.Dialer{Timeout:3*time.Second}).DialContext,
			MaxIdleConnsPerHost:4,IdleConnTimeout:30*time.Second,DisableKeepAlives:false},
		CheckRedirect:func(*http.Request,[]*http.Request)error{return http.ErrUseLastResponse},
	}},nil
}

func (a *PassiveAgent) passiveLiveStatus() link.CameraStatus {
	if a.live==nil {return link.CameraStatus{}}
	last:=a.live.lastOK.Load()
	return link.CameraStatus{Ready:last!=0 && time.Since(time.Unix(0,last))<45*time.Second}
}

// Reject unexpected playlist destinations rather than expose a local URL,
// send a browser outside the authenticated path, or follow an upstream
// redirect. MediaMTX emits relative filenames with optional session queries.
func passivePlaylistSafe(body string) bool {
	if !strings.HasPrefix(body,"#EXTM3U") {return false}
	valid:=func(s string)bool{
		u,err:=url.Parse(s)
		return err==nil && u.Scheme=="" && u.Host=="" && u.User==nil &&
			u.Fragment=="" && u.RawPath=="" && hlsFilePattern.MatchString(u.Path)
	}
	for _,raw:=range strings.Split(body,"\n"){
		line:=strings.TrimSpace(raw)
		if line=="" {continue}
		if !strings.HasPrefix(line,"#"){
			if !valid(line){return false}
			continue
		}
		for _,m:=range passiveURI.FindAllStringSubmatch(line,-1){
			if !valid(m[1]) {return false}
		}
		// An unquoted/malformed URI attribute is not emitted by MediaMTX.
		if strings.Contains(passiveURI.ReplaceAllString(line,""),"URI="){return false}
	}
	return true
}

func (a *PassiveAgent) servePassiveLive(w http.ResponseWriter,r *http.Request) {
	id,file:=r.PathValue("id"),r.PathValue("file")
	c,ok:=a.camera()
	l:=a.live
	if !ok || c.ID!=id || l==nil || !hlsFilePattern.MatchString(file) || len(r.URL.RawQuery)>4096 {
		http.NotFound(w,r);return
	}
	select {
	case l.slots<-struct{}{}:defer func(){<-l.slots}()
	default:http.Error(w,"live stream busy",http.StatusServiceUnavailable);return
	}
	u:=*l.base
	u.Path+="/"+file
	u.RawQuery=r.URL.RawQuery
	if file=="index.m3u8" {
		// MediaMTX >= 1.21 redirects the first master request to
		// ?cookieCheck=1. The agent never forwards cookies and must not
		// follow redirects. Select MediaMTX's query-session handshake
		// directly; other upstream URLs and redirects remain forbidden.
		q,err:=url.ParseQuery(u.RawQuery)
		if err!=nil {http.Error(w,"invalid live query",http.StatusBadRequest);return}
		q.Set("cookieCheck","1")
		u.RawQuery=q.Encode()
	}
	req,err:=http.NewRequestWithContext(r.Context(),r.Method,u.String(),nil)
	if err!=nil {http.Error(w,"live stream unavailable",502);return}
	resp,err:=l.client.Do(req)
	if err!=nil {l.lastOK.Store(0);http.Error(w,"live stream unavailable",502);return}
	defer resp.Body.Close()
	if resp.StatusCode!=http.StatusOK {
		l.lastOK.Store(0)
		http.Error(w,"live stream unavailable",502);return
	}
	playlist:=strings.HasSuffix(file,".m3u8")
	limit:=int64(videogw.MaxHLSSegment)
	if playlist {limit=videogw.MaxLivePlaylist}
	body,err:=io.ReadAll(io.LimitReader(resp.Body,limit+1))
	if err!=nil || int64(len(body))>limit || (playlist && !passivePlaylistSafe(string(body))) {
		l.lastOK.Store(0)
		http.Error(w,"live stream unavailable",502);return
	}
	if c,ok:=a.camera();!ok || c.ID!=id {http.NotFound(w,r);return}
	if playlist {
		w.Header().Set("Content-Type","application/vnd.apple.mpegurl")
		if file=="index.m3u8" {body=[]byte(dropOpusAudio(string(body)))}
	} else if ct:=resp.Header.Get("Content-Type");ct!="" {
		w.Header().Set("Content-Type",ct)
	}
	w.Header().Set("Cache-Control","no-store")
	w.Header().Set("Content-Length",strconv.Itoa(len(body)))
	if r.Method!=http.MethodHead {
		l.lastOK.Store(time.Now().UnixNano())
		_,_=w.Write(body)
	}
}
