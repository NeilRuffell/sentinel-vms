package server

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"sentinel-linux/internal/link"
	"sentinel-linux/internal/store"
	"sentinel-linux/internal/tasks"
)

// runMobileLongExport reuses the server-side mobile source reader and the
// existing long-export pipeline. The local recorder shares Store.DataDir
// in the all-role process; use its existing prepared-export/adopt paths.
func (s *Server) runMobileLongExport(ctx context.Context, job *exportJob, task *tasks.Handle, camera *store.Camera, p exportJobParams, watermark string) {
	fail := func(err error) {
		task.Fail(err)
		state := jobFailed
		if ctx.Err()!=nil || errors.Is(err,context.Canceled) { state=jobCanceled; err=errors.New("canceled") }
		job.set(func(){job.state,job.err,job.finishedAt=state,err.Error(),time.Now()})
		s.auditSystem(p.who,"Recordings","Long export failed",camera.Name+": "+err.Error())
	}
	dir:=filepath.Join(s.Store.DataDir(),"exports")
	if err:=os.MkdirAll(dir,0750);err!=nil {fail(err);return}
	token:=randomHex(16)
	prepared:=filepath.Join(dir,token+".mp4")
	a:=link.ExportArgs{CameraID:camera.ID,From:p.fromMs,To:p.toMs,Blur:p.opts.blur,Watermark:watermark,Prefer:p.opts.prefer()}
	f,_,res,err:=s.mobileCutWith(ctx,camera,a,false,prepared,func(done,total int){
		if total>0 {
			pct:=done*95/total
			task.Progress(pct)
			job.set(func(){job.progress=pct})
		}
	})
	if err!=nil {fail(err);return}
	f.Close()
	// Until finishExportJob succeeds, cancel/failure removes the prepared
	// file. Evidence adoption may already have moved it.
	keep:=false
	defer func(){if !keep {_=os.Remove(prepared)}}()
	if err:=ctx.Err();err!=nil {fail(err);return}
	st:=link.ExportLongStatus{Token:token,Size:res.Size,SHA256:res.SHA256,State:link.ExportLongDone}
	if err:=s.finishExportJob(ctx,job,store.LocalRecorderID,st,p);err!=nil {fail(err);return}
	keep=true
	task.Finish()
	job.set(func(){job.state,job.progress,job.finishedAt=jobDone,100,time.Now()})
}
