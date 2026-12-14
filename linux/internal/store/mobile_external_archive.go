package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"sentinel-linux/internal/link"
)

// RegisterExternalMobileArchive records a locally verified, read-only source.
// It does not adopt the file into the recorder's managed deletion journal.
// The caller must already have opened and authenticated the configured source.
func (s *Store) RegisterExternalMobileArchive(ctx context.Context, camera, root, rel string, mtimeNS int64, m link.MobileSegment, encoded, hashes []byte) (string, bool, error) {
	if err := m.Validate(camera, time.Now()); err != nil {
		return "", false, err
	}
	raw,err:=json.Marshal(m.Fragments)
	if err!=nil {return "",false,err}
	tx,err:=s.DB.BeginTx(ctx,nil)
	if err!=nil {return "",false,err}
	defer tx.Rollback()
	var existingID,dest string
	var expired,external bool
	err=tx.QueryRowContext(ctx,`SELECT m.id,COALESCE(m.archive_recorder_id,''),m.expired,EXISTS(SELECT 1 FROM mobile_external_archives e WHERE e.camera_id=m.camera_id AND e.id=m.id) FROM mobile_segments m WHERE m.camera_id=? AND m.name=? AND m.low=0`,camera,m.Name).Scan(&existingID,&dest,&expired,&external)
	if err!=nil && !errors.Is(err,sql.ErrNoRows) {return "",false,err}
	if err==nil {
		if existingID!=m.ID || expired {return "",false,errors.New("conflicting or expired mobile identity")}
		if dest!="" && !external {return "",false,nil} // keep an existing managed archive
		if external && dest!=LocalRecorderID {return "",false,errors.New("external archive destination changed")}
	}
	res,err:=tx.ExecContext(ctx,`INSERT INTO mobile_segments(camera_id,id,name,fragments,start_ns,duration_ns,size,sha256,low,onboard,missing,archive_recorder_id,committed_at)
 SELECT c.id,?,?,?,?,?,?,?,0,0,1,?,? FROM cameras c WHERE c.id=? AND c.mobile_settings!=''
 ON CONFLICT(camera_id,id) DO UPDATE SET archive_recorder_id=excluded.archive_recorder_id,committed_at=COALESCE(mobile_segments.committed_at,excluded.committed_at)
 WHERE mobile_segments.expired=0 AND mobile_segments.name=excluded.name AND mobile_segments.fragments=excluded.fragments AND mobile_segments.start_ns=excluded.start_ns AND mobile_segments.duration_ns=excluded.duration_ns AND mobile_segments.size=excluded.size AND mobile_segments.sha256=excluded.sha256 AND mobile_segments.low=0`,m.ID,m.Name,raw,m.StartNS,m.DurationNS,m.Size,m.Digest,LocalRecorderID,time.Now().UnixMilli(),camera)
	if err!=nil {return "",false,err}
	if n,e:=res.RowsAffected();e!=nil || n!=1{return "",false,errors.New("archive metadata conflict")}
	res,err=tx.ExecContext(ctx,`INSERT INTO mobile_external_archives(camera_id,id,root,relative_path,mtime_ns,idx,hashes,available) VALUES(?,?,?,?,?,?,?,1)
 ON CONFLICT(camera_id,id) DO UPDATE SET mtime_ns=excluded.mtime_ns,idx=excluded.idx,hashes=excluded.hashes,available=1
 WHERE root=excluded.root AND relative_path=excluded.relative_path`,camera,m.ID,root,rel,mtimeNS,encoded,hashes)
	if err!=nil {return "",false,err}
	if n,e:=res.RowsAffected();e!=nil || n!=1{return "",false,errors.New("archive path conflict")}
	if err=tx.Commit();err!=nil{return "",false,err}
	return m.ID,true,nil
}
