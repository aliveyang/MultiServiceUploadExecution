//go:build windows

package web

import (
	"fmt"
	"runtime"
	"testing"
)

func TestCreateWindowsFileOpenDialogCOM(t *testing.T) {
	errCh := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded|coinitDisableOLE1DDE)
		if int32(hr) < 0 {
			errCh <- fmt.Errorf("CoInitializeEx failed: 0x%08X", uint32(hr))
			return
		}
		defer procCoUninitialize.Call()

		for _, mode := range []string{"folder", "file"} {
			dlg, err := newFileOpenDialog(mode)
			if err != nil {
				errCh <- err
				return
			}
			var opts uint32
			if ghr := dlg.getOptions(&opts); int32(ghr) < 0 {
				dlg.release()
				errCh <- fmt.Errorf("getOptions(%s) failed: 0x%08X", mode, uint32(ghr))
				return
			}
			if mode == "folder" && opts&fosPickFolders == 0 {
				dlg.release()
				errCh <- fmt.Errorf("expected FOS_PICKFOLDERS to be set for folder mode, opts=0x%08X", opts)
				return
			}
			if mode == "file" && opts&fosFileMustExist == 0 {
				dlg.release()
				errCh <- fmt.Errorf("expected FOS_FILEMUSTEXIST to be set for file mode, opts=0x%08X", opts)
				return
			}
			dlg.release()
		}
		errCh <- nil
	}()

	if err := <-errCh; err != nil {
		t.Fatalf("newFileOpenDialog failed: %v", err)
	}
}
