package recorder

import (
 "bytes"
 "context"
 "crypto/sha256"
 "database/sql"
 "fmt"
 "os"
 "path/filepath"
 "testing"
 "time"

 "sentinel-linux/internal/link"
 "sentinel-linux/internal/playback"
)

// A source recording is journaled by identity without copying or granting
// the native retention sweeper permission to remove this external file.
func TestArchiveAdoptionReadOnlyJournal(t *testing.T) {
 data,root:=t.TempDir(),t.TempDir()
 db,err:=sql.Open("sqlite",filepath.Join(data,"sentinel.db"))
 if err!=nil{t.Fatal(err)}
 defer db.Close()
 _,err=db.Exec(`CREATE TABLE cameras(id TEXT,mobile_settings TEXT);
 CREATE TABLE mobile_segments(camera_id TEXT,id TEXT,name TEXT,sha256 TEXT,archive_recorder_id TEXT,start_ns INTEGER,duration_ns INTEGER,size INTEGER,low INTEGER,expired INTEGER);
 CREATE TABLE mobile_external_archives(camera_id TEXT,id TEXT,root TEXT,relative_path TEXT,mtime_ns INTEGER,available INTEGER);
 CREATE TABLE mobile_archives(id TEXT PRIMARY KEY,camera TEXT NOT NULL,name TEXT NOT NULL,committed INTEGER NOT NULL,expired INTEGER NOT NULL DEFAULT 0,UNIQUE(camera,name));`)
 if err!=nil{t.Fatal(err)}
 if _,err=db.Exec("INSERT INTO cameras VALUES(?,?)",camID,"{}");err!=nil{t.Fatal(err)}
 capture:=time.Now().UTC().Add(-2*time.Hour).Truncate(time.Second)
 source:=capture.Format("2006-01-02_15-04-05")+"-000000_Z.mp4"
 name,_,err:=playback.ExternalCaptureName(source,nil)
 if err!=nil{t.Fatal(err)}
 rel:=filepath.Join(capture.Format("2006/01/02"),source)
 path:=filepath.Join(root,rel)
 if err:=os.MkdirAll(filepath.Dir(path),0700);err!=nil{t.Fatal(err)}
 encoded:=playback.SynthSegment(400,1)
 if err:=os.WriteFile(path,encoded,0600);err!=nil{t.Fatal(err)}
 if err:=os.Chtimes(path,capture,capture);err!=nil{t.Fatal(err)}
 digest,_,_,ix,err:=playback.PrepareExternalIndex(context.Background(),bytes.NewReader(encoded),int64(len(encoded)))
 if err!=nil{t.Fatal(err)}
 m:=link.MobileSegment{Name:name,StartNS:capture.UnixNano(),DurationNS:int64(ix.Duration()),Size:int64(len(encoded)),Digest:digest,Fragments:ix.Fragments}
 m.ID=m.Identity(camID)
 if _,err=db.Exec("INSERT INTO mobile_segments VALUES(?,?,?,?,?,?,?,?,0,0)",camID,m.ID,m.Name,m.Digest,"local",m.StartNS,m.DurationNS,m.Size);err!=nil{t.Fatal(err)}
 if _,err=db.Exec("INSERT INTO mobile_external_archives VALUES(?,?,?,?,?,1)",camID,m.ID,root,rel,capture.UnixNano());err!=nil{t.Fatal(err)}
 extra:=filepath.Join(root,"unindexed.mp4")
 if err:=os.WriteFile(extra,encoded,0600);err!=nil{t.Fatal(err)}
 original:=fmt.Sprintf("%x",sha256.Sum256(encoded))
 for i:=0;i<2;i++{
   report,err:=AdoptArchive(context.Background(),data,camID,root)
   if err!=nil{t.Fatal(err)}
   if report.Ready || !report.PartialReady || report.Verified!=1 || report.Journaled!=1 || report.Unindexed!=1 {t.Fatalf("adoption attempt %d: %+v",i,report)}
 }
 var managed,expired,pending int
 if err:=db.QueryRow("SELECT managed,expired,delete_pending FROM mobile_archives WHERE id=?",m.ID).Scan(&managed,&expired,&pending);err!=nil || managed!=0 || expired!=0 || pending!=0{t.Fatal(managed,expired,pending,err)}
 store,err:=NewStore(db)
 if err!=nil{t.Fatal(err)}
 if err:=store.recordArchivePublication(context.Background(),camID,m,time.Now());err==nil{t.Fatal("external adoption accepted as a native publication")}
 r:=New(data,nil,store,"test","")
 t.Cleanup(r.Wait)
 if n:=r.expireArchives(time.Now().Add(24*time.Hour));n!=0{t.Fatal("read-only adoption expired",n)}
 if _,err:=r.archivePart(context.Background(),link.ArchivePart{Camera:camID,Segment:m});err==nil{t.Fatal("externally adopted identity accepted for native upload")}
 got,err:=os.ReadFile(path)
 if err!=nil || fmt.Sprintf("%x",sha256.Sum256(got))!=original{t.Fatal("indexed source changed",err)}
 if _,err:=os.Stat(extra);err!=nil{t.Fatal("unindexed exception removed",err)}
 // The existing preview also remains valid after recording the read-only journal.
 p,err:=PreviewArchiveAdoption(context.Background(),data,camID,root)
 if err!=nil || !p.PartialReady || p.Verified!=1 || p.Unindexed!=1 || p.Conflicts!=0 {t.Fatal(p,err)}
}

func TestArchiveAdoptionConflictingJournal(t *testing.T) {
 // Native entries are never overwritten by an external read-only import.
 r,p,_,m:=journalFixture(t)
 if err:=r.store.recordArchivePublication(context.Background(),p.camera,m,time.Now());err!=nil{t.Fatal(err)}
 var managed int
 if err:=r.store.DB.QueryRow("SELECT managed FROM mobile_archives WHERE id=?",p.id).Scan(&managed);err!=nil || managed!=1{t.Fatal(managed,err)}
}
