package recorder

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"sentinel-linux/internal/link"
	"sentinel-linux/internal/videogw"
	"sentinel-linux/internal/videotoken"
)

func TestPassiveLiveHLS(t *testing.T) {
	var requests atomic.Int32
	up:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		requests.Add(1)
		if r.Header.Get("Authorization")!="" || r.Header.Get("Cookie")!="" {t.Error("credentials forwarded")}
		switch r.URL.Path {
		case "/dashcam/index.m3u8":
			// Reproduce the MediaMTX 1.21 cookie-check redirect, even
			// when the incoming browser already supplied a cookie.
			if r.URL.Query().Get("cookieCheck")!="1" {
				http.Redirect(w,r,"/dashcam/index.m3u8?cookieCheck=1",302)
				return
			}
			if len(r.URL.Query()["cookieCheck"])!=1 {t.Error("duplicate handshake parameter")}
			if r.URL.Query().Has("probe") && r.URL.Query().Get("probe")!="keep" {t.Error("master query lost")}
			_,_=w.Write([]byte("#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=100000\nvideo.m3u8?session=abc\n"))
		case "/dashcam/video.m3u8":
			if r.URL.Query().Get("session")!="abc" {t.Error("session query lost")}
			_,_=w.Write([]byte("#EXTM3U\n#EXT-X-MAP:URI=\"init.mp4?session=abc\"\n#EXTINF:1,\npart.m4s?session=abc\n"))
		case "/dashcam/init.mp4","/dashcam/part.m4s":
			if r.URL.Query().Get("session")!="abc" || r.URL.Query().Has("cookieCheck") {t.Error("incorrect media session query")}
			_,_=w.Write([]byte("fixture media"))
		case "/dashcam/redirect.m3u8":
			http.Redirect(w,r,"/private",302)
		case "/dashcam/unsafe.m3u8":
			_,_=w.Write([]byte("#EXTM3U\n#EXTINF:1,\nhttps://example.com/steal.ts\n"))
		default:t.Error("unexpected upstream path: "+r.URL.Path);http.NotFound(w,r)
		}
	}))
	defer up.Close()
	data,source:=t.TempDir(),t.TempDir()
	if err:=os.Chmod(data,0700);err!=nil {t.Fatal(err)}
	a,err:=OpenPassiveAgent(data,source,"","live-test","test")
	if err!=nil {t.Fatal(err)}
	defer a.Close()
	for _,u:=range []string{"http://example.com:8888/dashcam","http://127.0.0.1/dashcam","http://127.0.0.1:8888/../private","http://127.0.0.1:8888/dashcam?secret=1","https://127.0.0.1:8888/dashcam","http://user@127.0.0.1:8888/dashcam"} {
		if err:=a.ConfigureLiveHLS(u);err==nil {t.Fatalf("accepted %s",u)}
	}
	if err:=a.ConfigureLiveHLS(up.URL+"/dashcam");err!=nil {t.Fatal(err)}
	pub,priv,err:=ed25519.GenerateKey(rand.Reader)
	if err!=nil {t.Fatal(err)}
	snap:=link.Snapshot{Rev:1,VideoTokenKeys:[]string{videotoken.EncodePublicKey(pub)},Cameras:[]link.CameraConfig{{ID:passiveTestCamera,Onboard:true,Mobile:&link.MobileSettings{Retention:"keep"},RecordingMode:link.RecordContinuous}}}
	if _,err:=a.ApplyConfig(context.Background(),snap);err!=nil {t.Fatal(err)}
	if a.Status().Cameras[passiveTestCamera].Ready || requests.Load()!=0 {t.Fatal("idle live read or false readiness")}
	gate:=&videogw.Gateway{Verify:func(tok string)(videotoken.Claims,error){return a.VideoTokens().Verify(tok)},Plane:func(videotoken.Claims)http.Handler{return a.Video()}}
	sign:=func(right videotoken.Right)string{
		tok,_,err:=videotoken.NewSigner(priv).Sign(videotoken.Claims{Camera:passiveTestCamera,Subject:"operator",Audience:"live-test",Rights:[]videotoken.Right{right}},time.Minute)
		if err!=nil {t.Fatal(err)}
		return tok
	}
	get:=func(tok,camera,file string)*httptest.ResponseRecorder{
		w:=httptest.NewRecorder()
		r:=httptest.NewRequest("GET","/v/"+tok+"/live/"+camera+"/"+file,nil)
		r.Header.Set("Authorization","Bearer forbidden")
		r.Header.Set("Cookie","private=1")
		gate.ServeHTTP(w,r)
		return w
	}
	live:=sign(videotoken.Live)
	for _,w:=range []*httptest.ResponseRecorder{get(sign(videotoken.Playback),passiveTestCamera,"index.m3u8"),get(live,passiveTestOther,"index.m3u8")} {
		if w.Code!=403 {t.Fatalf("scope failure %d",w.Code)}
	}
	if requests.Load()!=0 {t.Fatal("unauthorized upstream access")}
	for _,file:=range []string{"index.m3u8","index.m3u8?cookieCheck=0&cookieCheck=2&probe=keep","video.m3u8?session=abc","init.mp4?session=abc","part.m4s?session=abc"}{
		if w:=get(live,passiveTestCamera,file);w.Code!=200 || w.Body.Len()==0 || strings.Contains(w.Body.String(),up.URL){t.Fatalf("%s: %d %s",file,w.Code,w.Body.String())}
	}
	if !a.Status().Cameras[passiveTestCamera].Ready {t.Fatal("live response not reflected in status")}
	if w:=get(live,passiveTestCamera,"index.m3u8?bad=%zz");w.Code!=400 {t.Fatalf("invalid master query accepted: %d",w.Code)}
	for _,file:=range []string{"redirect.m3u8","unsafe.m3u8"} {
		if w:=get(live,passiveTestCamera,file);w.Code!=502 {t.Fatalf("unsafe upstream response accepted: %d",w.Code)}
	}
	snap.Cameras=nil
	if _,err:=a.ApplyConfig(context.Background(),snap);err!=nil {t.Fatal(err)}
	n:=requests.Load()
	if w:=get(live,passiveTestCamera,"index.m3u8");w.Code==200 || requests.Load()!=n {t.Fatal("removed assignment accessed upstream")}
}
