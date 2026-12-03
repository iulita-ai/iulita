package dashboard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/iulita-ai/iulita/internal/auth"
	"github.com/iulita-ai/iulita/internal/diagnosticruntime"
	"github.com/iulita-ai/iulita/internal/diagnostics"
)

func decodeDiagnosticBody(c *fiber.Ctx, destination any) error {
	if len(c.Body()) == 0 || len(c.Body()) > 16<<10 {
		return diagnostics.ErrInvalid
	}
	decoder := json.NewDecoder(bytes.NewReader(c.Body()))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return diagnostics.ErrInvalid
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return diagnostics.ErrInvalid
	}
	return nil
}

func diagnosticPlanError(c *fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, diagnostics.ErrAuthorization):
		return c.Status(403).JSON(fiber.Map{"error": "diagnostic authorization required"})
	case errors.Is(err, diagnostics.ErrStalePlan), errors.Is(err, diagnostics.ErrPlanConflict):
		return c.Status(409).JSON(fiber.Map{"error": "diagnostic plan changed or expired"})
	case errors.Is(err, diagnostics.ErrCapacity):
		c.Set("Retry-After", "60")
		return c.Status(429).JSON(fiber.Map{"error": "diagnostic budget or capacity exhausted"})
	case errors.Is(err, diagnostics.ErrDisabled):
		return c.Status(404).JSON(fiber.Map{"error": "diagnostic action unavailable"})
	default:
		return diagnosticAPIError(c, err)
	}
}

func diagnosticPlanProjection(plan diagnostics.Plan) diagnostics.Plan {
	plan.Scope = diagnostics.Scope{}
	plan.ProcessID = ""
	plan.RequestDigest = ""
	plan.Steps = append([]diagnostics.PlanStep(nil), plan.Steps...)
	for i := range plan.Steps {
		if plan.Steps[i].Result != nil {
			projected := diagnostics.OwnerProjection(*plan.Steps[i].Result)
			plan.Steps[i].Result = &projected
		}
	}
	return plan
}

func (s *Server) handleCreateDiagnosticPlan(c *fiber.Ctx) error {
	var request diagnosticruntime.Request
	if err := decodeDiagnosticBody(c, &request); err != nil {
		return diagnosticPlanError(c, err)
	}
	ctx, scope, err := s.diagnosticScope(c)
	if err != nil {
		return err
	}
	if s.diagnosticRuntime == nil {
		return diagnosticPlanError(c, diagnostics.ErrDisabled)
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	plan, err := s.diagnosticRuntime.Propose(ctx, scope, request)
	if err != nil {
		return diagnosticPlanError(c, err)
	}
	if err = s.diagnostics.CheckScope(ctx, scope); err != nil {
		return diagnosticAPIError(c, diagnostics.ErrNotFound)
	}
	return c.Status(fiber.StatusCreated).JSON(diagnosticPlanProjection(plan))
}

func (s *Server) handleDiagnosticPlan(c *fiber.Ctx) error {
	ctx, scope, err := s.diagnosticScope(c)
	if err != nil {
		return err
	}
	if s.diagnosticRuntime == nil {
		return diagnosticPlanError(c, diagnostics.ErrDisabled)
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	plan, err := s.diagnosticRuntime.Get(ctx, scope, c.Params("id"))
	if err != nil {
		return diagnosticPlanError(c, err)
	}
	if err = s.diagnostics.CheckScope(ctx, scope); err != nil {
		return diagnosticAPIError(c, diagnostics.ErrNotFound)
	}
	return c.JSON(diagnosticPlanProjection(plan))
}

func (s *Server) handleExecuteDiagnosticPlan(c *fiber.Ctx) error {
	var request struct {
		ExpectedHash     string `json:"expected_hash"`
		ExpectedRevision uint64 `json:"expected_revision"`
		IdempotencyKey   string `json:"idempotency_key"`
	}
	if err := decodeDiagnosticBody(c, &request); err != nil {
		return diagnosticPlanError(c, err)
	}
	ctx, scope, err := s.diagnosticScope(c)
	if err != nil {
		return err
	}
	if s.diagnosticRuntime == nil {
		return diagnosticPlanError(c, diagnostics.ErrDisabled)
	}
	ctx, cancel := context.WithTimeout(ctx, 125*time.Second)
	defer cancel()
	plan, err := s.diagnosticRuntime.Execute(ctx, scope, c.Params("id"), request.ExpectedHash, request.ExpectedRevision, request.IdempotencyKey)
	if err != nil {
		return diagnosticPlanError(c, err)
	}
	if err = s.diagnostics.CheckScope(ctx, scope); err != nil {
		return diagnosticAPIError(c, diagnostics.ErrNotFound)
	}
	return c.JSON(diagnosticPlanProjection(plan))
}

func (s *Server) handleCancelDiagnosticPlan(c *fiber.Ctx) error {
	var request struct{}
	if err := decodeDiagnosticBody(c, &request); err != nil {
		return diagnosticPlanError(c, err)
	}
	ctx, scope, err := s.diagnosticScope(c)
	if err != nil {
		return err
	}
	if s.diagnosticRuntime == nil {
		return diagnosticPlanError(c, diagnostics.ErrDisabled)
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	plan, err := s.diagnosticRuntime.Cancel(ctx, scope, c.Params("id"))
	if err != nil {
		return diagnosticPlanError(c, err)
	}
	if err = s.diagnostics.CheckScope(ctx, scope); err != nil {
		return diagnosticAPIError(c, diagnostics.ErrNotFound)
	}
	return c.JSON(diagnosticPlanProjection(plan))
}

func (s *Server) handleDiagnosticCapabilities(c *fiber.Ctx) error {
	ctx, scope, err := s.diagnosticScope(c)
	if err != nil {
		return err
	}
	target := diagnosticruntime.Target{OperationID: c.Query("operation_id"), ResourceKind: c.Query("resource_kind"), ResourceRef: c.Query("resource_ref")}
	capabilities := diagnosticruntime.Capabilities{Target: target, Checks: []diagnosticruntime.Capability{}}
	if s.diagnosticRuntime != nil {
		capabilities, err = s.diagnosticRuntime.Capabilities(ctx, scope, target)
		if err != nil {
			return diagnosticPlanError(c, err)
		}
	}
	if err = s.diagnostics.CheckScope(ctx, scope); err != nil {
		return diagnosticAPIError(c, diagnostics.ErrNotFound)
	}
	claims := auth.GetClaims(c)
	role := ""
	if claims != nil {
		role = string(claims.Role)
	}
	reason := ""
	if !capabilities.Active {
		reason = "runtime_unavailable"
		if s.configStore != nil {
			if base := s.configStore.Base(); base != nil {
				switch base.Diagnostics.UnavailableReason {
				case "encryption_unavailable", "disabled_by_configuration":
					reason = base.Diagnostics.UnavailableReason
				}
			}
		}
	}
	return c.JSON(fiber.Map{"runtime": capabilities, "unavailable_reason": reason, "tools": s.registry.DiagnosticInventoryFor(ctx, scope.OwnerID, role)})
}

func (s *Server) handleDiagnosticSummary(c *fiber.Ctx) error {
	ctx, scope, err := s.diagnosticScope(c)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	page, err := s.diagnostics.List(ctx, scope, diagnostics.Query{Limit: 5}, "")
	if err != nil {
		return diagnosticAPIError(c, err)
	}
	for i := range page.Items {
		page.Items[i].Result = diagnostics.OwnerProjection(page.Items[i].Result)
	}
	if err = s.diagnostics.CheckScope(ctx, scope); err != nil {
		return diagnosticAPIError(c, diagnostics.ErrNotFound)
	}
	return c.JSON(fiber.Map{"history": page, "network_checked": false, "paid_checks": false})
}
