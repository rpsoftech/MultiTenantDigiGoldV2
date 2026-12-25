package rates

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/zishang520/socket.io/servers/socket/v3"
	"github.com/zishang520/socket.io/v3/pkg/types"
)

// Socket.IO event names sent to clients.
const (
	EventSnapshot = "rates:snapshot" // on connect and reconnect: latest rate of every metal plus market state
	EventTick     = "rates:tick"     // a new vendor rate
	EventStale    = "rates:stale"    // the market is open but no fresh rate arrived in time
	EventMarket   = "market:status"  // the market opened or closed
)

// RoomPrefix names the room of a tenant. Clients cannot choose rooms: the server joins them to their own.
const RoomPrefix = "tenant:"

// Hub is the Socket.IO server with one room per tenant.
type Hub struct {
	IO      *socket.Server
	Tenants TenantResolver
	Pricer  Pricer // optional
	Store   Store
	Cal     Calendar
	MaxAge  time.Duration // rate older than this while the market is open is stale
	Log     *slog.Logger
	Now     func() time.Time
	// TrustProxy makes the hub believe X-Forwarded-Host. Set it only when every connection comes through a
	// reverse proxy that overwrites that header; otherwise a client could name another tenant's domain.
	TrustProxy bool

	mu        sync.Mutex
	rooms     map[string]map[socket.SocketId]struct{} // tenant uuid -> connected socket ids
	staleSent map[Metal]bool
	lastOpen  *bool
}

// NewHub builds the Socket.IO server. Mount Handler() at /socket.io/.
func NewHub(h *Hub) *Hub {
	if h.Log == nil {
		h.Log = slog.Default()
	}
	if h.MaxAge <= 0 {
		h.MaxAge = 30 * time.Second
	}
	h.rooms = map[string]map[socket.SocketId]struct{}{}
	h.staleSent = map[Metal]bool{}
	opts := socket.DefaultServerOptions()
	h.IO = socket.NewServer(nil, opts)
	h.IO.Use(h.authenticate)
	h.IO.On("connection", h.onConnect)
	return h
}

// Handler serves the Socket.IO endpoints.
func (h *Hub) Handler() http.Handler { return h.IO.ServeHandler(nil) }

func (h *Hub) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

// Rooms returns the number of connected sockets per tenant uuid.
func (h *Hub) Rooms() map[string]int {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make(map[string]int, len(h.rooms))
	for k, v := range h.rooms {
		out[k] = len(v)
	}
	return out
}

// authenticate identifies the tenant from the handshake: the baked-in uuid for the app, the host for the web.
func (h *Hub) authenticate(s *socket.Socket, next func(*socket.ExtendedError)) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	hs := s.Handshake()
	var t Tenant
	var err error
	if id, ok := hs.Auth["tenant"].(string); ok && id != "" {
		t, err = h.Tenants.ByUUID(ctx, id)
	} else if host := hostOfRequest(s, h.TrustProxy); host != "" {
		t, err = h.Tenants.ByDomain(ctx, host)
	} else {
		err = ErrUnknownTenant
	}
	switch {
	case err == ErrUnknownTenant:
		next(socket.NewExtendedError("unknown_tenant", nil))
		return
	case err != nil:
		h.Log.Error("tenant lookup", "error", err)
		next(socket.NewExtendedError("unavailable", nil))
		return
	case t.Status == "suspended":
		next(socket.NewExtendedError("tenant_suspended", nil))
		return
	}
	s.SetData(t)
	next(nil)
}

// hostOfRequest names the host the client asked for. Go keeps the Host header out of the header map, so it is
// read from the request itself.
func hostOfRequest(s *socket.Socket, trustProxy bool) string {
	reqHost := ""
	if r := s.Request().Request(); r != nil {
		reqHost = r.Host
	}
	return hostOfHeaders(s.Handshake().Headers, reqHost, trustProxy)
}

// hostOfHeaders picks the host. X-Forwarded-Host counts only when trustProxy is set; then the request's own Host;
// then Origin, which browsers send on a cross-origin socket and on websocket upgrades.
func hostOfHeaders(headers map[string]any, reqHost string, trustProxy bool) string {
	hd := types.IncomingHttpHeaders(headers).Header()
	host := ""
	if trustProxy {
		host = hd.Get("X-Forwarded-Host")
	}
	if host == "" {
		host = reqHost
	}
	if host == "" {
		host = hd.Get("Host")
	}
	if host == "" {
		// Browsers always send Origin on a cross-origin socket and on websocket upgrades.
		host = strings.TrimPrefix(strings.TrimPrefix(hd.Get("Origin"), "https://"), "http://")
	}
	if i := strings.Index(host, ","); i >= 0 {
		host = host[:i]
	}
	host = strings.ToLower(strings.TrimSpace(host))
	if i := strings.LastIndex(host, ":"); i > 0 && !strings.Contains(host[i:], "]") {
		host = host[:i]
	}
	return host
}

func (h *Hub) onConnect(args ...any) {
	s := args[0].(*socket.Socket)
	t, ok := s.Data().(Tenant)
	if !ok {
		s.Disconnect(true)
		return
	}
	s.Join(socket.Room(RoomPrefix + t.UUID))
	h.mu.Lock()
	if h.rooms[t.UUID] == nil {
		h.rooms[t.UUID] = map[socket.SocketId]struct{}{}
	}
	id := s.Id()
	h.rooms[t.UUID][id] = struct{}{}
	h.mu.Unlock()
	// Keyed by socket id, so a repeated disconnect event cannot take another client's place.
	s.On("disconnect", func(...any) {
		h.mu.Lock()
		delete(h.rooms[t.UUID], id)
		if len(h.rooms[t.UUID]) == 0 {
			delete(h.rooms, t.UUID)
		}
		h.mu.Unlock()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = s.Emit(EventSnapshot, h.snapshot(ctx, t.UUID))
}

func (h *Hub) market(ctx context.Context) Market {
	extra, err := h.Store.Holidays(ctx)
	if err != nil {
		h.Log.Warn("holidays", "error", err)
	}
	return h.Cal.Status(h.now(), extra)
}

func (h *Hub) stale(r Rate, m Market) bool {
	return m.Open && h.now().Sub(r.AsOf) > h.MaxAge
}

func (h *Hub) payload(ctx context.Context, tenant string, r Rate, m Market) map[string]any {
	p := map[string]any{
		"metal":        string(r.Metal),
		"rate_paise_g": r.RatePaiseG,
		"as_of":        r.AsOf.Format(time.RFC3339),
		"stale":        h.stale(r, m),
	}
	if h.Pricer != nil {
		if d, ok := h.Pricer.Display(ctx, tenant, r.Metal, r.RatePaiseG); ok {
			p["display"] = d
		}
	}
	return p
}

func (h *Hub) snapshot(ctx context.Context, tenant string) map[string]any {
	m := h.market(ctx)
	list := []map[string]any{}
	for _, metal := range Metals {
		r, ok, err := h.Store.Latest(ctx, metal)
		if err != nil || !ok {
			continue
		}
		list = append(list, h.payload(ctx, tenant, r, m))
	}
	return map[string]any{"market": m, "rates": list}
}

// Publish sends a new rate to every tenant room that has a connected client.
func (h *Hub) Publish(ctx context.Context, r Rate, m Market) {
	h.mu.Lock()
	// Only a fresh rate ends an outage: one stamped older than the limit leaves it flagged.
	recovered := false
	if !h.stale(r, m) {
		recovered = h.staleSent[r.Metal]
		h.staleSent[r.Metal] = false
	}
	tenants := make([]string, 0, len(h.rooms))
	for t := range h.rooms {
		tenants = append(tenants, t)
	}
	h.mu.Unlock()
	if recovered {
		h.Log.Info("fresh rates again", "metal", string(r.Metal))
	}
	for _, t := range tenants {
		_ = h.IO.To(socket.Room(RoomPrefix+t)).Emit(EventTick, h.payload(ctx, t, r, m))
	}
}

// Maintain runs one housekeeping pass: publish market open and close, and flag stale rates once per metal.
func (h *Hub) Maintain(ctx context.Context) {
	m := h.market(ctx)
	if err := h.Store.SaveMarket(ctx, m); err != nil {
		// The API stops dynamic quotes when this key expires, so a failure here must be visible.
		h.Log.Error("save market state", "error", err)
	}
	h.mu.Lock()
	changed := h.lastOpen == nil || *h.lastOpen != m.Open
	first := h.lastOpen == nil
	open := m.Open
	h.lastOpen = &open
	h.mu.Unlock()
	if changed && !first {
		_ = h.IO.Emit(EventMarket, m)
	}
	for _, metal := range Metals {
		r, ok, err := h.Store.Latest(ctx, metal)
		if err != nil || !ok {
			continue
		}
		if !h.stale(r, m) {
			// Fresh again, or the market closed: re-arm so the next outage is flagged once more.
			h.mu.Lock()
			h.staleSent[metal] = false
			h.mu.Unlock()
			continue
		}
		h.mu.Lock()
		sent := h.staleSent[metal]
		h.staleSent[metal] = true
		h.mu.Unlock()
		if !sent {
			// The same moment the clients are told: one line per outage, for whoever watches the log.
			h.Log.Error("ALERT no fresh rate while the market is open", "metal", string(metal),
				"as_of", r.AsOf.Format(time.RFC3339), "max_age_s", int(h.MaxAge.Seconds()))
			_ = h.IO.Emit(EventStale, map[string]any{
				"metal": string(metal), "as_of": r.AsOf.Format(time.RFC3339), "max_age_s": int(h.MaxAge.Seconds()),
			})
		}
	}
}

// StaleMetals lists the metals with no fresh rate while the market is open: the rule of rates:stale, read from the
// store so the answer is right after a restart too. A store that has never held any rate counts as stale.
func (h *Hub) StaleMetals(ctx context.Context) ([]Metal, error) {
	m := h.market(ctx)
	if !m.Open {
		return nil, nil
	}
	var stale []Metal
	seen := false
	for _, metal := range Metals {
		r, ok, err := h.Store.Latest(ctx, metal)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		seen = true
		if h.stale(r, m) {
			stale = append(stale, metal)
		}
	}
	if !seen {
		return Metals, nil
	}
	return stale, nil
}

// Run calls Maintain every interval until ctx ends.
func (h *Hub) Run(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	h.Maintain(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			h.Maintain(ctx)
		}
	}
}

// Close shuts the Socket.IO server down.
func (h *Hub) Close() { h.IO.Close(nil) }
