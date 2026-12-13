package recorder

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"sentinel-linux/internal/link"
	"sentinel-linux/internal/playback"
	"sentinel-linux/internal/videogw"
	"sentinel-linux/internal/videotoken"
)

const passiveTestCamera = "11111111-1111-4111-8111-111111111111"
const passiveTestOther = "22222222-2222-4222-8222-222222222222"
const passiveTestName = "2026-12-12_01-54-10-703177_Z.mp4"
const passiveTestCanonical = "20261212-015410-703177000Z.mp4"

type passiveTestSink struct {
	events []link.Event
	policy *link.MobileSettings
	data []byte
	want []byte
	calls int
}

func (s *passiveTestSink) Status(link.ServerStatus) {}
func (s *passiveTestSink) Event(_ context.Context, e link.Event) error {
	s.events = append(s.events,e)
	return nil
}

func (s *passiveTestSink) UploadMobile(_ context.Context,camera,id string,offset int64,data []byte,approved []string)(link.ArchiveProgress,error) {
	s.calls++
	if camera!=passiveTestCamera || len(approved)!=1 {
		return link.ArchiveProgress{},errors.New("unexpected upload scope")
	}
	if len(data)>0 {
		if offset!=int64(len(s.data)) {
			return link.ArchiveProgress{},errors.New("invalid resume")
		}
		s.data=append(s.data,data...)
	}
	out:=link.ArchiveProgress{Offset:int64(len(s.data)),Policy:s.policy.Fingerprint()}
	if len(s.data)==len(s.want) {
		if !bytes.Equal(s.data,s.want) {return out,errors.New("bad archive bytes")}
		out.Committed=id
		out.Digest=fmt.Sprintf("%x",sha256.Sum256(s.data))
	}
	return out,nil
}

func TestPassiveAgentInventoryPlaybackAndKeep(t *testing.T) {
	ctx:=context.Background()
	source,data:=t.TempDir(),t.TempDir()
	// TempDir permissions are not the private agent-state contract.
	if err:=os.Chmod(data,0700);err!=nil {t.Fatal(err)}
	path:=filepath.Join(source,passiveTestName)
	original:=playback.SynthSegment(400,1)
	if err:=os.WriteFile(path,original,0600);err!=nil {t.Fatal(err)}
	if err:=os.WriteFile(path+".complete",nil,0600);err!=nil {t.Fatal(err)}
	unclosed:=filepath.Join(source,"2026-12-12_01-55-10-703177_Z.mp4")
	if err:=os.WriteFile(unclosed,original,0600);err!=nil {t.Fatal(err)}
	invalid:=filepath.Join(source,"2026-12-12_01-56-10-703177_Z.mp4")
	if err:=os.WriteFile(invalid,[]byte("invalid media"),0600);err!=nil {t.Fatal(err)}
	if err:=os.WriteFile(invalid+".complete",nil,0600);err!=nil {t.Fatal(err)}
	pub,priv,err:=ed25519.GenerateKey(rand.Reader)
	if err!=nil {t.Fatal(err)}
	policy:=&link.MobileSettings{Retention:"keep"}
	snap:=link.Snapshot{Rev:1,RecordingsDir:filepath.Join(source,"must-not-be-created"),VideoTokenKeys:[]string{videotoken.EncodePublicKey(pub)},
		Cameras:[]link.CameraConfig{{ID:passiveTestCamera,Onboard:true,Mobile:policy,RecordingMode:link.RecordContinuous}}}
	a,err:=OpenPassiveAgent(data,source,"","passive-test","test")
	if err!=nil {t.Fatal(err)}
	if _,err=a.ApplyConfig(ctx,snap);err!=nil {a.Close();t.Fatal(err)}
	a.ReconcileMobile(ctx)
	if n:=a.rec.Pending();n!=1 {a.Close();t.Fatalf("offline outbox %d",n)}
	var prepared int
	if err:=a.rec.store.DB.QueryRow("SELECT COUNT(*) FROM passive_playback_index").Scan(&prepared);err!=nil || prepared!=1 {a.Close();t.Fatalf("registration did not persist index: %d %v",prepared,err)}
	if err:=a.Close();err!=nil {t.Fatal(err)}
	a,err=OpenPassiveAgent(data,source,"","passive-test","test")
	if err!=nil {t.Fatal(err)}
	defer a.Close()
	if _,err=a.ApplyConfig(ctx,snap);err!=nil {t.Fatal(err)}
	sink:=&passiveTestSink{}
	a.Attach(sink)
	a.ReconcileMobile(ctx)
	a.ReconcileMobile(ctx)
	if a.rec.Pending()!=0 {t.Fatal("outbox did not replay")}
	count:=0
	for _,e:=range sink.events {
		if e.Type==link.EventMobileSegment {
			count++
			if e.Mobile==nil || e.Mobile.Name!=passiveTestCanonical || e.Mobile.Size!=int64(len(original)) {
				t.Fatalf("wrong immutable identity: %+v",e.Mobile)
			}
		}
	}
	if count!=1 {t.Fatalf("expected one closed recording, got %d",count)}
	gate:=&videogw.Gateway{Verify:func(tok string)(videotoken.Claims,error){return a.VideoTokens().Verify(tok)},Plane:func(videotoken.Claims)http.Handler{return a.Video()}}
	token,_,err:=videotoken.NewSigner(priv).Sign(videotoken.Claims{Camera:passiveTestCamera,Subject:"operator",Audience:"passive-test",Rights:[]videotoken.Right{videotoken.Playback}},time.Minute)
	if err!=nil {t.Fatal(err)}
	get:=func(path string)*httptest.ResponseRecorder{
		w:=httptest.NewRecorder()
		gate.ServeHTTP(w,httptest.NewRequest(http.MethodGet,path,nil))
		return w
	}
	raw:="/recordings/"+passiveTestCamera+"/"+passiveTestCanonical
	prefix:="/v/"+token
	if w:=get(prefix+raw);w.Code!=200 || !bytes.Equal(w.Body.Bytes(),original) {t.Fatalf("raw playback %d, %d bytes",w.Code,w.Body.Len())}
	for _,p:=range []string{"/init/"+passiveTestCanonical,"/pieces/"+passiveTestCanonical+"?first=0&last=0&key=0"} {
		w:=get(prefix+"/api/v1/cameras/"+passiveTestCamera+p)
		if w.Code!=200 || w.Body.Len()==0 {t.Fatalf("native playback %s: %d",p,w.Code)}
	}
	if w:=get("/v/invalid"+raw);w.Code==200 {t.Fatal("invalid token allowed")}
	if w:=get(prefix+"/recordings/"+passiveTestOther+"/"+passiveTestCanonical);w.Code==200 {t.Fatal("cross-camera token allowed")}
	if res,_:=a.Command(ctx,link.Command{Type:link.CmdEncoderSet});res.Code=="" {t.Fatal("camera control allowed")}
	// Resume from a receiver-side prefix and commit, without deleting or
	// renaming the existing footage or marker.
	policy=&link.MobileSettings{AutomaticArchive:true,Retention:"keep",ArchiveRecorderID:"archive",ApprovedNetworks:[]string{"approved"}}
	snap.Rev++
	snap.Cameras[0].Mobile=policy
	if _,err=a.ApplyConfig(ctx,snap);err!=nil {t.Fatal(err)}
	sink.policy=policy
	sink.want=original
	sink.data=append([]byte(nil),original[:123]...)
	if err:=a.archiveOne(ctx);err!=nil {t.Fatal(err)}
	calls:=sink.calls
	if err:=a.archiveOne(ctx);err!=nil || sink.calls!=calls {t.Fatalf("committed file transferred again: %v",err)}
	policy=&link.MobileSettings{AutomaticArchive:true,Retention:"delete",ArchiveRecorderID:"archive",ApprovedNetworks:[]string{"approved"}}
	snap.Rev++
	snap.Cameras[0].Mobile=policy
	if _,err=a.ApplyConfig(ctx,snap);err!=nil {t.Fatal(err)}
	if err:=a.archiveOne(ctx);err==nil {t.Fatal("delete policy was not rejected")}
	if got,err:=os.ReadFile(path);err!=nil || !bytes.Equal(got,original) {t.Fatalf("source changed: %v",err)}
	if entries,err:=os.ReadDir(source);err!=nil || len(entries)!=5 {t.Fatalf("source tree changed: %v %v",entries,err)}
	// A same-size edit with restored modification time must never be served
	// under the original registered identity.
	info,err:=os.Stat(path)
	if err!=nil {t.Fatal(err)}
	changed:=append([]byte(nil),original...)
	changed[len(changed)-1]^=1
	if err:=os.WriteFile(path,changed,0600);err!=nil {t.Fatal(err)}
	if err:=os.Chtimes(path,info.ModTime(),info.ModTime());err!=nil {t.Fatal(err)}
	if w:=get(prefix+raw);w.Code==200 {t.Fatal("mutated bytes served")}
	if w:=get(prefix+"/api/v1/cameras/"+passiveTestCamera+"/pieces/"+passiveTestCanonical+"?first=399&last=399&key=0");w.Code==200 {t.Fatal("mutated fragment served")}
	snap.Cameras[0].ID=passiveTestOther
	if _,err=a.ApplyConfig(ctx,snap);err==nil {t.Fatal("durable camera binding changed")}
	if w:=get(prefix+raw);w.Code==200 {t.Fatal("invalid assignment retained media access")}
}
