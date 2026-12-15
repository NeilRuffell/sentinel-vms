package recorder

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"sentinel-linux/internal/link"
	"sentinel-linux/internal/playback"
)

func TestArchiveAdoptionPreview(t *testing.T) {
	dataDir,root:=t.TempDir(),t.TempDir()
	db,err:=sql.Open("sqlite",filepath.Join(dataDir,"sentinel.db"))
	if err!=nil{t.Fatal(err)}
	defer db.Close()
	_,err=db.Exec(`CREATE TABLE cameras(id TEXT,mobile_settings TEXT);
 CREATE TABLE mobile_segments(camera_id TEXT,id TEXT,name TEXT,sha256 TEXT,archive_recorder_id TEXT,start_ns INTEGER,duration_ns INTEGER,size INTEGER,expired INTEGER);
 CREATE TABLE mobile_external_archives(camera_id TEXT,id TEXT,root TEXT,relative_path TEXT,mtime_ns INTEGER,available INTEGER);
 CREATE TABLE mobile_archives(id TEXT,camera TEXT,name TEXT);`)
	if err!=nil{t.Fatal(err)}
	if _,err=db.Exec("INSERT INTO cameras VALUES(?,?)",camID,"{}");err!=nil{t.Fatal(err)}
	capture:=time.Now().UTC().Add(-2*time.Hour).Truncate(time.Second)
	source:=capture.Format("2006-01-02_15-04-05")+"-000000_Z.mp4"
	name,_,err:=playback.ExternalCaptureName(source,nil)
	if err!=nil{t.Fatal(err)}
	rel:=filepath.Join(capture.Format("2006/01/02"),source)
	path:=filepath.Join(root,rel)
	if err=os.MkdirAll(filepath.Dir(path),0700);err!=nil{t.Fatal(err)}
	data:=playback.SynthSegment(400,1)
	if err=os.WriteFile(path,data,0600);err!=nil{t.Fatal(err)}
	if err=os.Chtimes(path,capture,capture);err!=nil{t.Fatal(err)}
	digest,_,_,ix,err:=playback.PrepareExternalIndex(context.Background(),bytes.NewReader(data),int64(len(data)))
	if err!=nil{t.Fatal(err)}
	m:=link.MobileSegment{Name:name,StartNS:capture.UnixNano(),Digest:digest}
	id:=m.Identity(camID)
	if _,err=db.Exec("INSERT INTO mobile_segments VALUES(?,?,?,?,?,?,?,?,0)",camID,id,name,digest,"local",capture.UnixNano(),int64(ix.Duration()),len(data));err!=nil{t.Fatal(err)}
	if _,err=db.Exec("INSERT INTO mobile_external_archives VALUES(?,?,?,?,?,1)",camID,id,root,rel,capture.UnixNano());err!=nil{t.Fatal(err)}
	preview:=func()ArchiveAdoptionReport{
		t.Helper()
		r,err:=PreviewArchiveAdoption(context.Background(),dataDir,camID,root)
		if err!=nil{t.Fatal(err)}
		return r
	}
	if r:=preview();!r.Ready || !r.PartialReady || r.Verified!=1 || r.VerifiedBytes!=int64(len(data)){t.Fatal(r)}
	if _,err=db.Exec("INSERT INTO mobile_archives VALUES(?,?,?)",id,camID,name);err!=nil{t.Fatal(err)}
	if r:=preview();r.Ready || r.PartialReady || r.Conflicts!=1{t.Fatal(r)}
	if _,err=db.Exec("DELETE FROM mobile_archives");err!=nil{t.Fatal(err)}
	extra:=filepath.Join(root,"unindexed.mp4")
	if err=os.WriteFile(extra,data,0600);err!=nil{t.Fatal(err)}
	if r:=preview();r.Ready || !r.PartialReady || r.Unindexed!=1 || r.Verified!=1{t.Fatal(r)}
	if err=os.Remove(extra);err!=nil{t.Fatal(err)}
	changed:=append([]byte(nil),data...)
	changed[len(changed)-1]^=1
	if err=os.WriteFile(path,changed,0600);err!=nil{t.Fatal(err)}
	if err=os.Chtimes(path,capture,capture);err!=nil{t.Fatal(err)}
	if r:=preview();r.Ready || r.PartialReady || r.Rejected!=1{t.Fatal(r)}
	if got,err:=os.ReadFile(path);err!=nil || !bytes.Equal(got,changed){t.Fatal("preview changed source",err)}
	if err=os.Remove(path);err!=nil{t.Fatal(err)}
	if r:=preview();r.Ready || r.PartialReady || r.Missing!=1{t.Fatal(r)}
	var count int
	if err=db.QueryRow("SELECT COUNT(*) FROM mobile_archives").Scan(&count);err!=nil || count!=0{t.Fatal("preview adopted a file",count,err)}
}
