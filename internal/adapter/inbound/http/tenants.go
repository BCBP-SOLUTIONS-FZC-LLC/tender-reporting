package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

// TenantService is what the three mesh routes call (LLD §4.7).
type TenantService interface {
	RequestRebuild(ctx context.Context, tenantID uuid.UUID, cutoff *time.Time) (int32, error)
	Status(ctx context.Context, tenantID uuid.UUID) (port.TenantState, error)
	Delete(ctx context.Context, tenantID uuid.UUID) error
}

// maxRebuildBody bounds the one optional field of a rebuild request.
const maxRebuildBody = 4 << 10

// tenantRoutes are the three mesh routes of LLD §4.7, each admitting the caller its table names (LLD §6.2).
func tenantRoutes(s Services) Routes {
	h := tenantHandlers{svc: s.Tenants}
	return Routes{Internal: []Route{
		{Method: http.MethodDelete, Path: "/tenants/:tenant_id/read-model", Callers: []string{s.Callers.TenderDeparture}, Handlers: []gin.HandlerFunc{h.deleteReadModel}},
		{Method: http.MethodPost, Path: "/tenants/:tenant_id/rebuild", Callers: []string{s.Callers.Operator}, Handlers: []gin.HandlerFunc{h.startRebuild}},
		{Method: http.MethodGet, Path: "/tenants/:tenant_id/rebuild", Callers: []string{s.Callers.Operator}, Handlers: []gin.HandlerFunc{h.getRebuild}},
	}}
}

type tenantHandlers struct{ svc TenantService }

func (h tenantHandlers) deleteReadModel(c *gin.Context) {
	if err := h.svc.Delete(c.Request.Context(), Caller(c).TenantID); err != nil {
		AbortWithError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
	c.Writer.WriteHeaderNow()
}

// rebuildRequest holds the cutoff as raw JSON so that an explicit null, which the schema does not allow, is told from an
// absent field.
type rebuildRequest struct {
	Cutoff json.RawMessage `json:"cutoff"`
}

// readRebuildRequest reads the optional body: nothing, or one object with only a cutoff.
func readRebuildRequest(c *gin.Context) (*time.Time, error) {
	// One byte past the bound tells a longer body from one that fills it; a cut body could lose its cutoff.
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, maxRebuildBody+1))
	if err != nil {
		return nil, errcode.New(errcode.ValidationFailed, "The body cannot be read.")
	}
	if len(raw) > maxRebuildBody {
		return nil, errcode.New(errcode.ValidationFailed, "The body is longer than a rebuild request can be.")
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, nil
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, errcode.New(errcode.ValidationFailed, "The body is not a rebuild request.")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var in rebuildRequest
	if err := dec.Decode(&in); err != nil {
		return nil, errcode.New(errcode.ValidationFailed, "The body is not a rebuild request.").
			WithFields(errcode.FieldError{Field: "cutoff", Message: "a date-time, and no other field"})
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errcode.New(errcode.ValidationFailed, "The body is not one rebuild request.")
	}
	if in.Cutoff == nil {
		return nil, nil
	}
	var cutoff time.Time
	if err := json.Unmarshal(in.Cutoff, &cutoff); err != nil || string(in.Cutoff) == "null" {
		return nil, errcode.New(errcode.ValidationFailed, "The cutoff is not a date-time.").
			WithFields(errcode.FieldError{Field: "cutoff", Message: "a date-time"})
	}
	utc := cutoff.UTC()
	return &utc, nil
}

func (h tenantHandlers) startRebuild(c *gin.Context) {
	cutoff, err := readRebuildRequest(c)
	if err != nil {
		AbortWithError(c, err)
		return
	}
	next, err := h.svc.RequestRebuild(c.Request.Context(), Caller(c).TenantID, cutoff)
	if err != nil {
		AbortWithError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"next_generation": next})
}

// rebuildStatus is the answer of LLD §4.7: every field is present, null when unset.
type rebuildStatus struct {
	CurrentGeneration    int32      `json:"current_generation"`
	RebuildingGeneration *int32     `json:"rebuilding_generation"`
	RebuildRequestedAt   *time.Time `json:"rebuild_requested_at"`
	RebuildLeaseUntil    *time.Time `json:"rebuild_lease_until"`
	RestoreCutoff        *time.Time `json:"restore_cutoff"`
	SeededAt             *time.Time `json:"seeded_at"`
	LastAppliedAt        *time.Time `json:"last_applied_at"`
	DeletedAt            *time.Time `json:"deleted_at"`
}

func utcOf(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

func (h tenantHandlers) getRebuild(c *gin.Context) {
	s, err := h.svc.Status(c.Request.Context(), Caller(c).TenantID)
	if err != nil {
		AbortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, rebuildStatus{
		CurrentGeneration: s.CurrentGeneration, RebuildingGeneration: s.RebuildingGeneration,
		RebuildRequestedAt: utcOf(s.RebuildRequestedAt), RebuildLeaseUntil: utcOf(s.RebuildLeaseUntil),
		RestoreCutoff: utcOf(s.RestoreCutoff), SeededAt: utcOf(s.SeededAt), LastAppliedAt: utcOf(s.LastAppliedAt), DeletedAt: utcOf(s.DeletedAt),
	})
}
