package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"sentinel-linux/internal/bus"
	"sentinel-linux/internal/link"
	"sentinel-linux/internal/playback"
	"sentinel-linux/internal/store"
	"sentinel-linux/internal/videogw"
)

type externalMobileArchive struct {
	camera, path string
	root *os.Root
	slots chan struct{}
}

// StartExternalMobileArchive binds one operator-configured archive root to
// an existing mobile camera. All writes are confined to the metadata DB;
// the source is never renamed, linked, deleted or opened for writing.
func (s *Server) StartExternalMobileArchive(parent context.Context, camera, path string) (func(),error) {
	if !cameraIDPattern.MatchString(camera) || !filepath.IsAbs(path) || filepath.Clean(path)!=path || path=="/" || s.externalArchive!=nil {
		return nil,errors.New("invalid external archive configuration")
	}
	cam,err:=s.Store.Camera(parent,camera)
	if err!=nil || cam.Mobile==nil {return nil,errors.New("external archive requires an existing mobile camera")}
	canonical,err:=filepath.EvalSymlinks(path)
	if err!=nil || canonical!=path {return nil,errors.New("external archive root missing or symlinked")}
	data,err:=filepath.Abs(s.Store.DataDir())
	if err!=nil {return nil,err}
	if path==data || strings.HasPrefix(path,data+string(filepath.Separator)) || strings.HasPrefix(data,path+string(filepath.Separator)) {
		return nil,errors.New("archive root overlaps Sentinel state")
	}
	root,err:=os.OpenRoot(path)
	if err!=nil {return nil,err}
	a:=&externalMobileArchive{camera:camera,path:path,root:root,slots:make(chan struct{},2)}
	s.externalArchive=a
	ctx,cancel:=context.WithCancel(parent)
	done:=make(chan struct{})
	go func(){
		defer close(done)
		t:=time.NewTicker(2*time.Minute)
		defer t.Stop()
		for {
			s.scanExternalArchive(ctx,a)
			select {case <-ctx.Done():return;case <-t.C:}
		}
	}()
	return func(){cancel();<-done;root.Close()},nil
}

// open uses a rooted descriptor and rejects symlinks and non-regular files.
// Nonblocking open avoids waiting on an unexpected FIFO on Unix.
func (a *externalMobileArchive) open(rel string) (*os.File,os.FileInfo,error) {
	if !filepath.IsLocal(rel) || rel=="." || filepath.Clean(rel)!=rel {return nil,nil,errors.New("invalid archive path")}
	parts:=strings.Split(rel,string(filepath.Separator))
	for i:=range parts {
		p:=filepath.Join(parts[:i+1]...)
		info,err:=a.root.Lstat(p)
		if err!=nil {return nil,nil,err}
		if i<len(parts)-1 {
			if !info.IsDir() {return nil,nil,errors.New("invalid archive directory")}
		} else if !info.Mode().IsRegular() {return nil,nil,errors.New("invalid archive recording")}
	}
	f,err:=a.root.OpenFile(rel,os.O_RDONLY|syscall.O_NONBLOCK,0)
	if err!=nil {return nil,nil,err}
	st,err:=f.Stat()
	if err!=nil || !st.Mode().IsRegular() || st.Size()<=0 || st.Size()>32<<30 {
		f.Close();return nil,nil,errors.New("invalid archive file")
	}
	return f,st,nil
}

func (a *externalMobileArchive) unchanged(f *os.File, rel string, before os.FileInfo) bool {
	st,err:=f.Stat()
	if err!=nil || !os.SameFile(st,before) || st.Size()!=before.Size() || !st.ModTime().Equal(before.ModTime()) {return false}
	other,now,err:=a.open(rel)
	if err!=nil {return false}
	defer other.Close()
	return os.SameFile(now,before) && now.Size()==before.Size() && now.ModTime().Equal(before.ModTime())
}

func (s *Server) scanExternalArchive(ctx context.Context,a *externalMobileArchive) {
	started:=time.Now()
	var prepared,skipped,rejected,unchanged,walked int
	seen:=map[string]bool{}
	err:=filepath.WalkDir(a.path,func(path string,d fs.DirEntry,err error) error {
		if err!=nil {return err}
		if err:=ctx.Err();err!=nil {return err}
		if path==a.path {return nil}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(),".") {return filepath.SkipDir}
			return nil
		}
		if !d.Type().IsRegular() || !strings.HasSuffix(d.Name(),".mp4") {return nil}
		walked++
		if walked>50000 {return errors.New("external archive scan limit")}
		rel,err:=filepath.Rel(a.path,path)
		if err!=nil {return err}
		id,changed,err:=s.indexExternalArchive(ctx,a,rel)
		if err!=nil {
			rejected++
			if rejected<=10 {slog.Warn("external archive recording rejected","file",d.Name(),"err",err)}
			return nil
		}
		if id=="" {skipped++;return nil}
		seen[id]=true
		if changed {prepared++} else {unchanged++}
		if walked%100==0 {slog.Info("external archive indexing progress","scanned",walked,"prepared",prepared,"unchanged",unchanged,"rejected",rejected)}
		return nil
	})
	if err==nil {
		// Only a complete scan can mark prior imports absent. Never delete
		// source files or forget their known capture times.
		rows,e:=s.Store.DB.QueryContext(ctx,"SELECT id FROM mobile_external_archives WHERE camera_id=? AND root=? AND available=1",a.camera,a.path)
		if e==nil {
			var missing []string
			for rows.Next(){var id string;if rows.Scan(&id)==nil && !seen[id]{missing=append(missing,id)}}
			e=rows.Err();rows.Close()
			if e==nil {
				for _,id:=range missing{
					if _,e=s.Store.DB.ExecContext(ctx,"UPDATE mobile_external_archives SET available=0 WHERE camera_id=? AND id=? AND root=?",a.camera,id,a.path);e!=nil{break}
					prepared++
				}
			}
		}
		if e!=nil {err=e}
	}
	if err!=nil && !errors.Is(err,context.Canceled) {slog.Warn("external archive scan incomplete","err",err)}
	slog.Info("external archive scan","prepared_or_changed",prepared,"unchanged",unchanged,"skipped",skipped,"rejected",rejected,"elapsed",time.Since(started))
	if prepared>0 {bus.Publish(s.Bus,TopicRecordingChanged,a.camera)}
}

func (s *Server) indexExternalArchive(ctx context.Context,a *externalMobileArchive,rel string)(string,bool,error) {
	name,capture,err:=playback.ExternalCaptureName(filepath.Base(rel),nil)
	if err!=nil || capture.After(time.Now().Add(24*time.Hour)) {return "",false,errors.New("invalid archive capture timestamp")}
	f,st,err:=a.open(rel)
	if err!=nil {return "",false,err}
	defer f.Close()
	// The external uploader publishes a final .mp4 after transfer. A
	// short age gate also avoids indexing a still-changing recent file.
	if time.Since(st.ModTime())<time.Minute {return "",false,nil}
	var oldID string
	var oldSize,oldMtime int64
	var oldAvailable bool
	err=s.Store.DB.QueryRowContext(ctx,`SELECT e.id,m.size,e.mtime_ns,e.available FROM mobile_external_archives e JOIN mobile_segments m ON m.camera_id=e.camera_id AND m.id=e.id WHERE e.camera_id=? AND e.root=? AND e.relative_path=?`,a.camera,a.path,rel).Scan(&oldID,&oldSize,&oldMtime,&oldAvailable)
	if err!=nil && !errors.Is(err,sql.ErrNoRows) {return "",false,err}
	if err==nil && oldSize==st.Size() && oldMtime==st.ModTime().UnixNano() && oldAvailable {return oldID,false,nil}
	digest,encoded,hashes,ix,err:=playback.PrepareExternalIndex(ctx,f,st.Size())
	if err!=nil || !a.unchanged(f,rel,st) {return "",false,errors.New("archive media incomplete or changed")}
	if ix.Duration()<=0 || ix.Duration()>24*time.Hour {return "",false,errors.New("archive duration invalid")}
	m:=link.MobileSegment{Name:name,StartNS:capture.UnixNano(),DurationNS:int64(ix.Duration()),Size:st.Size(),Digest:digest,Fragments:ix.Fragments}
	m.ID=m.Identity(a.camera)
	if oldID!="" && oldID!=m.ID {return "",false,errors.New("external archive identity changed")}
	raw,err:=json.Marshal(m.Fragments)
	if err!=nil {return "",false,err}
	tx,err:=s.Store.DB.BeginTx(ctx,nil)
	if err!=nil {return "",false,err}
	defer tx.Rollback()
	var existingID,dest string
	var expired,external bool
	err=tx.QueryRowContext(ctx,`SELECT m.id,COALESCE(m.archive_recorder_id,''),m.expired,EXISTS(SELECT 1 FROM mobile_external_archives e WHERE e.camera_id=m.camera_id AND e.id=m.id) FROM mobile_segments m WHERE m.camera_id=? AND m.name=? AND m.low=0`,a.camera,m.Name).Scan(&existingID,&dest,&expired,&external)
	if err!=nil && !errors.Is(err,sql.ErrNoRows) {return "",false,err}
	if err==nil {
		if existingID!=m.ID || expired {return "",false,errors.New("conflicting or expired mobile identity")}
		if dest!="" && !external {return "",false,nil} // keep an existing managed archive
		if external && dest!=store.LocalRecorderID {return "",false,errors.New("external archive destination changed")}
	}
	res,err:=tx.ExecContext(ctx,`INSERT INTO mobile_segments(camera_id,id,name,fragments,start_ns,duration_ns,size,sha256,low,onboard,missing,archive_recorder_id,committed_at)
 SELECT c.id,?,?,?,?,?,?,?,0,0,1,?,? FROM cameras c WHERE c.id=? AND c.mobile_settings!=''
 ON CONFLICT(camera_id,id) DO UPDATE SET archive_recorder_id=excluded.archive_recorder_id,committed_at=COALESCE(mobile_segments.committed_at,excluded.committed_at)
 WHERE mobile_segments.expired=0 AND mobile_segments.name=excluded.name AND mobile_segments.fragments=excluded.fragments AND mobile_segments.start_ns=excluded.start_ns AND mobile_segments.duration_ns=excluded.duration_ns AND mobile_segments.size=excluded.size AND mobile_segments.sha256=excluded.sha256 AND mobile_segments.low=0`,m.ID,m.Name,raw,m.StartNS,m.DurationNS,m.Size,m.Digest,store.LocalRecorderID,time.Now().UnixMilli(),a.camera)
	if err!=nil {return "",false,err}
	if n,e:=res.RowsAffected();e!=nil || n!=1{return "",false,errors.New("archive metadata conflict")}
	res,err=tx.ExecContext(ctx,`INSERT INTO mobile_external_archives(camera_id,id,root,relative_path,mtime_ns,idx,hashes,available) VALUES(?,?,?,?,?,?,?,1)
 ON CONFLICT(camera_id,id) DO UPDATE SET mtime_ns=excluded.mtime_ns,idx=excluded.idx,hashes=excluded.hashes,available=1
 WHERE root=excluded.root AND relative_path=excluded.relative_path`,a.camera,m.ID,a.path,rel,st.ModTime().UnixNano(),encoded,hashes)
	if err!=nil {return "",false,err}
	if n,e:=res.RowsAffected();e!=nil || n!=1{return "",false,errors.New("archive path conflict")}
	if err=tx.Commit();err!=nil{return "",false,err}
	return m.ID,true,nil
}

type openedExternalArchive struct{
	f *os.File
	st os.FileInfo
	rel,digest string
	ix *playback.Index
	reader *playback.ExternalBlockReader
}

func (s *Server) openExternalArchive(ctx context.Context,camera,name string)(*openedExternalArchive,error){
	a:=s.externalArchive
	if a==nil || a.camera!=camera || !videogw.ValidSegmentName(name){return nil,errors.New("external archive unavailable")}
	m:=&openedExternalArchive{}
	var size,mtime int64
	var encoded,hashes []byte
	err:=s.Store.DB.QueryRowContext(ctx,`SELECT e.relative_path,m.size,e.mtime_ns,m.sha256,e.idx,e.hashes FROM mobile_external_archives e JOIN mobile_segments m ON m.camera_id=e.camera_id AND m.id=e.id WHERE m.camera_id=? AND m.name=? AND m.low=0 AND m.expired=0 AND m.archive_recorder_id=? AND e.root=? AND e.available=1`,camera,name,store.LocalRecorderID,a.path).Scan(&m.rel,&size,&mtime,&m.digest,&encoded,&hashes)
	if err!=nil{return nil,err}
	m.f,m.st,err=a.open(m.rel)
	if err!=nil{return nil,err}
	ok:=false
	defer func(){if !ok{m.f.Close()}}()
	if m.st.Size()!=size || m.st.ModTime().UnixNano()!=mtime{return nil,errors.New("archive file changed")}
	m.reader,err=playback.NewExternalBlockReader(ctx,m.f,size,hashes)
	if err!=nil{return nil,err}
	m.ix,err=playback.DecodeCompleteIndex(encoded,m.reader,size)
	if err!=nil{return nil,err}
	ok=true
	return m,nil
}

func (s *Server) verifyExternalArchive(ctx context.Context,camera,name string) error{
	m,err:=s.openExternalArchive(ctx,camera,name)
	if err!=nil{return err}
	defer m.f.Close()
	return s.externalArchive.verifyOpened(m)
}

func (a *externalMobileArchive) verifyOpened(m *openedExternalArchive) error {
	h:=sha256.New()
	if _,err:=io.Copy(h,io.NewSectionReader(m.reader,0,m.st.Size()));err!=nil{return err}
	if hex.EncodeToString(h.Sum(nil))!=m.digest || !a.unchanged(m.f,m.rel,m.st){return errors.New("archive digest changed")}
	return nil
}

// Called only after the existing camera-scoped gateway or export authorization.
// Use the native init/cut/remux methods, not a parallel video player.
func (s *Server) serveExternalArchive(w http.ResponseWriter,r *http.Request,camera,name string)bool{
	a:=s.externalArchive
	if a==nil{return false}
	wait:=time.NewTimer(3*time.Second);defer wait.Stop()
	select{case a.slots<-struct{}{}:defer func(){<-a.slots}();case <-r.Context().Done():return false;case <-wait.C:return false}
	m,err:=s.openExternalArchive(r.Context(),camera,name)
	if err!=nil{return false}
	defer m.f.Close()
	if strings.HasPrefix(r.URL.Path,"/recordings/"){
		// Raw downloads verify the complete identity before sending headers.
		// Normal HLS init and piece requests never perform this full scan.
		if a.verifyOpened(m)!=nil{return false}
		w.Header().Set("Content-Type","video/mp4")
		w.Header().Set("Cache-Control","no-store")
		http.ServeContent(w,r,name,m.st.ModTime(),io.NewSectionReader(m.reader,0,m.st.Size()))
		return true
	}
	original:=r.Header.Get(videogw.TokenAuthHeader)=="1" && !strings.HasPrefix(r.Header.Get("User-Agent"),"Mozilla/")
	var b []byte
	if strings.Contains(r.URL.Path,"/init/"){
		if original{b=make([]byte,m.ix.InitSize);_,err=m.reader.ReadAt(b,0)}else{b,err=m.ix.WebInit(m.reader)}
	}else if strings.Contains(r.URL.Path,"/pieces/"){
		q:=r.URL.Query()
		first,e1:=strconv.Atoi(q.Get("first"));last,e2:=strconv.Atoi(q.Get("last"))
		if e1!=nil || e2!=nil || first<0 || last<first || last>=len(m.ix.Fragments) || (q.Get("key")!="0" && q.Get("key")!="1"){return false}
		cut:=m.ix.CutWeb
		if original{cut=m.ix.Cut}
		b,err=cut(m.reader,first,last,q.Get("key")=="1")
	}else{return false}
	if err!=nil || !a.unchanged(m.f,m.rel,m.st){return false}
	w.Header().Set("Content-Type","video/mp4")
	w.Header().Set("Cache-Control","no-store")
	w.Header().Set("Content-Length",strconv.Itoa(len(b)))
	_,_=w.Write(b)
	return true
}
