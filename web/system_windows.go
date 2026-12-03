//go:build windows

package web

import (
	"context"
	"fmt"
	"runtime"
	"syscall"
	"unsafe"
)

var (
	shell32DLL             = syscall.NewLazyDLL("shell32.dll")
	procShellExecuteW      = shell32DLL.NewProc("ShellExecuteW")
	ole32DLL               = syscall.NewLazyDLL("ole32.dll")
	procCoInitializeEx     = ole32DLL.NewProc("CoInitializeEx")
	procCoUninitialize     = ole32DLL.NewProc("CoUninitialize")
	procCoCreateInstance   = ole32DLL.NewProc("CoCreateInstance")
	procCoTaskMemFree      = ole32DLL.NewProc("CoTaskMemFree")
	user32DLL              = syscall.NewLazyDLL("user32.dll")
	procAllowSetForeground = user32DLL.NewProc("AllowSetForegroundWindow")
)

const (
	swShowNormal = 1

	coinitApartmentThreaded = 0x2
	coinitDisableOLE1DDE    = 0x4
	clsctxInprocServer      = 0x1

	fosPickFolders     = 0x00000020
	fosForceFilesystem = 0x00000040
	fosPathMustExist   = 0x00000800
	fosFileMustExist   = 0x00001000

	sigdnFileSysPath = 0x80058000
	hrErrorCancelled = 0x800704C7
	asfwAny          = ^uintptr(0)
)

type comGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

var (
	clsidFileOpenDialog = comGUID{0xDC1C5A9C, 0xE88A, 0x4DDE, [8]byte{0xA5, 0xA1, 0x60, 0xF8, 0x2A, 0x20, 0xAE, 0xF7}}
	iidIFileOpenDialog  = comGUID{0xD57C7288, 0xD4AD, 0x4768, [8]byte{0xBE, 0x02, 0x9D, 0x96, 0x95, 0x32, 0xD9, 0x60}}
)

type iFileOpenDialog struct {
	vtbl *[32]uintptr
}

type iShellItem struct {
	vtbl *[8]uintptr
}

func (d *iFileOpenDialog) release() {
	if d == nil {
		return
	}
	_, _, _ = syscall.SyscallN(d.vtbl[2], uintptr(unsafe.Pointer(d)))
}

func (d *iFileOpenDialog) show(hwndOwner uintptr) uintptr {
	hr, _, _ := syscall.SyscallN(d.vtbl[3], uintptr(unsafe.Pointer(d)), hwndOwner)
	return hr
}

func (d *iFileOpenDialog) setOptions(fos uint32) uintptr {
	hr, _, _ := syscall.SyscallN(d.vtbl[9], uintptr(unsafe.Pointer(d)), uintptr(fos))
	return hr
}

func (d *iFileOpenDialog) getOptions(fos *uint32) uintptr {
	hr, _, _ := syscall.SyscallN(d.vtbl[10], uintptr(unsafe.Pointer(d)), uintptr(unsafe.Pointer(fos)))
	return hr
}

func (d *iFileOpenDialog) setTitle(title *uint16) uintptr {
	hr, _, _ := syscall.SyscallN(d.vtbl[17], uintptr(unsafe.Pointer(d)), uintptr(unsafe.Pointer(title)))
	return hr
}

func (d *iFileOpenDialog) getResult(item **iShellItem) uintptr {
	hr, _, _ := syscall.SyscallN(d.vtbl[20], uintptr(unsafe.Pointer(d)), uintptr(unsafe.Pointer(item)))
	return hr
}

func (s *iShellItem) release() {
	if s == nil {
		return
	}
	_, _, _ = syscall.SyscallN(s.vtbl[2], uintptr(unsafe.Pointer(s)))
}

func (s *iShellItem) getDisplayName(sigdn uint32, pszName **uint16) uintptr {
	hr, _, _ := syscall.SyscallN(s.vtbl[5], uintptr(unsafe.Pointer(s)), uintptr(sigdn), uintptr(unsafe.Pointer(pszName)))
	return hr
}

// OpenBrowser 通过 Windows ShellExecuteW 无控制台闪框地打开默认浏览器
func OpenBrowser(url string) {
	opPtr, _ := syscall.UTF16PtrFromString("open")
	urlPtr, err := syscall.UTF16PtrFromString(url)
	if err != nil {
		return
	}
	_, _, _ = procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(opPtr)),
		uintptr(unsafe.Pointer(urlPtr)),
		0,
		0,
		swShowNormal,
	)
}

// newFileOpenDialog 在当前 STA 线程创建并配置 Windows 原生 IFileOpenDialog 实例
func newFileOpenDialog(mode string) (*iFileOpenDialog, error) {
	var dialog *iFileOpenDialog
	hr, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidFileOpenDialog)),
		0,
		clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidIFileOpenDialog)),
		uintptr(unsafe.Pointer(&dialog)),
	)
	runtime.KeepAlive(clsidFileOpenDialog)
	runtime.KeepAlive(iidIFileOpenDialog)
	if int32(hr) < 0 || dialog == nil {
		return nil, fmt.Errorf("创建原生选择框失败 (HRESULT=0x%08X)", uint32(hr))
	}

	var opts uint32
	if getHR := dialog.getOptions(&opts); int32(getHR) < 0 {
		dialog.release()
		return nil, fmt.Errorf("读取选择框配置失败 (HRESULT=0x%08X)", uint32(getHR))
	}
	opts |= fosForceFilesystem | fosPathMustExist
	titleText := "请选择要部署上传的本地目录 (文件夹)"
	if mode == "file" {
		opts |= fosFileMustExist
		titleText = "请选择要部署上传的本地文件"
	} else {
		opts |= fosPickFolders
	}
	if setHR := dialog.setOptions(opts); int32(setHR) < 0 {
		dialog.release()
		return nil, fmt.Errorf("设置选择框选项失败 (HRESULT=0x%08X)", uint32(setHR))
	}

	if titlePtr, err := syscall.UTF16PtrFromString(titleText); err == nil {
		_ = dialog.setTitle(titlePtr)
		runtime.KeepAlive(titlePtr)
	}
	return dialog, nil
}

func pickNativeSystemPathPlatform(ctx context.Context, mode string, onDone func()) (string, error) {
	type pickResult struct {
		path string
		err  error
	}
	resCh := make(chan pickResult, 1)

	go func() {
		if onDone != nil {
			defer onDone()
		}
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded|coinitDisableOLE1DDE)
		if int32(hr) < 0 {
			resCh <- pickResult{err: fmt.Errorf("初始化 COM STA 失败 (HRESULT=0x%08X)", uint32(hr))}
			return
		}
		defer procCoUninitialize.Call()

		dialog, err := newFileOpenDialog(mode)
		if err != nil {
			resCh <- pickResult{err: err}
			return
		}
		defer dialog.release()

		_, _, _ = procAllowSetForeground.Call(asfwAny)
		showHR := dialog.show(0)
		if uint32(showHR) == hrErrorCancelled {
			resCh <- pickResult{}
			return
		}
		if int32(showHR) < 0 {
			resCh <- pickResult{err: fmt.Errorf("显示原生选择框失败 (HRESULT=0x%08X)", uint32(showHR))}
			return
		}

		var item *iShellItem
		if resHR := dialog.getResult(&item); int32(resHR) < 0 || item == nil {
			resCh <- pickResult{err: fmt.Errorf("获取所选路径失败 (HRESULT=0x%08X)", uint32(resHR))}
			return
		}
		defer item.release()

		var pszPath *uint16
		if nameHR := item.getDisplayName(sigdnFileSysPath, &pszPath); int32(nameHR) < 0 || pszPath == nil {
			resCh <- pickResult{err: fmt.Errorf("读取文件系统路径失败 (HRESULT=0x%08X)", uint32(nameHR))}
			return
		}
		defer procCoTaskMemFree.Call(uintptr(unsafe.Pointer(pszPath)))

		selected := utf16PtrToString(pszPath)
		resCh <- pickResult{path: selected}
	}()

	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case r := <-resCh:
		return r.path, r.err
	}
}

func utf16PtrToString(p *uint16) string {
	if p == nil {
		return ""
	}
	s := unsafe.Slice(p, 32768)
	for i, v := range s {
		if v == 0 {
			return syscall.UTF16ToString(s[:i])
		}
	}
	return syscall.UTF16ToString(s)
}
