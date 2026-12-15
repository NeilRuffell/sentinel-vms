package recorder

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"sentinel-linux/internal/link"
	"sentinel-linux/internal/playback"
)

// ArchiveAdoptionReport is a point-in-time check, not a grant of ownership.
// VerifiedBytes counts logical media bytes, not reclaimable filesystem space.
type ArchiveAdoptionReport struct {
	Camera string `json:"camera"`
	Root string `json:"root"`
	Indexed int `json:"indexed"`
	Verified int `json:"verified"`
	Journaled int `json:"journaled,omitempty"`
	VerifiedBytes int64 `json:"verifiedBytes"`
	Unavailable int `json:"unavailable"`
	Unindexed int `json:"unindexed"`
	Conflicts int `json:"conflicts"`
	Rejected int `json:"rejected"`
	Missing int `json:"missing"`
	DiskFreeBytes uint64 `json:"diskFreeBytes"`
	DiskTotalBytes uint64 `json:"diskTotalBytes"`
	DiskKnown bool `json:"diskKnown"`
	Oldest string `json:"oldest,omitempty"`
	Newest string `json:"newest,omitempty"`
	Examples []string `json:"examples,omitempty"`
	Ready bool `json:"ready"`
	PartialReady bool `json:"partialReady"`
}

type archiveAdoptionEntry struct {
	id, name, rel, digest, dest string
	start, duration, size, mtime int64
	available, expired, collision bool
}

// PreviewArchiveAdoption uses a read-only DB connection, never OpenStore
// or NewStore (which migrate schemas). It starts no recorder or services.
func archiveAdoptionDBPath(dataDir, camera, base string)(string,error){
	if !cameraIDPattern.MatchString(camera) || !filepath.IsAbs(base) || filepath.Clean(base)!=base || base=="/" {
		return "",errors.New("invalid camera or archive root")
	}
	canonical,err:=filepath.EvalSymlinks(base)
	if err!=nil || canonical!=base{return "",errors.New("archive root missing or symlinked")}
	data,err:=filepath.Abs(dataDir)
	if err!=nil{return "",err}
	data,err=filepath.EvalSymlinks(data)
	if err!=nil{return "",err}
	if base==data || strings.HasPrefix(base,data+string(filepath.Separator)) || strings.HasPrefix(data,base+string(filepath.Separator)){
		return "",errors.New("archive root overlaps Sentinel data")
	}
	return filepath.Join(data,"sentinel.db"),nil
}

func PreviewArchiveAdoption(ctx context.Context, dataDir, camera, base string) (ArchiveAdoptionReport,error) {
	var report ArchiveAdoptionReport
	path,err:=archiveAdoptionDBPath(dataDir,camera,base)
	if err!=nil{return report,err}
	uri:=url.URL{Scheme:"file",Path:path}
	q:=uri.Query()
	q.Set("mode","ro")
	q.Add("_pragma","query_only(1)")
	q.Add("_pragma","busy_timeout(5000)")
	uri.RawQuery=q.Encode()
	db,err:=sql.Open("sqlite",uri.String())
	if err!=nil{return report,err}
	defer db.Close()
	return previewArchiveAdoption(ctx,db,camera,base,nil)
}

func previewArchiveAdoption(ctx context.Context, db *sql.DB, camera, base string, accept func(archiveAdoptionEntry) error) (ArchiveAdoptionReport,error) {
	report:=ArchiveAdoptionReport{Camera:camera,Root:base}
	var mobile bool
	if err:=db.QueryRowContext(ctx,`SELECT EXISTS(SELECT 1 FROM cameras WHERE id=? AND mobile_settings!='')`,camera).Scan(&mobile);err!=nil{return report,err}
	if !mobile{return report,errors.New("camera is not an existing mobile camera")}
	// Old installations have no managed flag. A read-only preview must not migrate them.
	journalFilter:=""
	cols,err:=db.QueryContext(ctx,"PRAGMA table_info(mobile_archives)")
	if err!=nil{return report,err}
	for cols.Next(){
		var cid,nn,pk int;var name,typ string;var dflt any
		if err=cols.Scan(&cid,&name,&typ,&nn,&dflt,&pk);err!=nil{cols.Close();return report,err}
		if name=="managed"{journalFilter=" AND j.managed=1"}
	}
	err=cols.Err();cols.Close();if err!=nil{return report,err}
	rows,err:=db.QueryContext(ctx,fmt.Sprintf(`SELECT m.id,m.name,e.relative_path,m.sha256,COALESCE(m.archive_recorder_id,''),m.start_ns,m.duration_ns,m.size,e.mtime_ns,e.available,m.expired,
 EXISTS(SELECT 1 FROM mobile_archives j WHERE (j.id=m.id OR (j.camera=m.camera_id AND j.name=m.name))%s)
 FROM mobile_external_archives e JOIN mobile_segments m ON m.camera_id=e.camera_id AND m.id=e.id
 WHERE e.camera_id=? AND e.root=? ORDER BY m.start_ns,m.id LIMIT 50001`,journalFilter),camera,base)
	if err!=nil{return report,err}
	entries:=map[string]archiveAdoptionEntry{}
	for rows.Next(){
		var p archiveAdoptionEntry
		if err=rows.Scan(&p.id,&p.name,&p.rel,&p.digest,&p.dest,&p.start,&p.duration,&p.size,&p.mtime,&p.available,&p.expired,&p.collision);err!=nil{
			rows.Close();return report,err
		}
		if _,ok:=entries[p.rel];ok{rows.Close();return report,errors.New("duplicate archive path")}
		entries[p.rel]=p
		if len(entries)>50000{rows.Close();return report,errors.New("archive preview limit exceeded")}
	}
	err=rows.Err();rows.Close()
	if err!=nil{return report,err}
	report.Indexed=len(entries)
	root,err:=os.OpenRoot(base)
	if err!=nil{return report,err}
	defer root.Close()
	var stat unix.Statfs_t
	if unix.Statfs(base,&stat)==nil && stat.Blocks>0{
		report.DiskKnown=true
		report.DiskFreeBytes=uint64(stat.Bavail)*uint64(stat.Bsize)
		report.DiskTotalBytes=uint64(stat.Blocks)*uint64(stat.Bsize)
	}
	example:=func(rel,reason string){
		if len(report.Examples)<12{report.Examples=append(report.Examples,fmt.Sprintf("%s: %s",rel,reason))}
	}
	seen:=map[string]bool{}
	var oldest,newest time.Time
	walked:=0
	slog.Info("archive adoption preview started", "indexed", report.Indexed)
	err=filepath.WalkDir(base,func(path string,d fs.DirEntry,walkErr error)error{
		if walkErr!=nil{return walkErr}
		if err:=ctx.Err();err!=nil{return err}
		if path==base{return nil}
		if d.IsDir(){
			if strings.HasPrefix(d.Name(),"."){return filepath.SkipDir}
			return nil
		}
		if !strings.HasSuffix(d.Name(),".mp4"){return nil}
		walked++
		if walked%100==0 { slog.Info("archive adoption preview progress", "walked", walked, "verified", report.Verified, "verifiedBytes", report.VerifiedBytes) }
		if walked>50000{return errors.New("archive preview scan limit exceeded")}
		rel,err:=filepath.Rel(base,path)
		if err!=nil{return err}
		p,indexed:=entries[rel]
		seen[rel]=true
		if !d.Type().IsRegular(){report.Rejected++;example(rel,"not a regular file");return nil}
		if !indexed{report.Unindexed++;example(rel,"not in the verified archive index");return nil}
		if !p.available{report.Unavailable++;example(rel,"index marks recording unavailable");return nil}
		if p.expired || p.dest!="local" || p.collision{
			report.Conflicts++;example(rel,"expired, other destination, or native journal collision");return nil
		}
		name,capture,err:=playback.ExternalCaptureName(d.Name(),nil)
		if err!=nil || name!=p.name || capture.UnixNano()!=p.start{
			report.Rejected++;example(rel,"capture identity mismatch");return nil
		}
		f,fi,err:=playback.OpenArchiveRecording(root,rel)
		if err!=nil{report.Rejected++;example(rel,"cannot open recording");return nil}
		defer f.Close()
		if fi.Size()!=p.size || fi.ModTime().UnixNano()!=p.mtime || time.Since(fi.ModTime())<time.Minute{
			report.Rejected++;example(rel,"size, mtime or completion age mismatch");return nil
		}
		digest,_,_,ix,err:=playback.PrepareExternalIndex(ctx,f,fi.Size())
		if ctx.Err()!=nil{return ctx.Err()}
		if err!=nil || digest!=p.digest || int64(ix.Duration())!=p.duration || !playback.ArchiveRecordingUnchanged(root,f,rel,fi){
			report.Rejected++;example(rel,"media verification failed");return nil
		}
		m:=link.MobileSegment{Name:name,ID:p.id,StartNS:p.start,DurationNS:p.duration,Size:p.size,Digest:digest,Fragments:ix.Fragments}
		if m.Validate(camera,time.Now())!=nil{
			report.Rejected++;example(rel,"invalid recording metadata");return nil
		}
		if accept!=nil {
			if err:=accept(p);err!=nil { report.Conflicts++;example(rel,"archive journal refused: "+err.Error());return nil }
			report.Journaled++
		}
		report.Verified++
		report.VerifiedBytes+=p.size
		if oldest.IsZero() || capture.Before(oldest){oldest=capture}
		if newest.IsZero() || capture.After(newest){newest=capture}
		return nil
	})
	if err!=nil{return report,err}
	for rel:=range entries{
		if !seen[rel]{report.Missing++;example(rel,"indexed file absent")}
	}
	if !oldest.IsZero(){report.Oldest=oldest.UTC().Format(time.RFC3339Nano);report.Newest=newest.UTC().Format(time.RFC3339Nano)}
	report.PartialReady=report.Verified>0 && report.DiskKnown
	report.Ready=report.Indexed>0 && report.Verified==report.Indexed && report.Unavailable==0 && report.Unindexed==0 && report.Conflicts==0 && report.Rejected==0 && report.Missing==0 && report.DiskKnown
	return report,nil
}
