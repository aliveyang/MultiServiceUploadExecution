package tray

import "encoding/binary"

// extractIconFrame 从 ICO 容器中挑选最适合系统托盘的图像帧字节切片（兼容 PNG-in-ICO 与 DIB-in-ICO）
func extractIconFrame(ico []byte) ([]byte, bool) {
	if len(ico) < 6 {
		return nil, false
	}
	reserved := binary.LittleEndian.Uint16(ico[0:2])
	typ := binary.LittleEndian.Uint16(ico[2:4])
	count := int(binary.LittleEndian.Uint16(ico[4:6]))
	if reserved != 0 || typ != 1 || count <= 0 {
		return nil, false
	}
	headerEnd := 6 + count*16
	if len(ico) < headerEnd {
		return nil, false
	}

	var (
		exact32   []byte
		bestSmall []byte
		bestArea  int
		fallback  []byte
	)

	for i := 0; i < count; i++ {
		entry := ico[6+i*16 : 6+(i+1)*16]
		w := int(entry[0])
		if w == 0 {
			w = 256
		}
		h := int(entry[1])
		if h == 0 {
			h = 256
		}
		size := binary.LittleEndian.Uint32(entry[8:12])
		offset := binary.LittleEndian.Uint32(entry[12:16])
		if size == 0 || uint64(offset)+uint64(size) > uint64(len(ico)) {
			continue
		}

		frame := ico[offset : offset+size]
		if fallback == nil {
			fallback = frame
		}
		if w == 32 && h == 32 && exact32 == nil {
			exact32 = frame
			break
		}
		if w <= 64 && h <= 64 {
			area := w * h
			if area > bestArea {
				bestArea = area
				bestSmall = frame
			}
		}
	}

	if exact32 != nil {
		return exact32, true
	}
	if bestSmall != nil {
		return bestSmall, true
	}
	if fallback != nil {
		return fallback, true
	}
	return nil, false
}
