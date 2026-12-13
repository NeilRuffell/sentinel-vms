package recorder

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"sentinel-linux/internal/playback"
)

func TestPassiveVerifiedBlockCache(t *testing.T) {
	ctx:=context.Background()
	data:=playback.SynthSegment(400,1)
	sum:=sha256.Sum256(data)
	digest:=hex.EncodeToString(sum[:])
	var cache passivePlaybackCache
	e,err:=cache.get(ctx,bytes.NewReader(data),"id",digest,int64(len(data)))
	if err!=nil {t.Fatal(err)}
	again,err:=cache.get(ctx,bytes.NewReader(nil),"id",digest,int64(len(data)))
	if err!=nil || again!=e {t.Fatal("cache hit re-read source",err)}
	r:=&passiveBlockReader{ctx:ctx,source:bytes.NewReader(data),size:int64(len(data)),hashes:e.hashes,block:-1}
	if _,err:=e.index.WebInit(r);err!=nil {t.Fatal(err)}
	if _,err:=e.index.CutWeb(r,0,0,false);err!=nil {t.Fatal(err)}
	changed:=append([]byte(nil),data...)
	changed[len(changed)-1]^=1
	r=&passiveBlockReader{ctx:ctx,source:bytes.NewReader(changed),size:int64(len(data)),hashes:e.hashes,block:-1}
	var b [1]byte
	if _,err:=r.ReadAt(b[:],int64(len(data)-1));err==nil {t.Fatal("changed block served")}
	if _,err:=cache.get(ctx,bytes.NewReader(changed),"other",digest,int64(len(data)));err==nil {t.Fatal("unverified cache entry")}
}
