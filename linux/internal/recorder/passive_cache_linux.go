package recorder

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"log/slog"
	"time"
	"encoding/hex"
	"errors"
	"io"
	"sync"

	"sentinel-linux/internal/playback"
)

const passiveBlockSize = 1 << 20
const passiveCacheEntries = 8

// The agent persists the native index and authenticated block hashes at
// registration. No video bytes or open files are retained in this cache.
type passiveCacheEntry struct {
	id, digest string
	size int64
	hashes [][sha256.Size]byte
	index *playback.Index
	encoded []byte
}

type passivePlaybackCache struct {
	mu sync.Mutex
	entries []*passiveCacheEntry
}

type passiveIndexWriter interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func buildPassiveIndex(ctx context.Context, source io.ReaderAt, size int64) (*passiveCacheEntry, error) {
	if size <= 0 || size > 32<<30 { return nil, errors.New("invalid recording size") }
	e := &passiveCacheEntry{size:size}
	h := sha256.New()
	buf := make([]byte, passiveBlockSize)
	for off := int64(0); off < size; {
		if err := ctx.Err(); err != nil { return nil, err }
		n := int(min(int64(len(buf)), size-off))
		if _, err := source.ReadAt(buf[:n], off); err != nil { return nil, err }
		h.Write(buf[:n])
		e.hashes = append(e.hashes, sha256.Sum256(buf[:n]))
		off += int64(n)
	}
	e.digest = hex.EncodeToString(h.Sum(nil))
	r := &passiveBlockReader{ctx:ctx, source:source, size:size, hashes:e.hashes, block:-1}
	ix, err := playback.ReadIndex(r, size)
	if err != nil || !ix.Complete(size) || !playback.ValidInventoryIndex(ix.Fragments, size, ix.Duration()) {
		return nil, errors.New("external recording incomplete")
	}
	e.index = ix
	e.encoded, err = playback.EncodeCompleteIndex(ix, r, size)
	if err != nil { return nil, err }
	return e, nil
}

func (e *passiveCacheEntry) save(ctx context.Context, db passiveIndexWriter) error {
	hashes := make([]byte, 0, len(e.hashes)*sha256.Size)
	for _, h := range e.hashes { hashes = append(hashes, h[:]...) }
	_, err := db.ExecContext(ctx, `INSERT INTO passive_playback_index(id,digest,size,hashes,idx)
	 VALUES(?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET digest=excluded.digest,size=excluded.size,hashes=excluded.hashes,idx=excluded.idx`,
		e.id, e.digest, e.size, hashes, e.encoded)
	return err
}

func loadPassiveIndex(ctx context.Context, db *sql.DB, source io.ReaderAt, id, digest string, size int64) (*passiveCacheEntry, error) {
	if size <= 0 || size > 32<<30 { return nil, errors.New("invalid recording size") }
	var hashes, encoded []byte
	err := db.QueryRowContext(ctx, "SELECT hashes,idx FROM passive_playback_index WHERE id=? AND digest=? AND size=?", id, digest, size).Scan(&hashes, &encoded)
	if err != nil { return nil, err }
	count := int((size+passiveBlockSize-1)/passiveBlockSize)
	if len(hashes) != count*sha256.Size { return nil, errors.New("invalid passive block hashes") }
	e := &passiveCacheEntry{id:id, digest:digest, size:size, hashes:make([][sha256.Size]byte, count)}
	for i := range e.hashes { copy(e.hashes[i][:], hashes[i*sha256.Size:(i+1)*sha256.Size]) }
	r := &passiveBlockReader{ctx:ctx, source:source, size:size, hashes:e.hashes, block:-1}
	e.index, err = playback.DecodeCompleteIndex(encoded, r, size)
	if err != nil { return nil, err }
	return e, nil
}

func (c *passivePlaybackCache) get(ctx context.Context, db *sql.DB, source io.ReaderAt, id,digest string,size int64)(*passiveCacheEntry,error) {
	if err := ctx.Err(); err != nil { return nil, err }
	c.mu.Lock()
	for i,e := range c.entries {
		if e.id==id && e.digest==digest && e.size==size {
			copy(c.entries[1:i+1],c.entries[:i])
			c.entries[0]=e
			c.mu.Unlock()
			return e,nil
		}
	}
	c.mu.Unlock()
	// Never hold the cache mutex during database or media I/O.
	e, err := loadPassiveIndex(ctx, db, source, id, digest, size)
	if errors.Is(err, sql.ErrNoRows) {
		// An upgraded installation may expose a legacy entry before its
		// reconciliation pass. Verify and persist it once, never on a hit.
		started := time.Now()
		e, err = buildPassiveIndex(ctx, source, size)
		if err != nil { return nil, err }
		if e.digest != digest { return nil, errors.New("external recording digest changed") }
		e.id = id
		if err = e.save(ctx, db); err != nil { return nil, err }
		slog.Info("passive legacy playback index prepared", "elapsed", time.Since(started))
	}
	if err != nil { return nil, err }
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, existing := range c.entries {
		if existing.id==id && existing.digest==digest && existing.size==size { return existing,nil }
	}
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
