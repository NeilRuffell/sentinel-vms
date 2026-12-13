package recorder

// PassiveAgent is the external MediaMTX integration. It deliberately does not
// call Recorder.ApplyConfig, Recorder.Run, Recorder.Command or media.Supervisor.
// Recorder supplies only the existing ledger, durable outbox and token keys.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"sentinel-linux/internal/link"
	"sentinel-linux/internal/playback"
	"sentinel-linux/internal/videotoken"
)

const passiveSchema = `
CREATE TABLE IF NOT EXISTS passive_binding (
 singleton INTEGER PRIMARY KEY CHECK(singleton=1), source_dir TEXT NOT NULL,
 source_zone TEXT NOT NULL, server_id TEXT NOT NULL, camera TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS passive_files (
 id TEXT PRIMARY KEY, source_name TEXT NOT NULL, mtime_ns INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS passive_playback_index (
 id TEXT PRIMARY KEY, digest TEXT NOT NULL, size INTEGER NOT NULL,
 hashes BLOB NOT NULL, idx BLOB NOT NULL
);
`

type PassiveAgent struct {
	rec *Recorder
	source string
	loc *time.Location
	scanMu sync.Mutex
	videoSlots chan struct{}
	live *passiveLive // configured locally before Run or Video
	whep *passiveLive
	whepICEPort int
	playbackCache passivePlaybackCache
	lastInventory map[string]bool
	lastInventoryAt time.Time
	lastInventoryCamera string
}

func OpenPassiveAgent(data, source, zone, serverID, version string) (*PassiveAgent, error) {
	data, source, err := ValidatePassivePaths(data, source)
	if err != nil {
		return nil, err
	}
	if serverID == "" {
		return nil, errors.New("agent requires enrolled identity")
	}
	var loc *time.Location
	if zone != "" {
		loc, err = time.LoadLocation(zone)
		if err != nil {
			return nil, err
		}
	}
	st, err := OpenStore(filepath.Join(data, "recorder.db"))
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() { if !ok { st.DB.Close() } }()
	if _, err := st.DB.Exec(passiveSchema); err != nil {
		return nil, err
	}
	if _, err := st.DB.Exec("INSERT OR IGNORE INTO passive_binding(singleton,source_dir,source_zone,server_id) VALUES(1,?,?,?)", source, zone, serverID); err != nil {
		return nil, err
	}
	var savedSource, savedZone, savedID string
	if err := st.DB.QueryRow("SELECT source_dir,source_zone,server_id FROM passive_binding WHERE singleton=1").Scan(&savedSource,&savedZone,&savedID); err != nil {
		return nil, err
	}
	if savedSource != source || savedZone != zone || savedID != serverID {
		return nil, errors.New("agent identity/source configuration differs from durable binding")
	}
	r := New(data, nil, st, version, "off")
	r.ServerID = serverID
	ok = true
	return &PassiveAgent{rec:r, source:source, loc:loc, videoSlots:make(chan struct{},2)}, nil
}

func (a *PassiveAgent) Close() error { return a.rec.store.DB.Close() }
func (a *PassiveAgent) Attach(s link.Sink) { a.rec.Attach(s) }
func (a *PassiveAgent) Replay(ctx context.Context) { if _,ok:=a.camera();ok {a.rec.Replay(ctx)} }
func (a *PassiveAgent) VideoTokens() *videotoken.Verifier { return a.rec.VideoTokens() }

func (a *PassiveAgent) ApplyConfig(ctx context.Context, s link.Snapshot) (link.Applied,error) {
	out := link.Applied{Rev:s.Rev}
	r := a.rec
	r.cfgMu.Lock()
	defer r.cfgMu.Unlock()
	// Clear the active camera on an invalid or revoked assignment. The local
	// source binding is permanent, even if the management camera is deleted.
	r.cfg = link.Snapshot{}
	r.cams = nil
	r.tokens = nil
	if len(s.Cameras)>1 {
		return out, errors.New("passive agent supports one mobile camera")
	}
	if len(s.Cameras)==1 {
		c := s.Cameras[0]
		if !c.Onboard || c.Mobile==nil || !cameraIDPattern.MatchString(c.ID) ||
			c.Source==link.SourcePhone || c.ImportedRecordingsPath!="" || c.RecordingMode!=link.RecordContinuous {
			return out, errors.New("incompatible passive mobile assignment")
		}
		res, err := r.store.DB.ExecContext(ctx,"UPDATE passive_binding SET camera=? WHERE singleton=1 AND (camera='' OR camera=?)",c.ID,c.ID)
		if err!=nil { return out,err }
		if n,err:=res.RowsAffected(); err!=nil || n!=1 { return out,errors.New("agent source already bound to another camera") }
		// Only identity and archive policy cross into the passive worker. No
		// stream URL, camera control, storage path, or detection setting does.
		safe := link.CameraConfig{ID:c.ID, Onboard:true, Mobile:c.Mobile, RecordingMode:link.RecordContinuous}
		r.cams = map[string]link.CameraConfig{c.ID:safe}
		r.cfg.Cameras = []link.CameraConfig{safe}
		if c.Mobile.Retention!="keep" {
			out.Errors=map[string]string{c.ID:"passive agent supports keep retention only; archive paused"}
		}
	}
	r.cfg.Rev=s.Rev
	r.tokens=r.tokenVerifier(s.VideoTokenKeys)
	return out,nil
}

func (a *PassiveAgent) camera() (link.CameraConfig,bool) {
	cfg:=a.rec.config()
	if len(cfg.Cameras)!=1 { return link.CameraConfig{},false }
	return cfg.Cameras[0],true
}

func (a *PassiveAgent) Status() link.ServerStatus {
	r:=a.rec
	cfg:=r.config()
	out:=link.ServerStatus{ServerID:r.ServerID,Version:r.Version,Time:time.Now().UnixMilli(),ConfigRev:cfg.Rev,
		Capabilities:link.Capabilities{Onboard:true},Cameras:map[string]link.CameraStatus{}}
	if a.whep!=nil {out.Capabilities.WebRTC=link.WebRTCStatus{Enabled:true,ICEPort:a.whepICEPort}}
	if len(cfg.Cameras)==1 {
		cam:=cfg.Cameras[0]
		// Only actual on-demand live responses establish readiness; never
		// poll the upstream just to report status.
		out.Cameras[cam.ID]=a.passiveLiveStatus()
		h:=link.ArchiveHealth{Paused:r.archivePaused.Load()}
		if err:=r.store.DB.QueryRow("SELECT COALESCE(SUM(committed=0 AND removed=0),0),COALESCE(MAX(committed),0) FROM onboard_files WHERE camera=?",cam.ID).Scan(&h.Backlog,&h.LastCommit);err==nil {
			out.Archive=&h
		}
	}
	return out
}

func (a *PassiveAgent) Command(_ context.Context,c link.Command)(link.Result,error) {
	return link.Fail(c,link.CodeUnavailable,"passive agent does not execute recording or camera-control commands"),nil
}

func (a *PassiveAgent) openSource() (*os.File,error) {
	fd,err:=syscall.Open(a.source,syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC,0)
	if err!=nil { return nil,err }
	return os.NewFile(uintptr(fd),a.source),nil
}

// Reconcile on reconnect and after missed completion notifications. No video
// without a marker is registered. Normal discovery uses the marker watcher.
func (a *PassiveAgent) ReconcileMobile(ctx context.Context) {a.reconcile(ctx,true)}

func (a *PassiveAgent) reconcile(ctx context.Context, force bool) {
	if !a.scanMu.TryLock() { return }
	defer a.scanMu.Unlock()
	cam,ok:=a.camera()
	if !ok { return }
	dir,err:=a.openSource()
	if err!=nil { return }
	defer dir.Close()
	entries,err:=dir.ReadDir(50001)
	if (err!=nil && !errors.Is(err,io.EOF)) || len(entries)>50000 {
		slog.Warn("passive inventory listing unavailable or exceeds limit")
		return
	}
	available:=map[string]bool{}
	for _,e:=range entries {
		if ctx.Err()!=nil { return }
		if !strings.HasSuffix(e.Name(),".mp4.complete") || !e.Type().IsRegular() { continue }
		name:=strings.TrimSuffix(e.Name(),".complete")
		id,err:=a.register(ctx,cam.ID,dir,name)
		if err==nil { available[id]=true }
	}
	a.Replay(ctx)
	if a.rec.Pending()!=0 { return }
	sink:=a.rec.currentSink()
	if sink==nil { return }
	if current,ok:=a.camera();!ok || current.ID!=cam.ID { return }
	inv:=link.MobileInventory{Entries:map[string]bool{}}
	rows,err:=a.rec.store.DB.QueryContext(ctx,"SELECT id FROM onboard_files WHERE camera=? AND removed=0 LIMIT 50001",cam.ID)
	if err!=nil { return }
	for rows.Next() {
		var id string
		if rows.Scan(&id)!=nil || len(inv.Entries)>=50000 { rows.Close();return }
		inv.Entries[id]=available[id]
	}
	err=rows.Err()
	rows.Close()
	if err!=nil || len(inv.Entries)==0 { return }
	if !force && a.lastInventoryCamera==cam.ID && maps.Equal(a.lastInventory,inv.Entries) && time.Since(a.lastInventoryAt)<5*time.Minute {return}
	if err:=a.rec.store.DB.QueryRowContext(ctx,"INSERT INTO onboard_revisions(camera,revision) VALUES(?,1) ON CONFLICT(camera) DO UPDATE SET revision=revision+1 RETURNING revision",cam.ID).Scan(&inv.Revision);err!=nil { return }
	if err:=sink.Event(ctx,link.Event{ID:link.NewID(),ServerID:a.rec.ServerID,CameraID:cam.ID,Type:link.EventMobileInventory,Inventory:&inv,Time:time.Now().UnixMilli()});err!=nil {
		slog.Warn("passive inventory refresh deferred")
	} else {
		a.lastInventory=inv.Entries
		a.lastInventoryCamera=cam.ID
		a.lastInventoryAt=time.Now()
	}
}

func (a *PassiveAgent) register(ctx context.Context,camera string,dir *os.File,name string)(string,error) {
	f,err:=playback.OpenExternalRecording(dir,name,a.loc)
	if err!=nil { return "",err }
	defer f.File.Close()
	st,err:=f.File.Stat()
	if err!=nil { return "",err }
	db:=a.rec.store.DB
	var oldID,oldDigest,oldSource string
	var oldSize,oldMtime int64
	var prepared bool
	err=db.QueryRowContext(ctx,"SELECT f.id,f.digest,f.size,p.source_name,p.mtime_ns,EXISTS(SELECT 1 FROM passive_playback_index i WHERE i.id=f.id AND i.digest=f.digest AND i.size=f.size) FROM onboard_files f JOIN passive_files p ON p.id=f.id WHERE f.camera=? AND f.name=? AND f.removed=0",camera,f.CanonicalName).Scan(&oldID,&oldDigest,&oldSize,&oldSource,&oldMtime,&prepared)
	if err!=nil && !errors.Is(err,sql.ErrNoRows) { return "",err }
	if err==nil {
		if oldSource!=name || oldSize!=st.Size() { return "",errors.New("external identity conflict") }
		if oldMtime==st.ModTime().UnixNano() && prepared {
			return oldID,f.Recheck(dir)
		}
	}
	entry,err:=buildPassiveIndex(ctx,f.File,st.Size())
	if err!=nil { return "",err }
	ix,digest:=entry.index,entry.digest
	if ix.Duration()<=0 || ix.Duration()>24*time.Hour {
		return "",errors.New("invalid completed external fMP4")
	}
	if err:=f.Recheck(dir);err!=nil { return "",err }
	m:=link.MobileSegment{Name:f.CanonicalName,StartNS:f.Start.UnixNano(),DurationNS:int64(ix.Duration()),Size:st.Size(),Digest:digest,Fragments:ix.Fragments}
	m.ID=m.Identity(camera)
	entry.id=m.ID
	r:=a.rec
	r.cfgMu.RLock()
	defer r.cfgMu.RUnlock()
	if _,ok:=r.cams[camera];!ok { return "",errors.New("passive assignment changed") }
	if oldID!="" {
		if oldID!=m.ID || oldDigest!=digest { return "",errors.New("external recording changed") }
		tx,err:=db.BeginTx(ctx,nil)
		if err!=nil { return "",err }
		defer tx.Rollback()
		if err=entry.save(ctx,tx);err!=nil { return "",err }
		if _,err=tx.ExecContext(ctx,"UPDATE passive_files SET mtime_ns=? WHERE id=?",st.ModTime().UnixNano(),oldID);err!=nil { return "",err }
		return oldID,tx.Commit()
	}
	msg:=link.Event{ID:"mobile:"+m.ID,Type:link.EventMobileSegment,ServerID:r.ServerID,CameraID:camera,Time:time.Now().UnixMilli(),Mobile:&m}
	body,err:=json.Marshal(msg)
	if err!=nil { return "",err }
	tx,err:=db.BeginTx(ctx,nil)
	if err!=nil { return "",err }
	defer tx.Rollback()
	if _,err=tx.ExecContext(ctx,"INSERT INTO onboard_files(id,camera,name,size,digest) VALUES(?,?,?,?,?)",m.ID,camera,m.Name,m.Size,m.Digest);err!=nil { return "",err }
	if _,err=tx.ExecContext(ctx,"INSERT INTO passive_files(id,source_name,mtime_ns) VALUES(?,?,?)",m.ID,name,st.ModTime().UnixNano());err!=nil { return "",err }
	if err=entry.save(ctx,tx);err!=nil { return "",err }
	if _,err=tx.ExecContext(ctx,"INSERT INTO outbox(id,created_at,body) VALUES(?,?,?)",msg.ID,time.Now().Unix(),string(body));err!=nil { return "",err }
	return m.ID,tx.Commit()
}

// Run has no camera, recorder, detector, retention, or MediaMTX workers.
func (a *PassiveAgent) Run(ctx context.Context) {
	var workers sync.WaitGroup
	workers.Add(2)
	go func(){defer workers.Done();a.runPassiveArchive(ctx)}()
	go func(){defer workers.Done();a.watchMarkers(ctx)}()
	defer workers.Wait()
	scan:=time.NewTicker(time.Minute)
	assignment:=time.NewTicker(time.Second)
	defer assignment.Stop()
	lastCamera:=""
	defer scan.Stop()
	status:=time.NewTicker(15*time.Second)
	defer status.Stop()
	a.ReconcileMobile(ctx)
	for {
		select {
		case <-ctx.Done(): return
		case <-scan.C: a.reconcile(ctx,false)
		case <-assignment.C:
			cam,ok:=a.camera()
			if !ok {lastCamera="";continue}
			if lastCamera!=cam.ID {a.ReconcileMobile(ctx);lastCamera=cam.ID}
		case <-status.C:
			if sink:=a.rec.currentSink();sink!=nil { sink.Status(a.Status()) }
		}
	}
}

var _ link.Recorder=(*PassiveAgent)(nil)
