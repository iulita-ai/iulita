package dashboard

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/iulita-ai/iulita/internal/auth"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/mcpclient"
)

func diagnosticHeaders(c *fiber.Ctx) {
	c.Set("Cache-Control", "no-store")
	c.Set("X-Content-Type-Options", "nosniff")
}

// Diagnostic scope never accepts an owner, principal, epoch or resource from a
// request. The repository checks the current canonical owner and generation.
func (s *Server) diagnosticScope(c *fiber.Ctx) (context.Context, diagnostics.Scope, error) {
	diagnosticHeaders(c)
	owner := getUserID(c)
	if owner == "" {
		return nil, diagnostics.Scope{}, fiber.ErrUnauthorized
	}
	if s.diagnostics == nil || !s.diagnostics.ExplainEnabled() {
		return nil, diagnostics.Scope{}, fiber.ErrNotFound
	}
	domainName := diagnostics.DomainPersonal
	resourceID := ""
	if c.Query("domain") == "mobile" {
		domainName = diagnostics.DomainMobile
	} else if c.Query("domain") == "secretary" {
		domainName = diagnostics.DomainSecretary
		resourceID = c.Query("resource_id")
	} else if c.Query("domain") != "" && c.Query("domain") != "personal" {
		return nil, diagnostics.Scope{}, fiber.ErrNotFound
	}
	conversation := c.Query("conversation_id")
	if conversation == "" {
		conversation = "web:" + owner
	}
	ctx, err := s.diagnostics.BindScope(c.UserContext(), diagnostics.Scope{OwnerID: owner, CallerID: owner, ConversationID: conversation, ResourceID: resourceID, Domain: domainName, Private: true})
	if err != nil {
		return nil, diagnostics.Scope{}, fiber.ErrNotFound
	}
	scope, ok := diagnostics.ScopeFrom(ctx)
	if !ok {
		return nil, diagnostics.Scope{}, fiber.ErrNotFound
	}
	if claims := auth.GetClaims(c); claims != nil && s.store != nil {
		epoch := claims.SecurityEpoch
		expires := time.Time{}
		if claims.ExpiresAt != nil {
			expires = claims.ExpiresAt.Time
		}
		ctx = diagnostics.WithAuthority(ctx, func(checkctx context.Context) error {
			if !expires.IsZero() && !expires.After(time.Now()) {
				return diagnostics.ErrNotFound
			}
			current, readErr := s.store.GetUser(checkctx, owner)
			if readErr != nil || current == nil || current.Disabled || current.MustChangePass || epoch != 0 && epoch != current.SecurityEpoch || epoch == 0 && current.SecurityEpoch > 1 {
				return diagnostics.ErrNotFound
			}
			return nil
		})
	}
	ctx = mcpclient.WithScope(ctx, mcpclient.Scope{OwnerID: owner, CallerID: "dashboard", ConversationID: scope.ConversationID, Private: true})
	return ctx, scope, nil
}

func diagnosticAPIError(c *fiber.Ctx, err error) error {
	if errors.Is(err, diagnostics.ErrInvalid) {
		return c.Status(400).JSON(fiber.Map{"error": "invalid diagnostic query"})
	}
	if errors.Is(err, diagnostics.ErrNotFound) || errors.Is(err, diagnostics.ErrStaleScope) {
		return c.Status(404).JSON(fiber.Map{"error": "diagnostic unavailable"})
	}
	return c.Status(503).JSON(fiber.Map{"error": "diagnostic history unavailable"})
}

func (s *Server) handleDiagnostics(c *fiber.Ctx) error {
	ctx, scope, err := s.diagnosticScope(c)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	limit := 20
	if v := c.Query("limit"); v != "" {
		limit, err = strconv.Atoi(v)
		if err != nil || limit < 1 || limit > 100 {
			return diagnosticAPIError(c, diagnostics.ErrInvalid)
		}
	}
	page, err := s.diagnostics.List(ctx, scope, diagnostics.Query{Limit: limit, RootID: c.Query("root_id")}, c.Query("cursor"))
	if err != nil {
		return diagnosticAPIError(c, err)
	}
	for i := range page.Items {
		page.Items[i].Result = diagnostics.OwnerProjection(page.Items[i].Result)
	}
	if err = s.diagnostics.CheckScope(ctx, scope); err != nil {
		return diagnosticAPIError(c, diagnostics.ErrNotFound)
	}
	return c.JSON(page)
}

func (s *Server) handleDiagnostic(c *fiber.Ctx) error {
	ctx, scope, err := s.diagnosticScope(c)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	item, err := s.diagnostics.Read(ctx, scope, c.Params("id"))
	if err != nil {
		return diagnosticAPIError(c, err)
	}
	item.Result = diagnostics.OwnerProjection(item.Result)
	if err = s.diagnostics.CheckScope(ctx, scope); err != nil {
		return diagnosticAPIError(c, diagnostics.ErrNotFound)
	}
	return c.JSON(item)
}

func (s *Server) handleDiagnosticStatus(c *fiber.Ctx) error {
	diagnosticHeaders(c)
	claims := auth.GetClaims(c)
	if claims == nil || claims.Role != domain.RoleAdmin {
		return fiber.ErrForbidden
	}
	return c.JSON(fiber.Map{"observe": s.diagnostics.ObserveEnabled(), "persist": s.diagnostics.PersistEnabled(), "explain": s.diagnostics.ExplainEnabled(), "journal": s.diagnostics.Stats(), "coverage": s.registry.DiagnosticCoverage()})
}
