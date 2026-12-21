/*
 * @file hub.go
 * @description WebSocket fan-out hub untuk live fMP4 (/ws/live/{cameraId}) dan event realtime (/ws/events) dengan non-blocking slow-client drop & clean initSegment caching.
 * @functions NewHub, HandleLive, HandleEvents, BroadcastVideo, BroadcastEvent, ResetCameraInit, ClientCount
 * @dependencies bytes, encoding/json, net/http, sync, time, github.com/gorilla/websocket
 */

package ws

import (
	"bytes"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	writeTimeout   = 5 * time.Second
	clientQueueCap = 16 // bounded queue; slow viewers drop frames instead of blocking camera goroutine
)

var upgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 32 * 1024,
	CheckOrigin:     func(r *http.Request) bool { return true },
}

type client struct {
	conn *websocket.Conn
	send chan []byte
	kind int // websocket.BinaryMessage or websocket.TextMessage
}

// Hub manages per-camera live fMP4 viewers and global event subscribers.
type Hub struct {
	mu          sync.RWMutex
	liveClients map[string]map[*client]struct{}
	initSegs    map[string][]byte // clean ftyp+moov header per camera
	headerBufs  map[string][]byte // accumulator until moof is seen
	eventSubs   map[*client]struct{}
}

func NewHub() *Hub {
	return &Hub{
		liveClients: make(map[string]map[*client]struct{}),
		initSegs:    make(map[string][]byte),
		headerBufs:  make(map[string][]byte),
		eventSubs:   make(map[*client]struct{}),
	}
}

// ResetCameraInit clears cached fMP4 initialization headers on stream restart/reconnect.
func (h *Hub) ResetCameraInit(cameraID string) {
	h.mu.Lock()
	delete(h.initSegs, cameraID)
	delete(h.headerBufs, cameraID)
	h.mu.Unlock()
}

// ClientCount returns the number of active live viewers for a camera.
func (h *Hub) ClientCount(cameraID string) int {
	h.mu.RLock()
	n := len(h.liveClients[cameraID])
	h.mu.RUnlock()
	return n
}

// BroadcastVideo extracts the clean ftyp+moov init segment (once per stream start) and fans out fMP4 chunks non-blockingly.
func (h *Hub) BroadcastVideo(cameraID string, chunk []byte) {
	if len(chunk) == 0 {
		return
	}

	h.mu.Lock()
	// Accumulate clean init segment until the first moof box appears.
	if _, ok := h.initSegs[cameraID]; !ok {
		acc := append(h.headerBufs[cameraID], chunk...)
		if initPart, found := ExtractInitSegment(acc); found {
			h.initSegs[cameraID] = initPart
			delete(h.headerBufs, cameraID)
		} else if len(acc) < 256*1024 {
			h.headerBufs[cameraID] = acc
		} else {
			// Guard against unbounded header growth on malformed streams.
			h.headerBufs[cameraID] = acc[len(acc)-64*1024:]
		}
	}

	subs := h.liveClients[cameraID]
	if len(subs) == 0 {
		h.mu.Unlock()
		return
	}

	// Copy once so callers may safely reuse their read buffer.
	payload := make([]byte, len(chunk))
	copy(payload, chunk)

	for c := range subs {
		select {
		case c.send <- payload:
		default:
			// Slow client: drop frame to protect RTSP ingestion and other viewers.
		}
	}
	h.mu.Unlock()
}

// BroadcastEvent pushes a JSON payload to all /ws/events subscribers without blocking.
func (h *Hub) BroadcastEvent(evt any) {
	raw, err := json.Marshal(evt)
	if err != nil {
		return
	}
	h.mu.RLock()
	for c := range h.eventSubs {
		select {
		case c.send <- raw:
		default:
		}
	}
	h.mu.RUnlock()
}

// HandleLive serves GET /ws/live/{cameraId}.
func (h *Hub) HandleLive(w http.ResponseWriter, r *http.Request) {
	cameraID := r.PathValue("cameraId")
	if cameraID == "" {
		http.Error(w, "cameraId required", http.StatusBadRequest)
		return
	}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}

	c := &client{
		conn: conn,
		send: make(chan []byte, clientQueueCap),
		kind: websocket.BinaryMessage,
	}

	h.mu.Lock()
	if h.liveClients[cameraID] == nil {
		h.liveClients[cameraID] = make(map[*client]struct{})
	}
	h.liveClients[cameraID][c] = struct{}{}
	initSeg := h.initSegs[cameraID]
	h.mu.Unlock()

	// Deliver clean initSegment (ftyp+moov) immediately so MSE initializes cleanly.
	if len(initSeg) > 0 {
		cp := make([]byte, len(initSeg))
		copy(cp, initSeg)
		select {
		case c.send <- cp:
		default:
		}
	}

	defer func() {
		h.mu.Lock()
		delete(h.liveClients[cameraID], c)
		if len(h.liveClients[cameraID]) == 0 {
			delete(h.liveClients, cameraID)
		}
		h.mu.Unlock()
		close(c.send)
		_ = conn.Close()
	}()

	go writePump(c)
	readDiscardLoop(conn)
}

// HandleEvents serves GET /ws/events.
func (h *Hub) HandleEvents(w http.ResponseWriter, r *http.Request) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}

	c := &client{
		conn: conn,
		send: make(chan []byte, clientQueueCap),
		kind: websocket.TextMessage,
	}

	h.mu.Lock()
	h.eventSubs[c] = struct{}{}
	h.mu.Unlock()

	defer func() {
		h.mu.Lock()
		delete(h.eventSubs, c)
		h.mu.Unlock()
		close(c.send)
		_ = conn.Close()
	}()

	go writePump(c)
	readDiscardLoop(conn)
}

func writePump(c *client) {
	for msg := range c.send {
		_ = c.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
		if err := c.conn.WriteMessage(c.kind, msg); err != nil {
			_ = c.conn.Close()
			return
		}
	}
}

func readDiscardLoop(conn *websocket.Conn) {
	conn.SetReadLimit(4096)
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
	}
}

// ExtractInitSegment returns bytes strictly before the first "moof" box (i.e. clean ftyp+moov header).
// Sending partial trailing mdat fragments breaks browser MSE demuxers.
func ExtractInitSegment(buf []byte) ([]byte, bool) {
	idx := bytes.Index(buf, []byte("moof"))
	if idx < 4 {
		return nil, false
	}
	// MP4 box header has 4-byte size right before the 4-byte box type ("moof").
	moofStart := idx - 4
	if moofStart <= 0 {
		return nil, false
	}
	out := make([]byte, moofStart)
	copy(out, buf[:moofStart])
	return out, true
}

