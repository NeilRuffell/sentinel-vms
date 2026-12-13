package recorder

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// ConfigureLiveWHEP only enables locally configured existing MediaMTX
// signaling. Media travels directly between browser and MediaMTX via ICE.
func (a *PassiveAgent) ConfigureLiveWHEP(raw string,icePort int) error {
	l,err:=newPassiveLive(raw)
	if err!=nil {return err}
	if l!=nil && (icePort<1 || icePort>65535) {return errors.New("invalid WebRTC ICE port")}
	a.whep=l
	a.whepICEPort=icePort
	return nil
}

func (a *PassiveAgent) servePassiveWHEP(w http.ResponseWriter,r *http.Request) {
	id,session:=r.PathValue("id"),r.PathValue("session")
	c,ok:=a.camera()
	l:=a.whep
	if !ok || c.ID!=id || l==nil || r.URL.RawQuery!="" {http.NotFound(w,r);return}
	u:=*l.base
	u.Path+="/whep"
	var body []byte
	var err error
	limit:=whepMaxPatch
	switch r.Method {
	case http.MethodPost:
		limit=whepMaxOffer
		if session!="" || !strings.EqualFold(strings.TrimSpace(strings.SplitN(r.Header.Get("Content-Type"),";",2)[0]),"application/sdp") {
			http.Error(w,"invalid SDP offer",400);return
		}
	case http.MethodPatch,http.MethodDelete:
		if !whepSessionPattern.MatchString(session) {http.NotFound(w,r);return}
		u.Path+="/"+session
		if r.Method==http.MethodPatch && !strings.EqualFold(strings.TrimSpace(strings.SplitN(r.Header.Get("Content-Type"),";",2)[0]),"application/trickle-ice-sdpfrag") {
			http.Error(w,"invalid ICE fragment",400);return
		}
	default:http.NotFound(w,r);return
	}
	if r.Method!=http.MethodDelete {
		body,err=io.ReadAll(http.MaxBytesReader(w,r.Body,int64(limit)))
		if err!=nil || len(body)==0 {http.Error(w,"invalid signaling body",400);return}
	}
	select {
	case l.slots<-struct{}{}:defer func(){<-l.slots}()
	default:http.Error(w,"live signaling busy",503);return
	}
	up,err:=http.NewRequestWithContext(r.Context(),r.Method,u.String(),bytes.NewReader(body))
	if err!=nil {http.Error(w,"live signaling unavailable",502);return}
	if r.Method==http.MethodPost {up.Header.Set("Content-Type","application/sdp")}
	if r.Method==http.MethodPatch {up.Header.Set("Content-Type","application/trickle-ice-sdpfrag")}
	if v:=r.Header.Get("If-Match");v!="" {up.Header.Set("If-Match",v)}
	resp,err:=l.client.Do(up)
	if err!=nil {http.Error(w,"live signaling unavailable",502);return}
	defer resp.Body.Close()
	b,err:=io.ReadAll(io.LimitReader(resp.Body,int64(limit)+1))
	if err!=nil || len(b)>limit || (resp.StatusCode>=300 && resp.StatusCode<400) {http.Error(w,"live signaling unavailable",502);return}
	if current,ok:=a.camera();!ok || current.ID!=id {http.NotFound(w,r);return}
	if r.Method==http.MethodPost && resp.StatusCode==http.StatusCreated {
		loc,err:=url.Parse(resp.Header.Get("Location"))
		prefix:=l.base.Path+"/whep/"
		if err!=nil || loc.User!=nil || loc.RawQuery!="" || loc.Fragment!="" || loc.RawPath!="" ||
			(loc.Host!="" && (loc.Host!=l.base.Host || loc.Scheme!=l.base.Scheme)) ||
			!strings.HasPrefix(loc.Path,prefix) || !whepSessionPattern.MatchString(strings.TrimPrefix(loc.Path,prefix)) {
			http.Error(w,"invalid upstream WHEP session",502);return
		}
		w.Header().Set("Location","/webrtc/"+id+"/whep/"+strings.TrimPrefix(loc.Path,prefix))
	}
	copyHeaders(w,resp,"Content-Type","ETag","Accept-Patch")
	w.Header().Set("Cache-Control","no-store")
	w.WriteHeader(resp.StatusCode)
	_,_=w.Write(b)
}
