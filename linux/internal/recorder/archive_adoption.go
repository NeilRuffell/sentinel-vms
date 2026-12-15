package recorder

import (
    "context"
    "database/sql"
    "errors"
    "net/url"
    "os"
    "time"
)

// AdoptArchive registers only independently authenticated external recordings
// in the existing recorder journal. managed=0 is a hard deletion boundary:
// no automatic retention, disk-pressure sweep, or native upload publication
// may remove or replace imported files. Source playback remains external.
// Files and paths are never modified or relocated by this operation.
func AdoptArchive(ctx context.Context, dataDir, camera, base string) (ArchiveAdoptionReport, error) {
    var report ArchiveAdoptionReport
    dbPath, err := archiveAdoptionDBPath(dataDir,camera,base)
    if err!=nil{return report,err}
    fi,err:=os.Stat(dbPath)
    if err!=nil{return report,err}
    if !fi.Mode().IsRegular(){return report,errors.New("Sentinel database is not a regular file")}
    u:=url.URL{Scheme:"file",Path:dbPath}
    q:=u.Query()
    q.Set("mode","rw")
    q.Add("_pragma","busy_timeout(5000)")
    u.RawQuery=q.Encode()
    db,err:=sql.Open("sqlite",u.String())
    if err!=nil{return report,err}
    defer db.Close()
    db.SetMaxOpenConns(1)
    if err:=ensureArchiveDeletionColumn(db);err!=nil{return report,err}
    // The actual source must be checked immediately before each journal
    // registration. Do not infer ownership from the earlier dry-run.
    return previewArchiveAdoption(ctx,db,camera,base,func(p archiveAdoptionEntry)error{
        res,err:=db.ExecContext(ctx,`INSERT INTO mobile_archives(id,camera,name,committed,managed)
          SELECT m.id,m.camera_id,m.name,?,0
          FROM mobile_segments m JOIN mobile_external_archives e ON e.camera_id=m.camera_id AND e.id=m.id
          WHERE m.camera_id=? AND m.id=? AND m.name=? AND m.start_ns=? AND m.duration_ns=? 
            AND m.sha256=? AND m.size=? AND m.low=0 AND m.expired=0
            AND m.archive_recorder_id='local' AND e.root=? AND e.relative_path=?
            AND e.mtime_ns=? AND e.available=1
          ON CONFLICT(id) DO UPDATE SET id=excluded.id
          WHERE mobile_archives.camera=excluded.camera AND mobile_archives.name=excluded.name
            AND mobile_archives.expired=0 AND mobile_archives.managed=0`,
          time.Now().Unix(),camera,p.id,p.name,p.start,p.duration,p.digest,p.size,base,p.rel,p.mtime)
        if err!=nil{return err}
        n,err:=res.RowsAffected()
        if err!=nil{return err}
        if n!=1{return errors.New("archive registration changed or conflicts with journal")}
        return nil
    })
}
