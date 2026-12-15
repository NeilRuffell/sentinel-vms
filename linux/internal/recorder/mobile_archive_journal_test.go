package recorder

import (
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

func journalFixture(t *testing.T) (*Recorder,archiveJournalEntry,string,link.MobileSegment) {
	t.Helper()
	dir:=t.TempDir()
	st,err:=OpenStore(filepath.Join(dir,"recorder.db"))
	if err!=nil {t.Fatal(err)}
	t.Cleanup(func(){st.DB.Close()})
	r:=New(dir,nil,st,"test","")
	t.Cleanup(r.Wait)
	start:=time.Now().UTC().Add(-48*time.Hour).Truncate(time.Second)
	data:=playback.SynthSegment(400,1)
	m:=link.MobileSegment{Name:start.Format("20060102-150405")+"-000000Z.mp4",StartNS:start.UnixNano(),Digest:fmt.Sprintf("%x",sha256.Sum256(data))}
	m.ID=m.Identity(camID)
	p:=archiveJournalEntry{id:m.ID,camera:camID,name:m.Name}
	path:=filepath.Join(r.recordingsRoot(),camID,m.Name)
	if err=os.MkdirAll(filepath.Dir(path),0700);err!=nil {t.Fatal(err)}
	if err=os.WriteFile(path,data,0600);err!=nil {t.Fatal(err)}
	if err=os.Chtimes(path,start,start);err!=nil {t.Fatal(err)}
	if err=st.recordArchivePublication(context.Background(),camID,m,start);err!=nil {t.Fatal(err)}
	return r,p,path,m
}

func TestArchiveJournalUpgrade(t *testing.T) {
	db,err:=sql.Open("sqlite",filepath.Join(t.TempDir(),"old.db"))
	if err!=nil {t.Fatal(err)}
	defer db.Close()
	if _,err=db.Exec(`CREATE TABLE mobile_archives(id TEXT PRIMARY KEY,camera TEXT NOT NULL,name TEXT NOT NULL,committed INTEGER NOT NULL,expired INTEGER NOT NULL DEFAULT 0,UNIQUE(camera,name)); INSERT INTO mobile_archives VALUES('id','camera','name',1,1)`);err!=nil {t.Fatal(err)}
	for range 2 {
		if _,err=NewStore(db);err!=nil {t.Fatal(err)}
	}
	var expired,pending,managed int
	if err=db.QueryRow("SELECT expired,delete_pending,managed FROM mobile_archives WHERE id='id'").Scan(&expired,&pending,&managed);err!=nil || expired!=1 || pending!=0 || managed!=1 {t.Fatal(expired,pending,managed,err)}
}

func TestArchiveJournalRecoversPendingRemoval(t *testing.T) {
	for _, missing:=range []bool{false,true} {
		t.Run(fmt.Sprint(missing),func(t *testing.T){
			r,p,path,m:=journalFixture(t)
			if _,err:=r.store.DB.Exec("UPDATE mobile_archives SET expired=1,delete_pending=1 WHERE id=?",p.id);err!=nil {t.Fatal(err)}
			if missing {if err:=os.Remove(path);err!=nil {t.Fatal(err)}}
			if err:=r.store.recordArchivePublication(context.Background(),camID,m,time.Now());err==nil {t.Fatal("tombstone replay accepted")}
			if n:=r.expireArchives(time.Time{});n!=1 {t.Fatal("pending recovery",n)}
			if _,err:=os.Stat(path);!os.IsNotExist(err) {t.Fatal("file remains",err)}
			var pending,events int
			if err:=r.store.DB.QueryRow("SELECT delete_pending FROM mobile_archives WHERE id=?",p.id).Scan(&pending);err!=nil || pending!=0 {t.Fatal(pending,err)}
			if err:=r.store.DB.QueryRow("SELECT COUNT(*) FROM outbox WHERE id=?","mobile:expired:"+p.id).Scan(&events);err!=nil || events!=1 {t.Fatal(events,err)}
			if n:=r.expireArchives(time.Now());n!=0 {t.Fatal("duplicate expiry",n)}
		})
	}
}

func TestArchiveJournalRefusesReplacement(t *testing.T) {
	r,p,path,_:=journalFixture(t)
	if err:=os.WriteFile(path,[]byte("unrelated data"),0600);err!=nil {t.Fatal(err)}
	if n:=r.expireArchives(time.Now());n!=0 {t.Fatal("wrong file removed",n)}
	if got,err:=os.ReadFile(path);err!=nil || string(got)!="unrelated data" {t.Fatal("replacement altered",err)}
	var expired int
	if err:=r.store.DB.QueryRow("SELECT expired FROM mobile_archives WHERE id=?",p.id).Scan(&expired);err!=nil || expired!=0 {t.Fatal(expired,err)}
}

func TestArchiveJournalSharesPressureSweep(t *testing.T) {
	r,_,path,_:=journalFixture(t)
	unowned:=filepath.Join(filepath.Dir(path),"20200101-000000-000000Z.mp4")
	if err:=os.WriteFile(unowned,[]byte("not registered"),0600);err!=nil {t.Fatal(err)}
	old:=time.Now().Add(-72*time.Hour)
	if err:=os.Chtimes(unowned,old,old);err!=nil {t.Fatal(err)}
	ordinary:=filepath.Join(filepath.Dir(path),writeModeSeg(t,filepath.Dir(path),old,old.Add(time.Minute)))
	r.rec.freeSpace=func(string)(float64,uint64,bool){
		pct:=4.0
		if !fileExists(ordinary) {pct+=4}
		if !fileExists(path) {pct+=4}
		return pct,0,true
	}
	if n:=r.freeSpace(r.recordingsRoot(),8,time.Now());n!=1 || fileExists(ordinary) || !fileExists(path) {t.Fatal("ordinary oldest must go first",n)}
	if n:=r.freeSpace(r.recordingsRoot(),10,time.Now());n!=1 || fileExists(path) || !fileExists(unowned) {t.Fatal("journal-owned archive must go next; unowned must stay",n)}
}
