package web

import "multi-service-deploy/deployer"

// logRingBuffer 固定容量的 O(1) 节点日志环形队列，避免满容后频繁 copy 搬移内存
type logRingBuffer struct {
	items     []deployer.StepLogPayload
	capacity  int
	head      int
	count     int
	truncated bool
}

func newLogRingBuffer(capacity int) *logRingBuffer {
	if capacity <= 0 {
		capacity = maxStepLogsPerNode
	}
	return &logRingBuffer{
		capacity: capacity,
	}
}

func (b *logRingBuffer) Append(item deployer.StepLogPayload) {
	if b.capacity <= 0 {
		b.items = append(b.items, item)
		b.count = len(b.items)
		return
	}
	if len(b.items) < b.capacity {
		b.items = append(b.items, item)
		b.count = len(b.items)
		return
	}
	// 满容后环形覆盖最旧槽位（O(1)）
	b.items[b.head] = item
	b.head = (b.head + 1) % b.capacity
	b.count = b.capacity
	b.truncated = true
}

func (b *logRingBuffer) Truncated() bool {
	if b == nil {
		return false
	}
	return b.truncated
}

func (b *logRingBuffer) Slice() []deployer.StepLogPayload {
	if b == nil || b.count == 0 {
		return nil
	}
	out := make([]deployer.StepLogPayload, b.count)
	if b.head == 0 {
		copy(out, b.items[:b.count])
		return out
	}
	first := copy(out, b.items[b.head:])
	copy(out[first:], b.items[:b.head])
	return out
}
