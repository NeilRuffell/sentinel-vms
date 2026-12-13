package playback

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
)

const externalBlockSize = 1 << 20

// PrepareExternalIndex authenticates one finished local recording. It stores
// only index metadata and hashes; never a second copy of the video.
func PrepareExternalIndex(ctx context.Context, src io.ReaderAt, size int64) (digest string, encoded, hashes []byte, ix *Index, err error) {
	if size <= 0 || size > 32<<30 { return "", nil, nil, nil, errors.New("invalid external recording size") }
	h := sha256.New()
	buf := make([]byte, externalBlockSize)
	for off := int64(0); off < size; {
		if err = ctx.Err(); err != nil { return }
		n := int(min(int64(len(buf)), size-off))
		if _, err = src.ReadAt(buf[:n], off); err != nil { return }
		h.Write(buf[:n])
		sum := sha256.Sum256(buf[:n])
		hashes = append(hashes, sum[:]...)
		off += int64(n)
	}
	digest = hex.EncodeToString(h.Sum(nil))
	r, err := NewExternalBlockReader(ctx, src, size, hashes)
	if err != nil { return "", nil, nil, nil, err }
	ix, err = ReadIndex(r, size)
	if err != nil || !ix.Complete(size) || !ValidInventoryIndex(ix.Fragments, size, ix.Duration()) {
		return "", nil, nil, nil, errors.New("incomplete or invalid external fMP4")
	}
	encoded, err = EncodeCompleteIndex(ix, r, size)
	return
}

// ExternalBlockReader authenticates each requested block before returning
// any bytes. It keeps only one block in memory and is request-local.
type ExternalBlockReader struct {
	ctx context.Context
	src io.ReaderAt
	size int64
	hashes []byte
	block int64
	buf []byte
}

func NewExternalBlockReader(ctx context.Context, src io.ReaderAt, size int64, hashes []byte) (*ExternalBlockReader, error) {
	if size <= 0 || size > 32<<30 || int64(len(hashes)) != ((size+externalBlockSize-1)/externalBlockSize)*sha256.Size {
		return nil, errors.New("invalid external block table")
	}
	return &ExternalBlockReader{ctx:ctx, src:src, size:size, hashes:hashes, block:-1}, nil
}

func (r *ExternalBlockReader) ReadAt(p []byte, off int64) (int,error) {
	if off < 0 { return 0, errors.New("negative recording offset") }
	n := 0
	for len(p)>0 && off<r.size {
		if err:=r.ctx.Err(); err!=nil { return n,err }
		block:=off/externalBlockSize
		if r.block!=block {
			r.block=-1
			start:=block*externalBlockSize
			length:=int(min(int64(externalBlockSize),r.size-start))
			if cap(r.buf)<length {r.buf=make([]byte,length)} else {r.buf=r.buf[:length]}
			if _,err:=r.src.ReadAt(r.buf,start);err!=nil {return n,err}
			sum:=sha256.Sum256(r.buf)
			var want [sha256.Size]byte
			copy(want[:],r.hashes[block*sha256.Size:(block+1)*sha256.Size])
			if sum!=want {return n,errors.New("external recording block changed")}
			r.block=block
		}
		k:=copy(p,r.buf[int(off%externalBlockSize):])
		p=p[k:]
		off+=int64(k)
		n+=k
	}
	if len(p)>0 {return n,io.EOF}
	return n,nil
}
