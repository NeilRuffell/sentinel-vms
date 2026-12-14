package playback

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// OpenArchiveRecording uses a rooted descriptor and rejects symlinks and non-regular files.
// Nonblocking open avoids waiting on an unexpected FIFO on Unix.
func OpenArchiveRecording(root *os.Root, rel string) (*os.File,os.FileInfo,error) {
	if !filepath.IsLocal(rel) || rel=="." || filepath.Clean(rel)!=rel {return nil,nil,errors.New("invalid archive path")}
	parts:=strings.Split(rel,string(filepath.Separator))
	for i:=range parts {
		p:=filepath.Join(parts[:i+1]...)
		info,err:=root.Lstat(p)
		if err!=nil {return nil,nil,err}
		if i<len(parts)-1 {
			if !info.IsDir() {return nil,nil,errors.New("invalid archive directory")}
		} else if !info.Mode().IsRegular() {return nil,nil,errors.New("invalid archive recording")}
	}
	f,err:=root.OpenFile(rel,os.O_RDONLY|syscall.O_NONBLOCK,0)
	if err!=nil {return nil,nil,err}
	st,err:=f.Stat()
	if err!=nil || !st.Mode().IsRegular() || st.Size()<=0 || st.Size()>32<<30 {
		f.Close();return nil,nil,errors.New("invalid archive file")
	}
	return f,st,nil
}

func ArchiveRecordingUnchanged(root *os.Root, f *os.File, rel string, before os.FileInfo) bool {
	st,err:=f.Stat()
	if err!=nil || !os.SameFile(st,before) || st.Size()!=before.Size() || !st.ModTime().Equal(before.ModTime()) {return false}
	other,now,err:=OpenArchiveRecording(root,rel)
	if err!=nil {return false}
	defer other.Close()
	return os.SameFile(now,before) && now.Size()==before.Size() && now.ModTime().Equal(before.ModTime())
}

