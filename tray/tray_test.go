package tray

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func buildFakeICO(entries []struct {
	w    byte
	h    byte
	data []byte
}) []byte {
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(len(entries)))

	offset := uint32(6 + len(entries)*16)
	for _, e := range entries {
		buf.WriteByte(e.w)
		buf.WriteByte(e.h)
		buf.WriteByte(0)
		buf.WriteByte(0)
		_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
		_ = binary.Write(&buf, binary.LittleEndian, uint16(32))
		_ = binary.Write(&buf, binary.LittleEndian, uint32(len(e.data)))
		_ = binary.Write(&buf, binary.LittleEndian, offset)
		offset += uint32(len(e.data))
	}
	for _, e := range entries {
		buf.Write(e.data)
	}
	return buf.Bytes()
}

func TestExtractIconFrame_RealFavicon(t *testing.T) {
	ico, err := os.ReadFile(filepath.Join("..", "web", "static", "favicon.ico"))
	if err != nil {
		t.Fatalf("读取 favicon.ico 失败: %v", err)
	}
	frame, ok := extractIconFrame(ico)
	if !ok || len(frame) == 0 {
		t.Fatalf("期望成功提取真实 favicon 图像帧，实际 ok=%v len=%d", ok, len(frame))
	}
	if !bytes.HasPrefix(frame, []byte{0x89, 'P', 'N', 'G'}) {
		t.Fatalf("期望提取出 PNG 帧，实际前缀=%x", frame[:4])
	}
}

func TestExtractIconFrame_Prefers32AndHandlesInvalid(t *testing.T) {
	ico := buildFakeICO([]struct {
		w    byte
		h    byte
		data []byte
	}{
		{w: 16, h: 16, data: []byte("frame16")},
		{w: 0, h: 0, data: []byte("frame256")},
		{w: 32, h: 32, data: []byte("frame32")},
		{w: 48, h: 48, data: []byte("frame48")},
	})
	frame, ok := extractIconFrame(ico)
	if !ok || string(frame) != "frame32" {
		t.Fatalf("期望优先选中 32x32 帧，实际 ok=%v data=%q", ok, string(frame))
	}

	// 无 32x32 时优先选 <=64 的最大尺寸
	ico2 := buildFakeICO([]struct {
		w    byte
		h    byte
		data []byte
	}{
		{w: 16, h: 16, data: []byte("frame16")},
		{w: 0, h: 0, data: []byte("frame256")},
		{w: 48, h: 48, data: []byte("frame48")},
	})
	frame2, ok := extractIconFrame(ico2)
	if !ok || string(frame2) != "frame48" {
		t.Fatalf("期望次选 48x48 帧，实际 ok=%v data=%q", ok, string(frame2))
	}

	// 损坏或截断输入
	cases := [][]byte{
		nil,
		{0, 0, 1, 0},
		{1, 0, 1, 0, 1, 0}, // reserved != 0
		{0, 0, 2, 0, 1, 0}, // cursor type=2
		ico[:len(ico)-len("frame48")+2],
	}
	for i, bad := range cases {
		if f, ok := extractIconFrame(bad); ok && len(f) == 0 {
			t.Fatalf("case %d 不应返回空帧成功", i)
		}
	}
	if _, ok := extractIconFrame([]byte{0, 0, 1, 0, 1, 0}); ok {
		t.Fatal("缺少目录项时应返回 false")
	}
	if _, ok := extractIconFrame([]byte{0, 0, 2, 0, 1, 0, 16, 16, 0, 0, 1, 0, 32, 0, 4, 0, 0, 0, 22, 0, 0, 0, 1, 2, 3, 4}); ok {
		t.Fatal("非 ICON 类型应返回 false")
	}
}
