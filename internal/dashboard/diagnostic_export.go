package dashboard

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/version"
)

const diagnosticExportLimit = 100
const diagnosticExportMaxBytes = 1 << 20

type diagnosticExportSelection struct {
	OperationID string `json:"operation_id,omitempty"`
	RootID      string `json:"root_id,omitempty"`
	Limit       int    `json:"limit,omitempty"`
}

type diagnosticExportScope struct {
	Domain         diagnostics.Domain `json:"domain"`
	ConversationID string             `json:"conversation_id"`
	ResourceID     string             `json:"resource_id,omitempty"`
	Generation     uint64             `json:"generation"`
}

// DiagnosticExportBundle contains only owner-safe control metadata. It grants
// no access to original artifacts and is not an executable repair specification.
type DiagnosticExportBundle struct {
	Version            int                       `json:"version"`
	ApplicationVersion string                    `json:"application_version"`
	Scope              diagnosticExportScope     `json:"scope"`
	Quality            diagnostics.Quality       `json:"observation_quality"`
	Items              []diagnostics.Observation `json:"items"`
	OriginalsIncluded  bool                      `json:"originals_included"`
	Executable         bool                      `json:"executable"`
}

func (s *Server) diagnosticExportSnapshot(ctx context.Context, scope diagnostics.Scope, selection diagnosticExportSelection) (snapshot DiagnosticExportBundle, hash string, size int, snapshotErr error) {
	if selection.Limit == 0 {
		selection.Limit = 20
	}
	if selection.Limit < 1 || selection.Limit > diagnosticExportLimit || selection.OperationID != "" && selection.RootID != "" {
		return DiagnosticExportBundle{}, "", 0, diagnostics.ErrInvalid
	}
	var items []diagnostics.Observation
	if selection.OperationID != "" {
		item, err := s.diagnostics.Read(ctx, scope, selection.OperationID)
		if err != nil {
			return DiagnosticExportBundle{}, "", 0, err
		}
		items = []diagnostics.Observation{item}
	} else {
		page, err := s.diagnostics.List(ctx, scope, diagnostics.Query{Limit: selection.Limit, RootID: selection.RootID}, "")
		if err != nil {
			return DiagnosticExportBundle{}, "", 0, err
		}
		items = page.Items
	}
	for i := range items {
		items[i].Result = diagnostics.OwnerProjection(items[i].Result)
		items[i].Scope = diagnostics.Scope{}
		items[i].ProcessID = ""
	}
	bundle := DiagnosticExportBundle{Version: 1, ApplicationVersion: version.String(), Scope: diagnosticExportScope{Domain: scope.Domain, ConversationID: scope.ConversationID, ResourceID: scope.ResourceID, Generation: scope.Generation}, Quality: diagnostics.QualityPartial, Items: items}
	data, err := json.Marshal(bundle)
	if err != nil || len(data) > diagnosticExportMaxBytes {
		return DiagnosticExportBundle{}, "", 0, diagnostics.ErrCapacity
	}
	if err = s.diagnostics.CheckScope(ctx, scope); err != nil {
		return DiagnosticExportBundle{}, "", 0, diagnostics.ErrNotFound
	}
	digest := sha256.Sum256(data)
	return bundle, hex.EncodeToString(digest[:]), len(data), nil
}

func (s *Server) handleDiagnosticExportPreview(c *fiber.Ctx) error {
	var selection diagnosticExportSelection
	if err := decodeDiagnosticBody(c, &selection); err != nil {
		return diagnosticPlanError(c, err)
	}
	ctx, scope, err := s.diagnosticScope(c)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	bundle, hash, bytes, err := s.diagnosticExportSnapshot(ctx, scope, selection)
	if err != nil {
		return diagnosticPlanError(c, err)
	}
	return c.JSON(fiber.Map{"preview": bundle, "expected_hash": hash, "bytes": bytes, "records": len(bundle.Items), "scope_generation": scope.Generation})
}

func (s *Server) handleDiagnosticExport(c *fiber.Ctx) error {
	var request struct {
		Selection          diagnosticExportSelection `json:"selection"`
		ExpectedHash       string                    `json:"expected_hash"`
		ExpectedGeneration uint64                    `json:"expected_generation"`
	}
	if err := decodeDiagnosticBody(c, &request); err != nil {
		return diagnosticPlanError(c, err)
	}
	ctx, scope, err := s.diagnosticScope(c)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	bundle, hash, _, err := s.diagnosticExportSnapshot(ctx, scope, request.Selection)
	if err != nil {
		return diagnosticPlanError(c, err)
	}
	if request.ExpectedHash != hash || request.ExpectedGeneration != scope.Generation {
		return diagnosticPlanError(c, diagnostics.ErrPlanConflict)
	}
	if err = s.diagnostics.CheckScope(ctx, scope); err != nil {
		return diagnosticAPIError(c, diagnostics.ErrNotFound)
	}
	c.Set("Content-Disposition", `attachment; filename="iulita-diagnostic.json"`)
	return c.JSON(bundle)
}
