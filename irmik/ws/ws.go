// Package ws provides WebSocket upgrade helpers and a room-aware Hub for Gin.
package ws

import (
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

const (
	defaultWriteWait  = 10 * time.Second
	defaultPongWait   = 60 * time.Second
	defaultPingPeriod = 54 * time.Second // < pongWait
	defaultSendBuf    = 64
	maxMessageSize    = 512 * 1024
)

// Options configures upgrade and connection pumps.
type Options struct {
	// AllowedOrigins lists exact Origin values (scheme+host[+port]).
	// Empty rejects browser upgrades unless Development is true.
	AllowedOrigins []string
	// Development permits any origin when AllowedOrigins is empty. Set this from
	// config.Config.IsDev() for local demos; production remains fail-closed.
	Development bool
	// CheckOrigin overrides AllowedOrigins when set.
	CheckOrigin func(r *http.Request) bool
	// ReadBufferSize / WriteBufferSize passed to the upgrader (0 = library default).
	ReadBufferSize  int
	WriteBufferSize int
	// SendBuffer is the outbound message channel size (default 64).
	SendBuffer int
	// PingPeriod / PongWait / WriteWait tune keepalive (zero → defaults).
	PingPeriod time.Duration
	PongWait   time.Duration
	WriteWait  time.Duration
	// MaxMessageSize limits inbound frames (default 512KiB).
	MaxMessageSize int64
}

// Conn is an upgraded WebSocket connection with helpers.
type Conn struct {
	*websocket.Conn
	opts Options
}

// Upgrade upgrades the Gin request to a WebSocket Conn.
func Upgrade(c *gin.Context, opts Options) (*Conn, error) {
	up := websocket.Upgrader{
		ReadBufferSize:  opts.ReadBufferSize,
		WriteBufferSize: opts.WriteBufferSize,
		CheckOrigin:     checkOriginFunc(opts),
	}
	raw, err := up.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return nil, err
	}
	return &Conn{Conn: raw, opts: opts}, nil
}

// Handler upgrades and runs fn; the connection is closed when fn returns.
func Handler(opts Options, fn func(*Conn) error) gin.HandlerFunc {
	return func(c *gin.Context) {
		conn, err := Upgrade(c, opts)
		if err != nil {
			return // Upgrade already wrote the error response when possible
		}
		defer conn.CloseGracefully(websocket.CloseNormalClosure, "bye")
		_ = fn(conn)
	}
}

// CloseGracefully sends a close frame then closes the underlying connection.
func (c *Conn) CloseGracefully(code int, reason string) {
	deadline := time.Now().Add(resolveWriteWait(c.opts))
	_ = c.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, reason), deadline)
	_ = c.Close()
}

func checkOriginFunc(opts Options) func(*http.Request) bool {
	if opts.CheckOrigin != nil {
		return opts.CheckOrigin
	}
	allowed := make(map[string]struct{}, len(opts.AllowedOrigins))
	for _, o := range opts.AllowedOrigins {
		o = strings.TrimSpace(o)
		if o != "" {
			allowed[o] = struct{}{}
		}
	}
	if len(allowed) == 0 {
		return func(*http.Request) bool { return opts.Development }
	}
	return func(r *http.Request) bool {
		origin := r.Header.Get("Origin")
		if origin == "" {
			return false
		}
		if _, ok := allowed[origin]; ok {
			return true
		}
		// Also allow matching Host when Origin is same-site without port quirks.
		if u, err := url.Parse(origin); err == nil {
			if u.Host == r.Host {
				return true
			}
		}
		return false
	}
}

func resolveWriteWait(o Options) time.Duration {
	if o.WriteWait > 0 {
		return o.WriteWait
	}
	return defaultWriteWait
}

func resolvePongWait(o Options) time.Duration {
	if o.PongWait > 0 {
		return o.PongWait
	}
	return defaultPongWait
}

func resolvePingPeriod(o Options) time.Duration {
	if o.PingPeriod > 0 {
		return o.PingPeriod
	}
	return defaultPingPeriod
}

func resolveMaxMsg(o Options) int64 {
	if o.MaxMessageSize > 0 {
		return o.MaxMessageSize
	}
	return maxMessageSize
}

func resolveSendBuf(o Options) int {
	if o.SendBuffer > 0 {
		return o.SendBuffer
	}
	return defaultSendBuf
}

// Hub manages clients and optional named rooms.
type Hub struct {
	mu      sync.RWMutex
	clients map[*Client]struct{}
	rooms   map[string]map[*Client]struct{}
	closed  bool
	opts    Options

	broadcast chan Envelope
	done      chan struct{}
	startOnce sync.Once
}

// Envelope is a hub message, optionally scoped to a room.
type Envelope struct {
	Room string // empty → all clients
	Data []byte
}

// NewHub creates a Hub. ServeHTTP starts the event loop if needed;
// Start and Run remain valid explicit entry points.
func NewHub(opts Options) *Hub {
	return &Hub{
		clients:   make(map[*Client]struct{}),
		rooms:     make(map[string]map[*Client]struct{}),
		opts:      opts,
		broadcast: make(chan Envelope, 256),
		done:      make(chan struct{}),
	}
}

// Start launches the hub event loop in a background goroutine.
// Safe to call more than once; ServeHTTP calls it automatically.
func (h *Hub) Start() {
	h.startOnce.Do(func() { go h.runLoop() })
}

// Run delivers broadcasts until Close.
// If the loop is already running (Start or ServeHTTP), Run waits until Close.
func (h *Hub) Run() {
	h.startOnce.Do(h.runLoop)
	<-h.done
}

func (h *Hub) runLoop() {
	for {
		select {
		case <-h.done:
			return
		case env := <-h.broadcast:
			h.dispatch(env)
		}
	}
}

// Close stops the hub and disconnects every client with a "going away" close
// frame. http.Server.Shutdown does not do that: it no longer knows upgraded
// connections. New clients are refused. Safe to call more than once.
func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	h.closed = true
	close(h.done)
	for c := range h.clients {
		c.stop()
	}
}

// Broadcast sends data to every connected client.
func (h *Hub) Broadcast(data []byte) {
	select {
	case h.broadcast <- Envelope{Data: data}:
	case <-h.done:
	}
}

// BroadcastRoom sends data to clients joined to room.
func (h *Hub) BroadcastRoom(room string, data []byte) {
	select {
	case h.broadcast <- Envelope{Room: room, Data: data}:
	case <-h.done:
	}
}

// Len returns the number of connected clients.
func (h *Hub) Len() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients)
}

// ServeHTTP upgrades the Gin request, registers a Client, and runs pumps.
// Optional room query (?room=) joins that room on connect.
// The hub loop is started if Start/Run was not called.
func (h *Hub) ServeHTTP(c *gin.Context) {
	h.Start()
	conn, err := Upgrade(c, h.opts)
	if err != nil {
		return
	}
	client := newClient(h, conn)
	if !h.add(client) {
		conn.CloseGracefully(websocket.CloseGoingAway, "server closing")
		return
	}
	if room := strings.TrimSpace(c.Query("room")); room != "" {
		client.Join(room)
	}
	go client.writePump()
	client.readPump()
}

// add registers c, or returns false when the hub is closed.
func (h *Hub) add(c *Client) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return false
	}
	h.clients[c] = struct{}{}
	return true
}

func (h *Hub) remove(c *Client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.clients, c)
	for room := range c.rooms {
		h.leaveLocked(c, room)
	}
	c.stop()
}

func (h *Hub) dispatch(env Envelope) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	targets := h.clients
	if env.Room != "" {
		targets = h.rooms[env.Room]
	}
	for c := range targets {
		c.Send(env.Data)
	}
}

func (h *Hub) joinRoom(c *Client, room string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.clients[c]; !ok {
		return // disconnected: nothing would remove it from the room again
	}
	m, ok := h.rooms[room]
	if !ok {
		m = make(map[*Client]struct{})
		h.rooms[room] = m
	}
	m[c] = struct{}{}
	c.rooms[room] = struct{}{}
}

func (h *Hub) leaveRoom(c *Client, room string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.leaveLocked(c, room)
}

func (h *Hub) leaveLocked(c *Client, room string) {
	if m, ok := h.rooms[room]; ok {
		delete(m, c)
		if len(m) == 0 {
			delete(h.rooms, room)
		}
	}
	delete(c.rooms, room)
}

// Client is a hub-managed WebSocket peer.
type Client struct {
	hub   *Hub
	conn  *Conn
	send  chan []byte // never closed: Send may run at any time
	done  chan struct{}
	stop  func()              // closes done; safe to call more than once
	rooms map[string]struct{} // guarded by hub.mu
}

func newClient(h *Hub, conn *Conn) *Client {
	done := make(chan struct{})
	return &Client{
		hub:   h,
		conn:  conn,
		send:  make(chan []byte, resolveSendBuf(h.opts)),
		done:  done,
		stop:  sync.OnceFunc(func() { close(done) }),
		rooms: make(map[string]struct{}),
	}
}

// Join adds the client to a named room.
func (c *Client) Join(room string) {
	room = strings.TrimSpace(room)
	if room == "" {
		return
	}
	c.hub.joinRoom(c, room)
}

// Leave removes the client from a named room.
func (c *Client) Leave(room string) {
	c.hub.leaveRoom(c, room)
}

// Send queues an outbound message. It never blocks: the message is dropped when
// the client is too slow to keep up or already gone.
func (c *Client) Send(data []byte) {
	select {
	case <-c.done:
	case c.send <- data:
	default:
	}
}

func (c *Client) readPump() {
	defer c.hub.remove(c)
	opts := c.hub.opts
	c.conn.SetReadLimit(resolveMaxMsg(opts))
	_ = c.conn.SetReadDeadline(time.Now().Add(resolvePongWait(opts)))
	c.conn.SetPongHandler(func(string) error {
		return c.conn.SetReadDeadline(time.Now().Add(resolvePongWait(opts)))
	})
	for {
		_, msg, err := c.conn.ReadMessage()
		if err != nil {
			break
		}
		// Default chat behaviour: rebroadcast to client's rooms, or globally.
		rooms := c.roomNames()
		if len(rooms) == 0 {
			c.hub.Broadcast(msg)
		} else {
			for _, r := range rooms {
				c.hub.BroadcastRoom(r, msg)
			}
		}
	}
}

func (c *Client) roomNames() []string {
	c.hub.mu.RLock()
	defer c.hub.mu.RUnlock()
	rooms := make([]string, 0, len(c.rooms))
	for r := range c.rooms {
		rooms = append(rooms, r)
	}
	return rooms
}

func (c *Client) writePump() {
	opts := c.hub.opts
	ticker := time.NewTicker(resolvePingPeriod(opts))
	defer func() {
		ticker.Stop()
		_ = c.conn.Close()
	}()
	for {
		select {
		case <-c.done:
			c.conn.CloseGracefully(websocket.CloseGoingAway, "")
			return
		case msg := <-c.send:
			_ = c.conn.SetWriteDeadline(time.Now().Add(resolveWriteWait(opts)))
			if err := c.conn.WriteMessage(websocket.TextMessage, msg); err != nil {
				return
			}
		case <-ticker.C:
			_ = c.conn.SetWriteDeadline(time.Now().Add(resolveWriteWait(opts)))
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}
