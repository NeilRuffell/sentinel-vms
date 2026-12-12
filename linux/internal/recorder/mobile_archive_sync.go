package recorder

import "os"

// A resumable offset is only safe to report after both the staged bytes and
// the directory entries that make the staging file reachable are durable.
func syncMobileArchiveStage(f *os.File, openDir func(string) (*os.File, error), camera string) error {
	if err := f.Sync(); err != nil {
		return err
	}
	return syncMobileArchiveDirs(openDir, camera)
}

func syncMobileArchiveDirs(openDir func(string) (*os.File, error), camera string) error {
	for _, dir := range []string{camera, "."} {
		d, err := openDir(dir)
		if err != nil {
			return err
		}
		err = d.Sync()
		closeErr := d.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}
