//go:build windows

package tray

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	procRegisterWindowMessageW = user32.NewProc("RegisterWindowMessageW")
	procRegisterClassExW       = user32.NewProc("RegisterClassExW")
	procUnregisterClassW       = user32.NewProc("UnregisterClassW")
	procCreateWindowExW        = user32.NewProc("CreateWindowExW")
	procDestroyWindow          = user32.NewProc("DestroyWindow")
	procDefWindowProcW         = user32.NewProc("DefWindowProcW")
	procGetMessageW            = user32.NewProc("GetMessageW")
	procTranslateMessage       = user32.NewProc("TranslateMessage")
	procDispatchMessageW       = user32.NewProc("DispatchMessageW")
	procPostMessageW           = user32.NewProc("PostMessageW")
	procPostQuitMessage        = user32.NewProc("PostQuitMessage")
	procLoadIconW              = user32.NewProc("LoadIconW")
	procCreateIconFromResEx    = user32.NewProc("CreateIconFromResourceEx")
	procDestroyIcon            = user32.NewProc("DestroyIcon")
	procCreatePopupMenu        = user32.NewProc("CreatePopupMenu")
	procAppendMenuW            = user32.NewProc("AppendMenuW")
	procSetMenuDefaultItem     = user32.NewProc("SetMenuDefaultItem")
	procTrackPopupMenu         = user32.NewProc("TrackPopupMenu")
	procDestroyMenu            = user32.NewProc("DestroyMenu")
	procGetCursorPos           = user32.NewProc("GetCursorPos")
	procSetForegroundWindow    = user32.NewProc("SetForegroundWindow")
	procMessageBoxW            = user32.NewProc("MessageBoxW")

	procShellNotifyIconW = shell32.NewProc("Shell_NotifyIconW")
	procGetModuleHandleW = kernel32.NewProc("GetModuleHandleW")
)

const (
	wsOverlappedWindow = 0x00CF0000

	wmNull        = 0x0000
	wmDestroy     = 0x0002
	wmClose       = 0x0010
	wmEndSession  = 0x0016
	wmContextMenu = 0x007B
	wmLButtonUp   = 0x0202
	wmRButtonUp   = 0x0205
	wmApp         = 0x8000

	wmTrayCallback = wmApp + 1
	wmQuitTray     = wmApp + 2

	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004
	nifInfo    = 0x00000010

	niifInfo  = 0x00000001
	niifError = 0x00000003

	mfString    = 0x00000000
	mfSeparator = 0x00000800

	tpmRightButton = 0x0002
	tpmNonotify    = 0x0080
	tpmReturnCmd   = 0x0100

	idiApplication = 32512
	lrDefaultColor = 0x00000000

	mbOK        = 0x00000000
	mbIconError = 0x00000010

	cmdOpenID = 1001
	cmdQuitID = 1002

	trayWindowClass = "EasyDeployTrayWnd"
)

type point struct {
	x int32
	y int32
}

type msg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
}

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type guid struct {
	data1 uint32
	data2 uint16
	data3 uint16
	data4 [8]byte
}

type notifyIconDataW struct {
	cbSize           uint32
	hWnd             uintptr
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            uintptr
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uVersion         uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         guid
	hBalloonIcon     uintptr
}

var (
	wndProcOnce sync.Once
	wndProcPtr  uintptr

	trayInstancesMu sync.Mutex
	trayInstances   = make(map[uintptr]*winTray)
)

type winTray struct {
	hwnd             uintptr
	hIcon            uintptr
	iconOwned        bool
	opts             Options
	nid              notifyIconDataW
	nidAdded         atomic.Bool
	wmTaskbarCreated uint32
	lastOpenAt       time.Time
	menuOpen         bool
	closing          atomic.Bool
	quitOnce         sync.Once
}

// Available 返回当前平台是否支持原生系统托盘
func Available() bool { return true }

// ShowError 使用系统原生弹窗提示错误（适用于 GUI 无控制台启动失败的场景）
func ShowError(title, message string) {
	tPtr, _ := syscall.UTF16PtrFromString(title)
	mPtr, _ := syscall.UTF16PtrFromString(message)
	_, _, _ = procMessageBoxW.Call(
		0,
		uintptr(unsafe.Pointer(mPtr)),
		uintptr(unsafe.Pointer(tPtr)),
		mbOK|mbIconError,
	)
}

// Notify 通过活动系统托盘弹出原生气泡提醒（无活动托盘时静默忽略）
func Notify(title, message string, isError bool) {
	trayInstancesMu.Lock()
	var targets []*winTray
	for _, t := range trayInstances {
		if t != nil && t.nidAdded.Load() && !t.closing.Load() {
			targets = append(targets, t)
		}
	}
	trayInstancesMu.Unlock()

	for _, t := range targets {
		nid := t.nid
		nid.uFlags = nifInfo
		nid.dwInfoFlags = niifInfo
		if isError {
			nid.dwInfoFlags = niifError
		}
		copy(nid.szInfoTitle[:], truncateUTF16(title, len(nid.szInfoTitle)-1))
		copy(nid.szInfo[:], truncateUTF16(message, len(nid.szInfo)-1))
		_, _, _ = procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
	}
}

// Run 启动 Windows 原生系统托盘消息循环，直到用户退出或 ctx 取消
func Run(ctx context.Context, opts Options) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	wndProcOnce.Do(func() {
		wndProcPtr = syscall.NewCallback(trayWndProc)
	})

	hInst, _, _ := procGetModuleHandleW.Call(0)
	classPtr, err := syscall.UTF16PtrFromString(trayWindowClass)
	if err != nil {
		return fmt.Errorf("构造托盘窗口类名失败: %w", err)
	}

	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   wndProcPtr,
		hInstance:     hInst,
		lpszClassName: classPtr,
	}
	atom, _, regErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	if atom == 0 {
		return fmt.Errorf("注册托盘窗口类失败: %w", regErr)
	}
	defer procUnregisterClassW.Call(uintptr(unsafe.Pointer(classPtr)), hInst)

	titlePtr, _ := syscall.UTF16PtrFromString("EasyDeploy Tray")
	// 必须创建隐藏顶层窗口（不能用 HWND_MESSAGE），否则无法接收 TaskbarCreated 广播
	hwnd, _, winErr := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(classPtr)),
		uintptr(unsafe.Pointer(titlePtr)),
		wsOverlappedWindow,
		0, 0, 0, 0,
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		return fmt.Errorf("创建托盘隐藏窗口失败: %w", winErr)
	}

	hIcon, iconOwned := createHIconFromICO(opts.IconICO)
	defer func() {
		if iconOwned && hIcon != 0 {
			_, _, _ = procDestroyIcon.Call(hIcon)
		}
	}()

	taskbarMsgPtr, _ := syscall.UTF16PtrFromString("TaskbarCreated")
	tbMsg, _, _ := procRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(taskbarMsgPtr)))

	t := &winTray{
		hwnd:             hwnd,
		hIcon:            hIcon,
		iconOwned:        iconOwned,
		opts:             opts,
		wmTaskbarCreated: uint32(tbMsg),
	}
	t.nid = notifyIconDataW{
		cbSize:           uint32(unsafe.Sizeof(notifyIconDataW{})),
		hWnd:             hwnd,
		uID:              1,
		uFlags:           nifMessage | nifIcon | nifTip,
		uCallbackMessage: wmTrayCallback,
		hIcon:            hIcon,
	}
	copy(t.nid.szTip[:], truncateUTF16(opts.Tooltip, len(t.nid.szTip)-1))

	trayInstancesMu.Lock()
	trayInstances[hwnd] = t
	trayInstancesMu.Unlock()
	defer func() {
		t.removeIcon()
		trayInstancesMu.Lock()
		delete(trayInstances, hwnd)
		trayInstancesMu.Unlock()
	}()

	if !t.addIcon() {
		_, _, _ = procDestroyWindow.Call(hwnd)
		return fmt.Errorf("注册系统托盘图标失败")
	}

	doneCh := make(chan struct{})
	defer close(doneCh)
	go func() {
		select {
		case <-ctx.Done():
			_, _, _ = procPostMessageW.Call(hwnd, wmQuitTray, 0, 0)
		case <-doneCh:
		}
	}()

	var m msg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	return nil
}

func (t *winTray) addIcon() bool {
	r, _, _ := procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&t.nid)))
	if r != 0 {
		t.nidAdded.Store(true)
		return true
	}
	return false
}

func (t *winTray) removeIcon() {
	if !t.nidAdded.Load() {
		return
	}
	_, _, _ = procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&t.nid)))
	t.nidAdded.Store(false)
}

func (t *winTray) triggerOpen(debounce bool) {
	if t.opts.OnOpen == nil {
		return
	}
	if debounce {
		now := time.Now()
		if !t.lastOpenAt.IsZero() && now.Sub(t.lastOpenAt) < 600*time.Millisecond {
			return
		}
		t.lastOpenAt = now
	}
	go t.opts.OnOpen()
}

func (t *winTray) triggerQuit() {
	t.closing.Store(true)
	t.removeIcon()
	t.quitOnce.Do(func() {
		if t.opts.OnQuit != nil {
			t.opts.OnQuit()
		}
	})
	_, _, _ = procDestroyWindow.Call(t.hwnd)
}

func (t *winTray) showContextMenu() {
	if t.menuOpen {
		return
	}
	t.menuOpen = true
	defer func() { t.menuOpen = false }()

	hMenu, _, _ := procCreatePopupMenu.Call()
	if hMenu == 0 {
		return
	}
	defer procDestroyMenu.Call(hMenu)

	openLabel := "打开操作台"
	if t.opts.URL != "" {
		openLabel = fmt.Sprintf("打开操作台 (%s)", t.opts.URL)
	}
	openPtr, _ := syscall.UTF16PtrFromString(openLabel)
	quitPtr, _ := syscall.UTF16PtrFromString("退出")

	_, _, _ = procAppendMenuW.Call(hMenu, mfString, cmdOpenID, uintptr(unsafe.Pointer(openPtr)))
	_, _, _ = procSetMenuDefaultItem.Call(hMenu, cmdOpenID, 0)
	_, _, _ = procAppendMenuW.Call(hMenu, mfSeparator, 0, 0)
	_, _, _ = procAppendMenuW.Call(hMenu, mfString, cmdQuitID, uintptr(unsafe.Pointer(quitPtr)))

	var pt point
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	_, _, _ = procSetForegroundWindow.Call(t.hwnd)

	cmd, _, _ := procTrackPopupMenu.Call(
		hMenu,
		tpmRightButton|tpmReturnCmd|tpmNonotify,
		uintptr(pt.x),
		uintptr(pt.y),
		0,
		t.hwnd,
		0,
	)
	_, _, _ = procPostMessageW.Call(t.hwnd, wmNull, 0, 0)

	switch cmd {
	case cmdOpenID:
		if !t.closing.Load() {
			t.triggerOpen(false)
		}
	case cmdQuitID:
		t.triggerQuit()
	}
}

func trayWndProc(hwnd uintptr, uMsg uint32, wParam, lParam uintptr) uintptr {
	trayInstancesMu.Lock()
	t := trayInstances[hwnd]
	trayInstancesMu.Unlock()

	if t != nil {
		if t.wmTaskbarCreated != 0 && uMsg == t.wmTaskbarCreated {
			t.addIcon()
			return 0
		}
		switch uMsg {
		case wmTrayCallback:
			switch uint32(lParam & 0xFFFF) {
			case wmLButtonUp:
				t.triggerOpen(true)
			case wmRButtonUp, wmContextMenu:
				t.showContextMenu()
			}
			return 0
		case wmEndSession:
			if wParam == 0 {
				return 0
			}
			t.triggerQuit()
			return 0
		case wmQuitTray, wmClose:
			t.triggerQuit()
			return 0
		case wmDestroy:
			_, _, _ = procPostQuitMessage.Call(0)
			return 0
		}
	}

	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(uMsg), wParam, lParam)
	return ret
}

// truncateUTF16 安全截断 UTF-16 切片长度（不超过 maxChars 且保留末尾空字符空间），避免拆分代理对
func truncateUTF16(s string, maxChars int) []uint16 {
	if maxChars <= 0 {
		return []uint16{0}
	}
	encoded := utf16.Encode([]rune(s))
	if len(encoded) > maxChars {
		encoded = encoded[:maxChars]
		// 若最后一个码元为高代理项，退一格避免半个代理对
		if len(encoded) > 0 && encoded[len(encoded)-1] >= 0xD800 && encoded[len(encoded)-1] <= 0xDBFF {
			encoded = encoded[:len(encoded)-1]
		}
	}
	out := make([]uint16, len(encoded)+1)
	copy(out, encoded)
	return out
}

func createHIconFromICO(ico []byte) (uintptr, bool) {
	if frame, ok := extractIconFrame(ico); ok && len(frame) > 0 {
		hIcon, _, _ := procCreateIconFromResEx.Call(
			uintptr(unsafe.Pointer(&frame[0])),
			uintptr(len(frame)),
			1,          // TRUE: icon (非 cursor)
			0x00030000, // Windows 标准版本号
			0,
			0,
			lrDefaultColor,
		)
		runtime.KeepAlive(frame)
		if hIcon != 0 {
			return hIcon, true
		}
	}
	hIcon, _, _ := procLoadIconW.Call(0, idiApplication)
	return hIcon, false
}
