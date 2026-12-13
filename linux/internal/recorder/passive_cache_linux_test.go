package recorder

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"testing"
	"path/filepath"

	"sentinel-linux/internal/playback"
)

func TestPassiveVerifiedBlockCache(t *testing.T) {
	ctx:=context.Background()
	data:=playback.SynthSegment(400,1)
	sum:=sha256.Sum256(data)
	digest:=hex.EncodeToString(sum[:])
	store,err:=OpenStore(filepath.Join(t.TempDir(),"recorder.db"))
	if err!=nil {t.Fatal(err)}
	defer store.DB.Close()
	if _,err=store.DB.Exec(passiveSchema);err!=nil {t.Fatal(err)}
	var cache passivePlaybackCache
	e,err:=cache.get(ctx,store.DB,bytes.NewReader(data),"id",digest,int64(len(data)))
	if err!=nil {t.Fatal(err)}
	again,err:=cache.get(ctx,store.DB,bytes.NewReader(nil),"id",digest,int64(len(data)))
	if err!=nil || again!=e {t.Fatal("cache hit re-read source",err)}
	r:=&passiveBlockReader{ctx:ctx,source:bytes.NewReader(data),size:int64(len(data)),hashes:e.hashes,block:-1}
	if _,err:=e.index.WebInit(r);err!=nil {t.Fatal(err)}
	if _,err:=e.index.CutWeb(r,0,0,false);err!=nil {t.Fatal(err)}
	changed:=append([]byte(nil),data...)
	changed[len(changed)-1]^=1
	r=&passiveBlockReader{ctx:ctx,source:bytes.NewReader(changed),size:int64(len(data)),hashes:e.hashes,block:-1}
	var b [1]byte
	if _,err:=r.ReadAt(b[:],int64(len(data)-1));err==nil {t.Fatal("changed block served")}
	if _,err:=cache.get(ctx,store.DB,bytes.NewReader(changed),"other",digest,int64(len(data)));err==nil {t.Fatal("unverified cache entry")}
}

func TestPassivePersistedIndexAvoidsWholeFileRead(t *testing.T) {
	ctx:=context.Background()
	data:=playback.SynthSegment(1200,1)
	if len(data)<=2*passiveBlockSize {t.Fatal("fixture needs multiple blocks")}
	entry,err:=buildPassiveIndex(ctx,bytes.NewReader(data),int64(len(data)))
	if err!=nil {t.Fatal(err)}
	entry.id="persisted"
	path:=filepath.Join(t.TempDir(),"recorder.db")
	st,err:=OpenStore(path)
	if err!=nil {t.Fatal(err)}
	if _,err=st.DB.Exec(passiveSchema);err!=nil {st.DB.Close();t.Fatal(err)}
	if err=entry.save(ctx,st.DB);err!=nil {st.DB.Close();t.Fatal(err)}
	if err=st.DB.Close();err!=nil {t.Fatal(err)}
	st,err=OpenStore(path)
	if err!=nil {t.Fatal(err)}
	defer st.DB.Close()
	var cache passivePlaybackCache
	// Fresh in-memory cache after restart. Only the init block is readable.
	// A full recording scan would fail here.
	got,err:=cache.get(ctx,st.DB,bytes.NewReader(data[:passiveBlockSize]),entry.id,entry.digest,entry.size)
	if err!=nil {t.Fatal(err)}
	if len(got.index.Fragments)!=len(entry.index.Fragments) {t.Fatal("lost fragments")}
	r:=&passiveBlockReader{ctx:ctx,source:bytes.NewReader(data),size:got.size,hashes:got.hashes,block:-1}
	last:=len(got.index.Fragments)-1
	want,err:=entry.index.CutWeb(bytes.NewReader(data),last,last,false)
	if err!=nil {t.Fatal(err)}
	actual,err:=got.index.CutWeb(r,last,last,false)
	if err!=nil || !bytes.Equal(want,actual) {t.Fatal("restored index changed media",err)}
	changed:=append([]byte(nil),data...)
	changed[len(changed)-1]^=1
	r=&passiveBlockReader{ctx:ctx,source:bytes.NewReader(changed),size:got.size,hashes:got.hashes,block:-1}
	var b [1]byte
	if _,err=r.ReadAt(b[:],int64(len(changed)-1));err==nil {t.Fatal("changed block served after restart")}
}
