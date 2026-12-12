package recorder

import (
	"context"
	"errors"
	"database/sql"
	"log/slog"
	"time"

	"sentinel-linux/internal/link"
)

func (a *PassiveAgent) transferPassive(ctx context.Context,cam link.CameraConfig) error {
	up,ok:=a.rec.currentSink().(mobileUploader)
	if !ok {return nil}
	p:=cam.Mobile
	db:=a.rec.store.DB
	var id,name string
	err:=db.QueryRowContext(ctx,"SELECT id,name FROM onboard_files WHERE camera=? AND removed=0 AND committed=0 AND NOT EXISTS(SELECT 1 FROM outbox WHERE outbox.id='mobile:'||onboard_files.id) ORDER BY last_attempt,name LIMIT 1",cam.ID).Scan(&id,&name)
	if errors.Is(err,sql.ErrNoRows){return nil}
	if err!=nil{return err}
	if _,err=db.ExecContext(ctx,"UPDATE onboard_files SET last_attempt=? WHERE id=?",time.Now().UnixMilli(),id);err!=nil{return err}
	m,err:=a.openVerified(ctx,cam.ID,name)
	if err!=nil{return err}
	defer m.close()
	if m.id!=id{return errors.New("archive identity changed")}
	fingerprint:=p.Fingerprint()
	var offset int64
	var part []byte
	for ctx.Err()==nil {
		c,ok:=a.camera()
		if !ok || c.ID!=cam.ID || c.Mobile==nil || c.Mobile.Fingerprint()!=fingerprint {return errors.New("archive policy changed")}
		if err:=m.record.Recheck(m.dir);err!=nil{return err}
		request,cancel:=context.WithTimeout(ctx,2*time.Minute)
		progress,err:=up.UploadMobile(request,cam.ID,id,offset,part,p.ApprovedNetworks)
		cancel()
		if err!=nil{return err}
		if progress.Policy!=fingerprint{return errors.New("archive policy mismatch")}
		if progress.Committed!="" {
			if progress.Committed!=id || progress.Digest!=m.digest || progress.Offset!=m.size {return errors.New("invalid archive acknowledgment")}
			_,err=db.ExecContext(ctx,"UPDATE onboard_files SET committed=? WHERE id=? AND committed=0",time.Now().UnixMilli(),id)
			return err
		}
		if progress.Offset<0 || progress.Offset>=m.size || len(part)>0 && progress.Offset<=offset {return errors.New("invalid archive resume offset")}
		offset=progress.Offset
		part=make([]byte,min(int64(link.MobileChunk),m.size-offset))
		if _,err=m.record.File.ReadAt(part,offset);err!=nil{return err}
	}
	return ctx.Err()
}

func (a *PassiveAgent) runPassiveArchive(ctx context.Context){
	delay:=time.Second
	for ctx.Err()==nil{
		select{case <-ctx.Done():return;case <-time.After(delay):}
		err:=a.archiveOne(ctx)
		a.rec.archivePaused.Store(err!=nil)
		if err!=nil{
			slog.Warn("passive archive paused; original retained")
			delay=min(max(2*delay,2*time.Second),time.Minute)
		}else{
			delay=3*time.Second
		}
	}
}
