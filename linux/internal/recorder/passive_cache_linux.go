package recorder

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"sync"

	"sentinel-linux/internal/playback"
)

const passiveBlockSize = 1 << 20
const passiveCacheEntries = 8

// Only indexes and authenticated block hashes are retained, never video bytes
// or open files. A cache entry is published only after the whole digest has
// matched the durable inventory. Each requested block is then independently
// verified against that entry before any bytes can reach the remuxer.
type passiveCacheEntry struct {
	id, digest string
	size int64
	hashes [][sha256.Size]byte
	index *playback.Index
}

type passivePlaybackCache struct {
	mu sync.Mutex
	entries []*passiveCacheEntry
}

func (c *passivePlaybackCache) get(ctx context.Context, source io.ReaderAt, id,digest string,size int64)(*passiveCacheEntry,error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err:=ctx.Err();err!=nil {return nil,err}
	for i,e:=range c.entries {
		if e.id==id && e.digest==digest && e.size==size {
			copy(c.entries[1:i+1],c.entries[:i])
			c.entries[0]=e
			return e,nil
		}
	}
	if size<=0 || size>32<<30 {return nil,errors.New("invalid recording size")}
	e:=&passiveCacheEntry{id:id,digest:digest,size:size}
	h:=sha256.New()
	buf:=make([]byte,passiveBlockSize)
	for off:=int64(0);off<size; {
		if err:=ctx.Err();err!=nil {return nil,err}
		n:=int(min(int64(len(buf)),size-off))
		if _,err:=source.ReadAt(buf[:n],off);err!=nil {return nil,err}
		h.Write(buf[:n])
		e.hashes=append(e.hashes,sha256.Sum256(buf[:n]))
		off+=int64(n)
	}
	if hex.EncodeToString(h.Sum(nil))!=digest {return nil,errors.New("external recording digest changed")}
	r:=&passiveBlockReader{ctx:ctx,source:source,size:size,hashes:e.hashes,block:-1}
	ix,err:=playback.ReadIndex(r,size)
	if err!=nil || !ix.Complete(size) || !playback.ValidInventoryIndex(ix.Fragments,size,ix.Duration()) {return nil,errors.New("external recording incomplete")}
	e.index=ix
	c.entries=append([]*passiveCacheEntry{e},c.entries...)
	if len(c.entries)>passiveCacheEntries {c.entries=c.entries[:passiveCacheEntries]}
	return e,nil
}

// Per-request verified reader. It holds at most one block, and only copies
// bytes after checking their hash. A changed file with restored timestamps
// cannot deliver altered bytes even on FAT filesystems.
type passiveBlockReader struct {
	ctx context.Context
	source io.ReaderAt
	size int64
	hashes [][sha256.Size]byte
	block int64
	buf []byte
}

func (r *passiveBlockReader) ReadAt(p []byte,off int64)(int,error) {
	if off<0 {return 0,errors.New("negative recording offset")}
	n:=0
	for len(p)>0 && off<r.size {
		if err:=r.ctx.Err();err!=nil {return n,err}
		block:=off/passiveBlockSize
		if block>=int64(len(r.hashes)) {return n,errors.New("unverified recording block")}
		if r.block!=block {
			r.block=-1
			start:=block*passiveBlockSize
			length:=int(min(int64(passiveBlockSize),r.size-start))
			if cap(r.buf)<length {r.buf=make([]byte,length)} else {r.buf=r.buf[:length]}
			if _,err:=r.source.ReadAt(r.buf,start);err!=nil {return n,err}
			if sha256.Sum256(r.buf)!=r.hashes[block] {return n,errors.New("external recording block changed")}
			r.block=block
		}
		k:=copy(p,r.buf[int(off%passiveBlockSize):])
		p=p[k:]
		off+=int64(k)
		n+=k
	}
	if len(p)>0 {return n,io.EOF}
	return n,nil
}
