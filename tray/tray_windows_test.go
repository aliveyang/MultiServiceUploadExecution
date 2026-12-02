//go:build windows

package tray

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"
)

func TestWindowsStructSizes64(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("仅在 64 位 Windows 上校验 Win64 结构体字节对齐大小")
	}
	if got := unsafe.Sizeof(notifyIconDataW{}); got != 976 {
		t.Fatalf("NOTIFYICONDATAW 大小期望 976，实际 %d", got)
	}
	if got := unsafe.Sizeof(wndClassExW{}); got != 80 {
		t.Fatalf("WNDCLASSEXW 大小期望 80，实际 %d", got)
	}
	if got := unsafe.Sizeof(msg{}); got != 48 {
		t.Fatalf("MSG 大小期望 48，实际 %d", got)
	}
}

func TestCreateHIconFromICO_RealFavicon(t *testing.T) {
	ico, err := os.ReadFile(filepath.Join("..", "web", "static", "favicon.ico"))
	if err != nil {
		t.Fatalf("读取 favicon.ico 失败: %v", err)
	}
	hIcon, owned := createHIconFromICO(ico)
	if hIcon == 0 {
		t.Fatal("createHIconFromICO 返回 0")
	}
	if !owned {
		t.Fatal("期望真实 favicon.ico 创建自定义 HICON (owned=true)，实际回退为系统默认图标")
	}
	if ret, _, err := procDestroyIcon.Call(hIcon); ret == 0 {
		t.Fatalf("DestroyIcon 失败: %v", err)
	}
}

func TestTruncateUTF16(t *testing.T) {
	long := strings.Repeat("中", 200)
	got := truncateUTF16(long, 127)
	if len(got) != 128 {
		t.Fatalf("期望切片长度 128（含末尾 NUL），实际 %d", len(got))
	}
	if got[127] != 0 {
		t.Fatalf("期望末尾为 NUL 字符，实际 %d", got[127])
	}

	// 测试表情符号（代理对）不被截断成半个代理对
	emoji := strings.Repeat("🚀", 10) // 每个占用 2 个 UTF-16 码元
	gotEmoji := truncateUTF16(emoji, 5)
	// 5 个码元会截断第 3 个代理对的高位，应回退到 4 个码元 + 1 个 NUL = 5
	if len(gotEmoji) != 5 || gotEmoji[4] != 0 {
		t.Fatalf("代理对边界截断异常，实际长度 %d 内容 %v", len(gotEmoji), gotEmoji)
	}
}
