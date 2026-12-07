package dashboard

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	wsconn "github.com/fasthttp/websocket"
	"github.com/gofiber/contrib/websocket"
	"github.com/gofiber/fiber/v2"
	"github.com/iulita-ai/iulita/internal/auth"
)

const workspaceProtocol = "iulita.workspace.v1"

type workspaceTicket struct {
	owner, session, origin string
	epoch                  uint64
	expires, until         time.Time
}

type workspaceTickets struct {
	mu    sync.Mutex
	items map[[32]byte]workspaceTicket
}

func (t *workspaceTickets) issue(ticket workspaceTicket) (string, bool) {
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return "", false
	}
	token := hex.EncodeToString(secret[:])
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	owned := 0
	for key, existing := range t.items {
		if !now.Before(existing.expires) {
			delete(t.items, key)
		} else if existing.owner == ticket.owner {
			owned++
		}
	}
	if len(t.items) >= 2048 || owned >= 12 {
		return "", false
	}
	t.items[sha256.Sum256([]byte(token))] = ticket
	return token, true
}

func (t *workspaceTickets) take(token, origin string) (workspaceTicket, bool) {
	key := sha256.Sum256([]byte(token))
	t.mu.Lock()
	defer t.mu.Unlock()
	ticket, exists := t.items[key]
	if !exists || ticket.origin != origin || !time.Now().Before(ticket.expires) {
		return workspaceTicket{}, false
	}
	delete(t.items, key)
	return ticket, true
}

func workspaceOrigin(c *fiber.Ctx) (string, bool) {
	origin := c.Get("Origin")
	scheme := c.Protocol()
	switch scheme {
	case "ws":
		scheme = "http"
	case "wss":
		scheme = "https"
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || u.Scheme != scheme || !strings.EqualFold(u.Host, c.Hostname()) ||
		u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
		return "", false
	}
	return u.Scheme + "://" + strings.ToLower(u.Host), true
}

func (w workspaceAPI) streamTicket(c *fiber.Ctx) error {
	origin, ok := workspaceOrigin(c)
	if !ok {
		return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "workspace_origin_required"})
	}
	claims := auth.GetClaims(c)
	ticket := workspaceTicket{owner: claims.UserID, session: claims.SessionID, epoch: claims.SecurityEpoch,
		origin: origin, expires: time.Now().Add(30 * time.Second), until: claims.ExpiresAt.Time}
	token, ok := w.server.workspaceTickets.issue(ticket)
	if !ok {
		return c.Status(fiber.StatusTooManyRequests).JSON(fiber.Map{"error": "workspace_capacity"})
	}
	return c.JSON(fiber.Map{"ticket": token})
}

func (w workspaceAPI) registerStream(app *fiber.App) {
	app.Get("/workspace-stream", func(c *fiber.Ctx) error {
		const header = "Sec-WebSocket-Protocol"
		origin, ok := workspaceOrigin(c)
		protocol, offered, present := strings.Cut(c.Get(header), ",")
		token := strings.TrimSpace(offered)
		if !ok || !present || strings.TrimSpace(protocol) != workspaceProtocol ||
			!strings.HasPrefix(token, "ticket.") || len(token) != len("ticket.")+64 || !websocket.IsWebSocketUpgrade(c) {
			return fiber.ErrForbidden
		}
		ticket, ok := w.server.workspaceTickets.take(strings.TrimPrefix(token, "ticket."), origin)
		if !ok || !w.streamAuthorized(c.UserContext(), ticket) {
			return fiber.ErrUnauthorized
		}
		c.Set("Cache-Control", "no-store")
		c.Locals("workspace-stream", ticket)
		return c.Next()
	}, websocket.New(w.stream, websocket.Config{Subprotocols: []string{workspaceProtocol}}))
}

func (w workspaceAPI) streamAuthorized(ctx context.Context, ticket workspaceTicket) bool {
	if !time.Now().Before(ticket.until) {
		return false
	}
	user, err := w.server.store.GetUser(ctx, ticket.owner)
	if err != nil || user == nil || user.Disabled || user.MustChangePass || user.SecurityEpoch != ticket.epoch {
		return false
	}
	revoked, err := w.service.Repo.BrowserSessionRevoked(ctx, ticket.owner, ticket.session)
	return err == nil && !revoked
}

func (w workspaceAPI) stream(c *websocket.Conn) {
	ticket, ok := c.Locals("workspace-stream").(workspaceTicket)
	if !ok {
		return
	}
	conn := c.Conn
	defer conn.Close() //nolint:errcheck // Cleanup must preserve the operation result.
	changes, stop, ok := w.service.Subscribe(ticket.owner)
	if !ok {
		return
	}
	defer stop()
	disconnected := make(chan struct{})
	conn.SetReadLimit(512)
	if conn.SetReadDeadline(time.Now().Add(45*time.Second)) != nil {
		return
	}
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(45 * time.Second))
	})
	commands := make(chan workspaceViewCommand, 8)
	private := make(chan workspacePrivateFrame, 1)
	var activation atomic.Uint64
	go func() {
		defer func() {
			activation.Add(1)
			close(disconnected)
		}()
		for {
			var command workspaceViewCommand
			if conn.ReadJSON(&command) != nil || (command.Type != "view" && command.Type != "resume") || len(command.Request) > 40 {
				return
			}
			if command.Type == "view" {
				command.activation = activation.Add(1)
			}
			select {
			case commands <- command:
			default:
				return
			}
		}
	}()
	ctx, cancel := context.WithDeadline(context.Background(), ticket.until)
	defer cancel()
	if !w.streamAuthorized(ctx, ticket) || !writeWorkspaceSignal(conn, "ready") {
		return
	}
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	// Coalesce transient chunks while ensuring the trailing signal survives.
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	var pending bool
	var cursor uint64
	var viewProof string
	var viewActivation uint64
	defer func() { w.server.workspaceViews.close(viewProof) }()
	for {
		select {
		case <-disconnected:
			return
		case <-ctx.Done():
			return
		case command := <-commands:
			if command.Type == "resume" {
				var err error
				cursor, err = strconv.ParseUint(command.Cursor, 10, 64)
				if err != nil || !w.streamAuthorized(ctx, ticket) {
					return
				}
				pending = true
				continue
			}
			viewActivation = command.activation
			w.bindView(ctx, ticket, &viewProof, command, private, func() bool {
				return activation.Load() == command.activation
			})
			if conn.SetWriteDeadline(time.Now().Add(5*time.Second)) != nil ||
				conn.WriteJSON(fiber.Map{"type": "view", "request": command.Request, "proof": viewProof}) != nil {
				return
			}
		case frame := <-private:
			if frame.Proof != viewProof || !time.Now().Before(frame.until) {
				continue
			}
			if !w.streamAuthorized(ctx, ticket) {
				return
			}
			chat, err := w.service.Repo.Get(ctx, ticket.owner, frame.Conversation)
			if err != nil || chat.Generation != frame.Generation || chat.Archived || activation.Load() != viewActivation {
				continue
			}
			if conn.SetWriteDeadline(time.Now().Add(5*time.Second)) != nil || conn.WriteJSON(frame) != nil {
				return
			}
		case <-changes:
			pending = true
		case <-tick.C:
			if pending {
				pending = false
				if !w.streamAuthorized(ctx, ticket) {
					return
				}
				events, next, reset, err := w.service.Repo.BrowserEvents(ctx, ticket.owner, cursor)
				if err != nil {
					return
				}
				cursor = next
				signal := fiber.Map{"type": "changed", "cursor": strconv.FormatUint(next, 10)}
				if reset {
					signal["type"] = "resync"
				}
				if len(events) != 0 {
					signal["events"] = events
				}
				if conn.SetWriteDeadline(time.Now().Add(5*time.Second)) != nil || conn.WriteJSON(signal) != nil {
					return
				}
			}
		case <-heartbeat.C:
			if !w.streamAuthorized(ctx, ticket) ||
				conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)) != nil {
				return
			}
		}
	}
}

func writeWorkspaceSignal(conn *wsconn.Conn, kind string) bool {
	return conn.SetWriteDeadline(time.Now().Add(5*time.Second)) == nil &&
		conn.WriteJSON(fiber.Map{"type": kind}) == nil
}
