package recorder

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestMobileArchiveStageSync(t *testing.T) {
	for _, fail := range []string{"", "file", "camera", "root"} {
		t.Run("failure="+fail, func(t *testing.T) {
			base := t.TempDir()
			if err := os.Mkdir(filepath.Join(base, "cam"), 0700); err != nil {
				t.Fatal(err)
			}
			f, err := os.Create(filepath.Join(base, "cam", ".recording.part"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if _, err := f.Write([]byte("recording")); err != nil {
				t.Fatal(err)
			}
			if fail == "file" {
				if err := f.Close(); err != nil {
					t.Fatal(err)
				}
			}
			var opened []string
			injected := errors.New("directory unavailable")
			open := func(name string) (*os.File, error) {
				opened = append(opened, name)
				if (fail == "camera" && name == "cam") || (fail == "root" && name == ".") {
					return nil, injected
				}
				return os.Open(filepath.Join(base, name))
			}
			err = syncMobileArchiveStage(f, open, "cam")
			if (err != nil) != (fail != "") {
				t.Fatalf("unexpected sync result: %v", err)
			}
			if (fail == "camera" || fail == "root") && !errors.Is(err, injected) {
				t.Fatalf("lost injected error: %v", err)
			}
			var want []string
			switch fail {
			case "file":
			case "camera":
				want = []string{"cam"}
			default:
				want = []string{"cam", "."}
			}
			if !reflect.DeepEqual(opened, want) {
				t.Fatalf("directory sync order %v, want %v", opened, want)
			}
		})
	}
}
