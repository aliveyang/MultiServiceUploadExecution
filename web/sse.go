package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"multi-service-deploy/logger"
)

// sseHistoryLimit 断线补发环形缓冲容量（事件条数）
const sseHistoryLimit = 4096

// sseMessage 单条待推送的 SSE 消息：
// event 为空表示默认 message 事件（纯文本行）；
// event 非空表示结构化命名事件（data 为单行 JSON）。
type sseMessage struct {
	seq   uint64
	event string
	data  string
}

// SSEHub 管理 SSE 客户端连接、事件广播与 O(1) 固定容量环形断线补发缓冲
type SSEHub struct {
	mu      sync.Mutex
	clients map[chan sseMessage]bool
	seq     uint64
	buf     [sseHistoryLimit]sseMessage
	head    int // 最旧元素下标
	count   int // 当前有效元素数（<= sseHistoryLimit）
}

func newSSEHub() *SSEHub {
	return &SSEHub{
		clients: make(map[chan sseMessage]bool),
	}
}

func (h *SSEHub) unregister(ch chan sseMessage) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.clients, ch)
	close(ch)
}

// CurrentSeq 返回当前已分配的最新 SSE 事件序号（供快照接口与前端断线重连幂等对齐）
func (h *SSEHub) CurrentSeq() uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.seq
}

// Broadcast 广播一条纯文本日志行（默认 message 事件，兼容单测与调试）
func (h *SSEHub) Broadcast(msg string) {
	h.send(sseMessage{data: msg})
}

// BroadcastEvent 广播一条结构化命名事件；序列化失败时记录日志而不中断调用方
func (h *SSEHub) BroadcastEvent(name string, payload any) {
	data, err := json.Marshal(payload)
	if err != nil {
		logger.Error("SSE event %q marshal failed: %v", name, err)
		return
	}
	h.send(sseMessage{event: name, data: string(data)})
}

// send 分配单调事件号、O(1) 写入环形缓冲并向所有客户端非阻塞投递
func (h *SSEHub) send(m sseMessage) {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.seq++
	m.seq = h.seq

	if h.count < sseHistoryLimit {
		idx := (h.head + h.count) % sseHistoryLimit
		h.buf[idx] = m
		h.count++
	} else {
		h.buf[h.head] = m
		h.head = (h.head + 1) % sseHistoryLimit
	}

	for ch := range h.clients {
		select {
		case ch <- m:
		default:
		}
	}
}

// subscribe 在同一把锁内原子注册客户端并返回当前 seq 与断线重放切片副本
func (h *SSEHub) subscribe(ch chan sseMessage, since uint64, hasSince bool) ([]sseMessage, uint64) {
	h.mu.Lock()
	defer h.mu.Unlock()

	var replay []sseMessage
	if hasSince && h.count > 0 {
		for offset := 0; offset < h.count; offset++ {
			idx := (h.head + offset) % sseHistoryLimit
			if h.buf[idx].seq > since {
				rem := h.count - offset
				replay = make([]sseMessage, 0, rem)
				for k := offset; k < h.count; k++ {
					replay = append(replay, h.buf[(h.head+k)%sseHistoryLimit])
				}
				break
			}
		}
	}
	h.clients[ch] = true
	return replay, h.seq
}

// handleSSE 处理实时结构化事件推送；支持 Last-Event-ID 断线补发与批量 Flush
func (s *Server) handleSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming unsupported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	// 安全红线：不设置 CORS 头。控制台仅服务同源页面，禁止任意网页跨域读取部署日志流。

	var since uint64
	var hasSince bool
	if raw := strings.TrimSpace(r.Header.Get("Last-Event-ID")); raw != "" {
		if v, err := strconv.ParseUint(raw, 10, 64); err == nil {
			since = v
			hasSince = true
		}
	}

	msgChan := make(chan sseMessage, 1024)
	replay, currentSeq := s.hub.subscribe(msgChan, since, hasSince)
	defer s.hub.unregister(msgChan)

	var lastSentSeq uint64
	for _, m := range replay {
		if !writeSSEMessage(w, m) {
			return
		}
		if m.seq > lastSentSeq {
			lastSentSeq = m.seq
		}
	}
	if _, err := fmt.Fprintf(w, "id: %d\ndata: [CONNECTED] Real-time log stream ready\n\n", currentSeq); err != nil {
		return
	}
	if currentSeq > lastSentSeq {
		lastSentSeq = currentSeq
	}
	flusher.Flush()

	notify := r.Context().Done()
	var shutdownCh <-chan struct{} = s.shutdownCh
	for {
		select {
		case <-notify:
			return
		case <-shutdownCh:
			return
		case msg, ok := <-msgChan:
			if !ok {
				return
			}
			if msg.seq > lastSentSeq {
				lastSentSeq = msg.seq
				if !writeSSEMessage(w, msg) {
					return
				}
			}
			// 批量排空当前队列内就绪消息，降低高频日志场景下的 Flush 系统调用开销
			for drained := 0; drained < 63; drained++ {
				select {
				case next, ok := <-msgChan:
					if !ok {
						flusher.Flush()
						return
					}
					if next.seq > lastSentSeq {
						lastSentSeq = next.seq
						if !writeSSEMessage(w, next) {
							return
						}
					}
				default:
					drained = 63
				}
			}
			flusher.Flush()
		}
	}
}

// writeSSEMessage 按事件类型写出一条 SSE 消息
func writeSSEMessage(w http.ResponseWriter, msg sseMessage) bool {
	if msg.event != "" {
		_, err := fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", msg.seq, msg.event, msg.data)
		return err == nil
	}
	lines := strings.Split(msg.data, "\n")
	for _, line := range lines {
		if line != "" {
			if _, err := fmt.Fprintf(w, "id: %d\ndata: %s\n", msg.seq, line); err != nil {
				return false
			}
		}
	}
	_, err := fmt.Fprintf(w, "\n")
	return err == nil
}
