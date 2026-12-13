package recorder

import (
	"context"
	"errors"
	"io"
	"time"
	"net/http"
	"os"
	"strconv"
	"strings"

	"sentinel-linux/internal/playback"
	"sentinel-linux/internal/videogw"
)

type passiveMedia struct {
	dir *os.File
	record *playback.ExternalRecording
	index *playback.Index
	reader io.ReaderAt
	size int64
	digest string
	id string
}

func (m *passiveMedia) close(){m.record.File.Close();m.dir.Close()}

// Reopen the actual original under the trusted directory. Verify the immutable
// identity before serving it; never accept a caller-supplied local filename.
func (a *PassiveAgent) openVerified(ctx context.Context,camera,name string)(*passiveMedia,error) {
	return a.openPassiveMedia(ctx,camera,name,false)
}

func (a *PassiveAgent) openPassiveMedia(ctx context.Context,camera,name string, pieces bool)(*passiveMedia,error) {
	if current,ok:=a.camera();!ok || current.ID!=camera || !videogw.ValidSegmentName(name) || !strings.HasSuffix(name,"Z.mp4") {
		return nil,errors.New("unknown passive recording")
	}
	m:=&passiveMedia{}
	var source string
	if err:=a.rec.store.DB.QueryRowContext(ctx,"SELECT f.id,f.size,f.digest,p.source_name FROM onboard_files f JOIN passive_files p ON p.id=f.id WHERE f.camera=? AND f.name=? AND f.removed=0",camera,name).Scan(&m.id,&m.size,&m.digest,&source);err!=nil {
		return nil,err
	}
	dir,err:=a.openSource()
	if err!=nil { return nil,err }
	m.dir=dir
	f,err:=playback.OpenExternalRecording(dir,source,a.loc)
	if err!=nil { dir.Close();return nil,err }
	m.record=f
	ok:=false
	defer func(){if !ok {m.close()}}()
	st,err:=f.File.Stat()
	if err!=nil || st.Size()!=m.size || f.CanonicalName!=name { return nil,errors.New("external recording changed") }
	m.reader=f.File
	if pieces {
		entry,err:=a.playbackCache.get(ctx,a.rec.store.DB,f.File,m.id,m.digest,m.size)
		if err!=nil {return nil,err}
		m.index=entry.index
		m.reader=&passiveBlockReader{ctx:ctx,source:f.File,size:m.size,hashes:entry.hashes,block:-1}
	} else {
		m.index,err=playback.ReadIndex(f.File,m.size)
		if err!=nil || !m.index.Complete(m.size) || !playback.ValidInventoryIndex(m.index.Fragments,m.size,m.index.Duration()) {
			return nil,errors.New("external recording incomplete")
		}
		digest,err:=passiveDigest(ctx,f.File,m.size)
		if err!=nil || digest!=m.digest { return nil,errors.New("external recording digest changed") }
	}
	if err:=f.Recheck(dir);err!=nil { return nil,err }
	if current,ok:=a.camera();!ok || current.ID!=camera {return nil,errors.New("passive assignment changed")}
	ok=true
	return m,nil
}

// Only these native playback routes are exposed. The caller must mount the
// existing remote.VideoPlane token gateway, never expose Video directly.
func (a *PassiveAgent) Video() http.Handler {
	mux:=http.NewServeMux()
	mux.HandleFunc("GET /live/{id}/{file}",a.servePassiveLive)
	mux.HandleFunc("POST /webrtc/{id}/whep",a.servePassiveWHEP)
	mux.HandleFunc("PATCH /webrtc/{id}/whep/{session}",a.servePassiveWHEP)
	mux.HandleFunc("DELETE /webrtc/{id}/whep/{session}",a.servePassiveWHEP)
	mux.HandleFunc("GET /recordings/{id}/{file}",a.servePassive)
	mux.HandleFunc("GET /api/v1/cameras/{id}/init/{file}",a.servePassive)
	mux.HandleFunc("GET /api/v1/cameras/{id}/pieces/{file}",a.servePassive)
	return mux
}

func (a *PassiveAgent) servePassive(w http.ResponseWriter,r *http.Request){
	if r.URL.Query().Get("tier")=="low" {http.NotFound(w,r);return}
	// A short bounded wait avoids rejecting normal parallel browser init/piece
	// requests. Workers remain limited to two; cancellation stops the wait.
	wait:=time.NewTimer(3*time.Second)
	defer wait.Stop()
	select {
	case a.videoSlots<-struct{}{}: defer func(){<-a.videoSlots}()
	case <-r.Context().Done():return
	case <-wait.C: http.Error(w,"passive media busy",http.StatusServiceUnavailable);return
	}
	m,err:=a.openPassiveMedia(r.Context(),r.PathValue("id"),r.PathValue("file"),!strings.HasPrefix(r.URL.Path,"/recordings/"))
	if err!=nil {http.NotFound(w,r);return}
	defer m.close()
	w.Header().Set("Content-Type","video/mp4")
	w.Header().Set("Cache-Control","no-store")
	if strings.HasPrefix(r.URL.Path,"/recordings/") {
		st,err:=m.record.File.Stat()
		if err!=nil || m.record.Recheck(m.dir)!=nil {http.NotFound(w,r);return}
		http.ServeContent(w,r,m.record.CanonicalName,st.ModTime(),m.record.File)
		return
	}
	var b []byte
	if strings.Contains(r.URL.Path,"/init/") {
		if originalStream(r) {
			b=make([]byte,m.index.InitSize)
			_,err=m.reader.ReadAt(b,0)
		} else {
			b,err=m.index.WebInit(m.reader)
		}
	} else {
		q:=r.URL.Query()
		first,e1:=strconv.Atoi(q.Get("first"))
		last,e2:=strconv.Atoi(q.Get("last"))
		if e1!=nil || e2!=nil || first<0 || last<first || last>=len(m.index.Fragments) || (q.Get("key")!="0" && q.Get("key")!="1") {
			http.Error(w,"invalid piece",http.StatusBadRequest);return
		}
		cut:=m.index.CutWeb
		if originalStream(r) {cut=m.index.Cut}
		b,err=cut(m.reader,first,last,q.Get("key")=="1")
	}
	if err!=nil || m.record.Recheck(m.dir)!=nil {http.NotFound(w,r);return}
	if current,ok:=a.camera();!ok || current.ID!=r.PathValue("id") {http.NotFound(w,r);return}
	w.Header().Set("Content-Length",strconv.Itoa(len(b)))
	_,_=w.Write(b)
}

// Keep-only archive using the existing enrolled mTLS transfer protocol.
// There is deliberately no unlink, move, chmod, or retention path here.
func (a *PassiveAgent) archiveOne(ctx context.Context) error {
	cam,ok:=a.camera()
	if !ok || cam.Mobile==nil || !cam.Mobile.AutomaticArchive {return nil}
	if cam.Mobile.Retention!="keep" || cam.Mobile.ArchiveRecorderID=="" || len(cam.Mobile.ApprovedNetworks)==0 {return errors.New("passive archive requires keep policy and approved networks")}
	return a.transferPassive(ctx,cam)
}
