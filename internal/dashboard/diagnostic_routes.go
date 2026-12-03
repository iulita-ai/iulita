package dashboard

import (
	"context"
	"errors"
	"mime"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/adaptor"
	"github.com/iulita-ai/iulita/internal/auth"
	"github.com/iulita-ai/iulita/internal/diagnosticruntime"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/domain"
)

// DiagnosticPlanner is the reviewed, scope-bound native execution boundary.
// HTTP and tool adapters select targets, never executable steps or principals.
type DiagnosticPlanner interface {
	Capabilities(context.Context, diagnostics.Scope, diagnosticruntime.Target) (diagnosticruntime.Capabilities, error)
	Propose(context.Context, diagnostics.Scope, diagnosticruntime.Request) (diagnostics.Plan, error)
	Get(context.Context, diagnostics.Scope, string) (diagnostics.Plan, error)
	Execute(context.Context, diagnostics.Scope, string, string, uint64, string) (diagnostics.Plan, error)
	Cancel(context.Context, diagnostics.Scope, string) (diagnostics.Plan, error)
}

type diagnosticRateWindow struct {
	started  time.Time
	requests int
}
type diagnosticRequestLimiter struct {
	mu     sync.Mutex
	owners map[string]diagnosticRateWindow
}

func (l *diagnosticRequestLimiter) allow(owner string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.owners == nil {
		l.owners = make(map[string]diagnosticRateWindow)
	}
	for key, window := range l.owners {
		if now.Sub(window.started) >= time.Minute {
			delete(l.owners, key)
		}
	}
	window, exists := l.owners[owner]
	if !exists {
		if len(l.owners) >= 1024 {
			return false
		}
		window.started = now
	}
	if window.requests >= 30 {
		return false
	}
	window.requests++
	l.owners[owner] = window
	return true
}

func (s *Server) registerDiagnosticRoutes(api fiber.Router) {
	g := api.Group("/diagnostics", s.diagnosticRequestAccess)
	g.Get("", s.handleDiagnostics)
	g.Get("/summary", s.handleDiagnosticSummary)
	g.Get("/operations", s.handleDiagnostics)
	g.Get("/operations/:id", s.handleDiagnostic)
	g.Get("/capabilities", s.handleDiagnosticCapabilities)
	g.Get("/metrics", s.handleDiagnosticMetrics)
	g.Get("/plans/:id", s.handleDiagnosticPlan)
	g.Post("/plans", s.diagnosticMutation, s.handleCreateDiagnosticPlan)
	g.Post("/plans/:id/execute", s.diagnosticMutation, s.handleExecuteDiagnosticPlan)
	g.Post("/plans/:id/cancel", s.diagnosticMutation, s.handleCancelDiagnosticPlan)
	g.Post("/exports/preview", s.diagnosticMutation, s.handleDiagnosticExportPreview)
	g.Post("/exports", s.diagnosticMutation, s.handleDiagnosticExport)
	g.Get("/:id", s.handleDiagnostic) // compatibility with the first passive release.
}

func (s *Server) diagnosticResponseBoundary(c *fiber.Ctx) error {
	if !strings.HasPrefix(c.Path(), "/api/diagnostics") && c.Path() != "/api/diagnostic-status" {
		return c.Next()
	}
	diagnosticHeaders(c)
	err := c.Next()
	status := c.Response().StatusCode()
	var statusErr *fiber.Error
	if errors.As(err, &statusErr) {
		status = statusErr.Code
	}
	if s.diagnostics != nil {
		switch status {
		case fiber.StatusUnauthorized:
			s.diagnostics.ObserveAggregate(diagnostics.FamilyDiagnostic, diagnostics.CategoryAuthentication)
		case fiber.StatusForbidden:
			s.diagnostics.ObserveAggregate(diagnostics.FamilyDiagnostic, diagnostics.CategoryAuthorization)
		case fiber.StatusTooManyRequests:
			s.diagnostics.ObserveAggregate(diagnostics.FamilyDiagnostic, diagnostics.CategoryRateLimit)
		}
	}
	return err
}

func (s *Server) diagnosticCurrentUser(c *fiber.Ctx, mutation bool) (*domain.User, error) {
	claims := auth.GetClaims(c)
	if claims == nil || claims.UserID == "" || s.store == nil {
		return nil, fiber.ErrUnauthorized
	}
	ctx, cancel := context.WithTimeout(c.UserContext(), time.Second)
	defer cancel()
	user, err := s.store.GetUser(ctx, claims.UserID)
	if err != nil || user == nil || user.ID != claims.UserID || user.Disabled {
		return nil, fiber.ErrUnauthorized
	}
	if user.MustChangePass {
		return nil, fiber.ErrForbidden
	}
	if claims.SecurityEpoch != 0 && claims.SecurityEpoch != user.SecurityEpoch || claims.SecurityEpoch == 0 && (mutation || user.SecurityEpoch > 1) {
		return nil, fiber.ErrUnauthorized
	}
	// Administrative metadata follows the current role, never a stale JWT role.
	claims.Role = user.Role
	return user, nil
}

func (s *Server) diagnosticRequestAccess(c *fiber.Ctx) error {
	diagnosticHeaders(c)
	user, err := s.diagnosticCurrentUser(c, false)
	if err != nil {
		return err
	}
	if !s.diagnosticRequests.allow(user.ID, time.Now()) {
		c.Set("Retry-After", "60")
		return c.SendStatus(fiber.StatusTooManyRequests)
	}
	return c.Next()
}

// Bearer authentication is mandatory at registration; cookies are never
// accepted. JSON and same-origin browser checks additionally reject ambient
// form/cross-site requests before any plan or export is read or created.
func (s *Server) diagnosticMutation(c *fiber.Ctx) error {
	if _, err := s.diagnosticCurrentUser(c, true); err != nil {
		return err
	}
	if !strings.HasPrefix(c.Get("Authorization"), "Bearer ") {
		return fiber.ErrUnauthorized
	}
	mediaType, _, err := mime.ParseMediaType(c.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return fiber.ErrUnsupportedMediaType
	}
	if len(c.Body()) > 16<<10 {
		return fiber.ErrRequestEntityTooLarge
	}
	if site := c.Get("Sec-Fetch-Site"); site == "cross-site" {
		return fiber.ErrForbidden
	}
	if origin := c.Get("Origin"); origin != "" {
		u, parseErr := url.Parse(origin)
		if parseErr != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" || u.Scheme != c.Protocol() || !strings.EqualFold(u.Host, c.Hostname()) {
			return fiber.ErrForbidden
		}
	}
	return c.Next()
}

func (s *Server) handleDiagnosticMetrics(c *fiber.Ctx) error {
	user, err := s.diagnosticCurrentUser(c, false)
	if err != nil {
		return err
	}
	if user.Role != domain.RoleAdmin {
		return fiber.ErrForbidden
	}
	if s.diagnosticMetrics == nil {
		return fiber.ErrNotFound
	}
	return adaptor.HTTPHandler(s.diagnosticMetrics)(c)
}
