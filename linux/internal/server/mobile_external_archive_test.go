package server

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"sentinel-linux/internal/link"
	"sentinel-linux/internal/playback"
	"sentinel-linux/internal/store"
)

func TestExternalMobileArchive(t *testing.T){
	s:=newCompanionServer(t)
	dev:=addRecorder(t,s,"device","Test onboard")
	dev.Media.Onboard=true
	admin:=v2Token(t,s,"owner","Admin")
	h:=s.Handler()
	code,resp:=v2Call(t,h,"POST","/api/v2/cameras",admin,`{"name":"Road","recorderId":"device","rtspUrl":"rtsp://127.0.0.1:18554/test","mobile":{"retention":"keep"}}`)
	if code!=201{t.Fatal(code,resp)}
	camera:=resp["id"].(string)
	root:=t.TempDir()
	captured:=time.Now().UTC().Add(-time.Hour).Truncate(time.Second).Add(703177*time.Microsecond)
	day:=captured.Format("2006/01/02")
	sub:=filepath.Join(root,day)
	if err:=os.MkdirAll(sub,0700);err!=nil{t.Fatal(err)}
	source:=captured.Format("2006-01-02_15-04-05")+"-703177_Z.mp4"
	path:=filepath.Join(sub,source)
	data:=playback.SynthSegment(400,1)
	if err:=os.WriteFile(path,data,0600);err!=nil{t.Fatal(err)}
	old:=time.Now().Add(-time.Hour)
	if err:=os.Chtimes(path,old,old);err!=nil{t.Fatal(err)}
	aRoot,err:=os.OpenRoot(root)
	if err!=nil{t.Fatal(err)}
	defer aRoot.Close()
	a:=&externalMobileArchive{camera:camera,path:root,root:aRoot,slots:make(chan struct{},2)}
	s.externalArchive=a
	ctx:=context.Background()
	rel:=filepath.Join(day,source)
	id,changed,err:=s.indexExternalArchive(ctx,a,rel)
	if err!=nil || id=="" || !changed{t.Fatal(id,changed,err)}
	if got,changed,err:=s.indexExternalArchive(ctx,a,rel);err!=nil || got!=id || changed{t.Fatal("not idempotent",got,changed,err)}
	name,capture,err:=playback.ExternalCaptureName(source,nil)
	if err!=nil{t.Fatal(err)}
	var onboard bool
	var dest string
	if err=s.Store.DB.QueryRow("SELECT onboard,archive_recorder_id FROM mobile_segments WHERE camera_id=? AND id=?",camera,id).Scan(&onboard,&dest);err!=nil || onboard || dest!=store.LocalRecorderID{t.Fatal(onboard,dest,err)}
	// The same immutable recording can later appear in the device outbox.
	ix,err:=playback.ReadIndex(bytes.NewReader(data),int64(len(data)))
	if err!=nil{t.Fatal(err)}
	var digest string
	if err=s.Store.DB.QueryRow("SELECT sha256 FROM mobile_segments WHERE camera_id=? AND id=?",camera,id).Scan(&digest);err!=nil{t.Fatal(err)}
	m:=link.MobileSegment{ID:id,Name:name,StartNS:capture.UnixNano(),DurationNS:int64(ix.Duration()),Size:int64(len(data)),Digest:digest,Fragments:ix.Fragments}
	if err=s.Store.RegisterMobileSegment(ctx,"device",camera,m);err!=nil{t.Fatal(err)}
	if err=s.Store.DB.QueryRow("SELECT onboard FROM mobile_segments WHERE camera_id=? AND id=?",camera,id).Scan(&onboard);err!=nil || !onboard{t.Fatal(onboard,err)}
	// Both copies may be known, but a local read must not contact the device.
	token:=mustVideoToken(t,s,admin,camera,"playback")
	prefix:=fmt.Sprintf("%s/api/v1/cameras/%s",token,camera)
	for _,p:=range []string{"/init/"+name,"/pieces/"+name+"?first=0&last=0&key=0"}{
		w:=gatewayGet(h,prefix+p)
		if w.Code!=http.StatusOK || w.Body.Len()==0{t.Fatalf("media %d %s",w.Code,p)}
	}
	cam,err:=s.Store.Camera(ctx,camera)
	if err!=nil{t.Fatal(err)}
	_,tl,err:=s.mobilePlan(ctx,cam,capture,capture.Add(ix.Duration()))
	if err!=nil || len(tl.Spans)==0 || tl.Spans[0].Location!="both"{t.Fatal(tl,err)}
	if err=s.verifyExternalArchive(ctx,camera,name);err!=nil{t.Fatal(err)}
	if got,err:=os.ReadFile(path);err!=nil || !bytes.Equal(got,data){t.Fatal("source altered",err)}
	// A changed block with unchanged size and mtime must fail closed.
	changedBytes:=bytes.Clone(data)
	changedBytes[len(changedBytes)-1]^=1
	if err=os.WriteFile(path,changedBytes,0600);err!=nil{t.Fatal(err)}
	if err=os.Chtimes(path,old,old);err!=nil{t.Fatal(err)}
	if err=s.verifyExternalArchive(ctx,camera,name);err==nil{t.Fatal("changed archive accepted")}
	// Mount omitted: only the actual onboard source can be selected.
	s.externalArchive=nil
	if rid,_:=s.mobileSourceExternal(cam,false,store.LocalRecorderID,root,true);rid!=""{t.Fatal("unmounted archive advertised")}
	s.externalArchive=a
	if err=os.Remove(path);err!=nil{t.Fatal(err)}
	s.scanExternalArchive(ctx,a)
	var available bool
	if err=s.Store.DB.QueryRow("SELECT available FROM mobile_external_archives WHERE camera_id=? AND id=?",camera,id).Scan(&available);err!=nil || available{t.Fatal(available,err)}
}
