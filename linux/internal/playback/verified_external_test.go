package playback

import (
	"bytes"
	"context"
	"testing"
)

func TestExternalVerifiedIndexColdRead(t *testing.T){
	ctx:=context.Background()
	data:=SynthSegment(1200,1)
	if len(data)<=2*externalBlockSize{t.Fatal("fixture too small")}
	_,encoded,hashes,ix,err:=PrepareExternalIndex(ctx,bytes.NewReader(data),int64(len(data)))
	if err!=nil{t.Fatal(err)}
	r,err:=NewExternalBlockReader(ctx,bytes.NewReader(data[:externalBlockSize]),int64(len(data)),hashes)
	if err!=nil{t.Fatal(err)}
	got,err:=DecodeCompleteIndex(encoded,r,int64(len(data)))
	if err!=nil || len(got.Fragments)!=len(ix.Fragments){t.Fatal("cold index required full media",err)}
	changed:=bytes.Clone(data);changed[len(changed)-1]^=1
	r,err=NewExternalBlockReader(ctx,bytes.NewReader(changed),int64(len(data)),hashes)
	if err!=nil{t.Fatal(err)}
	var b [1]byte
	if _,err=r.ReadAt(b[:],int64(len(data)-1));err==nil{t.Fatal("modified block returned")}
}
