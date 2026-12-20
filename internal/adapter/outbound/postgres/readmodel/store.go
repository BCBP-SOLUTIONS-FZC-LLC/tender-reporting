// Package readmodel writes the read model's rows under the ordering rules of LLD §2.2, in the transaction of the context.
package readmodel

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres/readmodel/sqlcgen"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/readmodel"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

type Store struct {
	pool *pgcommon.Pool
}

var _ port.ReadModel = (*Store)(nil)

func New(pool *pgcommon.Pool) *Store { return &Store{pool: pool} }

func (s *Store) run(ctx context.Context, fn func(q *sqlcgen.Queries) error) error {
	return postgres.Exec(ctx, s.pool, func(db postgres.DBTX) error { return fn(sqlcgen.New(db)) })
}

func (s *Store) LockTenant(ctx context.Context, tenantID uuid.UUID) (port.TenantGate, bool, error) {
	var gate port.TenantGate
	found := true
	err := s.run(ctx, func(q *sqlcgen.Queries) error {
		row, err := q.LockTenantState(ctx, tenantID)
		if err == pgx.ErrNoRows {
			found = false
			return nil
		}
		if err != nil {
			return err //nolint:wrapcheck // the caller names the operation
		}
		gate = port.TenantGate{CurrentGeneration: row.CurrentGeneration, RestoreCutoff: row.RestoreCutoff, DeletedAt: row.DeletedAt}
		if row.RebuildingGeneration.Valid {
			g := row.RebuildingGeneration.Int32
			gate.RebuildingGeneration = &g
		}
		return nil
	})
	return gate, found, err
}

func (s *Store) RequestFirstRebuild(ctx context.Context, tenantID uuid.UUID) error {
	return s.run(ctx, func(q *sqlcgen.Queries) error { return q.InsertTenantForFirstEvent(ctx, tenantID) })
}

func (s *Store) RaiseLastApplied(ctx context.Context, tenantID uuid.UUID, at time.Time) error {
	return s.run(ctx, func(q *sqlcgen.Queries) error {
		return q.RaiseLastAppliedAt(ctx, sqlcgen.RaiseLastAppliedAtParams{TenantID: tenantID, AppliedAt: at})
	})
}

// Apply writes one command to one generation. A command type the store does not know is a programming error.
func (s *Store) Apply(ctx context.Context, tenantID uuid.UUID, generation int32, cmd readmodel.Command) error {
	return s.run(ctx, func(q *sqlcgen.Queries) error {
		switch c := cmd.(type) {
		case readmodel.TenderState, readmodel.TenderDetails, readmodel.TenderDepartments, readmodel.TenderReceived, readmodel.TenderRestricted:
			return applyTender(ctx, q, tenantID, generation, c)
		case readmodel.Deliverable, readmodel.DeliverableAbandoned, readmodel.Section, readmodel.Record, readmodel.Outcome, readmodel.ExchangeRates:
			return applyRows(ctx, q, tenantID, generation, c)
		case readmodel.TaskCreated, readmodel.TaskClaimed, readmodel.TaskReassigned, readmodel.TaskEnded:
			return applyTask(ctx, q, tenantID, generation, c)
		}
		return fmt.Errorf("readmodel store: unknown command %T", cmd)
	})
}

func applyTender(ctx context.Context, q *sqlcgen.Queries, tenantID uuid.UUID, generation int32, cmd readmodel.Command) error {
	switch c := cmd.(type) {
	case readmodel.TenderState:
		return q.UpsertTenderState(ctx, sqlcgen.UpsertTenderStateParams{
			TenantID: tenantID, Generation: generation, TenderID: c.TenderID, State: &c.State, HeldFromState: c.HeldFromState,
			StateChangedAt: &c.StateChangedAt, TerminalAt: c.TerminalAt, Seq: c.Seq,
		})
	case readmodel.TenderDetails:
		return q.UpsertTenderDetails(ctx, sqlcgen.UpsertTenderDetailsParams{
			TenantID: tenantID, Generation: generation, TenderID: c.TenderID, ClientID: c.ClientID, BdOwnerUserID: c.BDOwnerUserID,
			Sector: c.Sector, Region: c.Region, EstimatedValue: c.EstimatedValue, EstimatedValueCurrency: c.Currency,
			SubmissionDeadline: c.SubmissionDeadline, Seq: c.Seq,
		})
	case readmodel.TenderDepartments:
		return q.UpsertTenderDepartments(ctx, sqlcgen.UpsertTenderDepartmentsParams{
			TenantID: tenantID, Generation: generation, TenderID: c.TenderID, SharedDepartmentIds: c.SharedDepartmentIDs,
			Version: c.Version, Seq: c.Seq,
		})
	case readmodel.TenderReceived:
		return q.SetTenderReceivedAt(ctx, sqlcgen.SetTenderReceivedAtParams{
			TenantID: tenantID, Generation: generation, TenderID: c.TenderID, ReceivedAt: &c.ReceivedAt,
		})
	default: // readmodel.TenderRestricted: the Tender row and the Tender's outcome row (LLD §2.2 item 5)
		restricted := cmd.(readmodel.TenderRestricted)
		if err := q.SetTenderRestricted(ctx, sqlcgen.SetTenderRestrictedParams{TenantID: tenantID, Generation: generation, TenderID: restricted.TenderID}); err != nil {
			return err //nolint:wrapcheck // the caller names the operation
		}
		return q.SetOutcomeRestricted(ctx, sqlcgen.SetOutcomeRestrictedParams{TenantID: tenantID, Generation: generation, TenderID: restricted.TenderID})
	}
}

func applyRows(ctx context.Context, q *sqlcgen.Queries, tenantID uuid.UUID, generation int32, cmd readmodel.Command) error {
	switch c := cmd.(type) {
	case readmodel.Deliverable:
		if err := q.UpsertDeliverable(ctx, sqlcgen.UpsertDeliverableParams{
			TenantID: tenantID, Generation: generation, DeliverableID: c.DeliverableID, TenderID: c.TenderID, StageID: &c.StageID,
			PackageID: c.PackageID, DeliverableKey: &c.DeliverableKey, OwningDepartmentID: &c.OwningDepartmentID,
			ContributingDepartmentIds: c.ContributingDepartmentIDs, State: c.State, PrepareNodeKey: c.PrepareNodeKey,
			ReviewNodeKey: c.ReviewNodeKey, ApproveNodeKey: c.ApproveNodeKey, OwnerUserID: c.OwnerUserID, DueAt: c.DueAt,
			RecordVersion: pgtype.Int8{Int64: c.RecordVersion, Valid: true}, OccurredAt: c.OccurredAt, Seq: c.Seq,
		}); err != nil {
			return err //nolint:wrapcheck // the caller names the operation
		}
		return q.MapOpenTasksToDeliverable(ctx, sqlcgen.MapOpenTasksToDeliverableParams{TenantID: tenantID, Generation: generation, DeliverableID: c.DeliverableID})
	case readmodel.DeliverableAbandoned:
		if err := q.UpsertDeliverableAbandoned(ctx, sqlcgen.UpsertDeliverableAbandonedParams{
			TenantID: tenantID, Generation: generation, DeliverableID: c.DeliverableID, TenderID: c.TenderID, StageID: &c.StageID,
			OwningDepartmentID: &c.OwningDepartmentID, OccurredAt: c.OccurredAt, Seq: c.Seq,
		}); err != nil {
			return err //nolint:wrapcheck // the caller names the operation
		}
		return q.MapOpenTasksToDeliverable(ctx, sqlcgen.MapOpenTasksToDeliverableParams{TenantID: tenantID, Generation: generation, DeliverableID: c.DeliverableID})
	case readmodel.Section:
		return q.UpsertSection(ctx, sqlcgen.UpsertSectionParams{
			TenantID: tenantID, Generation: generation, SectionID: c.SectionID, TenderID: c.TenderID, DeliverableID: c.DeliverableID,
			SectionState: c.SectionState, OccurredAt: c.OccurredAt, Seq: c.Seq,
		})
	case readmodel.Record:
		return q.UpsertRecord(ctx, sqlcgen.UpsertRecordParams{
			TenantID: tenantID, Generation: generation, RecordID: c.RecordID, RecordType: c.RecordType, TenderID: c.TenderID,
			DeliverableID: c.DeliverableID, Kind: c.Kind, State: c.State, OccurredAt: c.OccurredAt, Seq: c.Seq,
		})
	case readmodel.Outcome:
		return upsertOutcome(ctx, q, tenantID, generation, c)
	default: // readmodel.ExchangeRates
		rates := cmd.(readmodel.ExchangeRates)
		raw, err := json.Marshal(rates.Rates)
		if err != nil {
			return fmt.Errorf("marshal rates: %w", err)
		}
		return q.UpsertExchangeRates(ctx, sqlcgen.UpsertExchangeRatesParams{
			TenantID: tenantID, Generation: generation, BaseCurrency: rates.BaseCurrency, Rates: raw, SettingsVersion: rates.SettingsVersion,
		})
	}
}

func upsertOutcome(ctx context.Context, q *sqlcgen.Queries, tenantID uuid.UUID, generation int32, c readmodel.Outcome) error {
	categories, err := json.Marshal(c.BidCostByCategory)
	if err != nil {
		return fmt.Errorf("marshal bid cost by category: %w", err)
	}
	competitors, err := json.Marshal(c.Competitors)
	if err != nil {
		return fmt.Errorf("marshal competitors: %w", err)
	}
	return q.UpsertOutcome(ctx, sqlcgen.UpsertOutcomeParams{
		TenantID: tenantID, Generation: generation, OutcomeID: c.OutcomeID, TenderID: c.TenderID, FinalState: c.FinalState,
		ClientID: c.ClientID, Sector: c.Sector, Region: c.Region, Currency: c.Currency, ReasonCategory: c.ReasonCategory,
		EstimatedValue: c.EstimatedValue, AwardedValue: c.AwardedValue, BidCostHours: c.BidCostHours,
		BidCostAmount: c.BidCostAmount, BidCostCurrency: c.BidCostCurrency, BidCostByCategory: categories,
		WithdrawnBy: c.WithdrawnBy, SubmittedAt: c.SubmittedAt, ClosedOn: pgtype.Date{Time: c.ClosedOn, Valid: true},
		Competitors: competitors, Restricted: c.Restricted, RecordVersion: c.RecordVersion, Seq: c.Seq,
	})
}

func applyTask(ctx context.Context, q *sqlcgen.Queries, tenantID uuid.UUID, generation int32, cmd readmodel.Command) error {
	var task readmodel.Task
	switch c := cmd.(type) {
	case readmodel.TaskCreated:
		task = c.Task
		if err := q.CreateTask(ctx, sqlcgen.CreateTaskParams{
			TenantID: tenantID, Generation: generation, TaskID: task.TaskID, TenderID: task.TenderID, StageID: task.StageID,
			NodeKey: task.NodeKey, DepartmentID: task.DepartmentID, AssigneeUserIds: task.AssigneeUserIDs, DueAt: c.DueAt,
		}); err != nil {
			return err //nolint:wrapcheck // the caller names the operation
		}
	case readmodel.TaskClaimed:
		task = c.Task
		if err := q.ClaimTask(ctx, sqlcgen.ClaimTaskParams{
			TenantID: tenantID, Generation: generation, TaskID: task.TaskID, TenderID: task.TenderID, StageID: task.StageID,
			NodeKey: task.NodeKey, DepartmentID: task.DepartmentID, AssigneeUserIds: task.AssigneeUserIDs, LeadUserID: &c.ClaimedBy,
		}); err != nil {
			return err //nolint:wrapcheck // the caller names the operation
		}
	case readmodel.TaskReassigned:
		task = c.Task
		if err := q.ReassignTask(ctx, sqlcgen.ReassignTaskParams{
			TenantID: tenantID, Generation: generation, TaskID: task.TaskID, TenderID: task.TenderID, StageID: task.StageID,
			NodeKey: task.NodeKey, DepartmentID: task.DepartmentID, AssigneeUserIds: task.AssigneeUserIDs, OldUserID: c.OldUserID,
			NewUserID: c.NewUserID,
		}); err != nil {
			return err //nolint:wrapcheck // the caller names the operation
		}
	default: // readmodel.TaskEnded
		ended := cmd.(readmodel.TaskEnded)
		task = ended.Task
		if err := q.EndTask(ctx, sqlcgen.EndTaskParams{
			TenantID: tenantID, Generation: generation, TaskID: task.TaskID, TenderID: task.TenderID, StageID: task.StageID,
			NodeKey: task.NodeKey, DepartmentID: task.DepartmentID, AssigneeUserIds: task.AssigneeUserIDs, EndedAt: &ended.At,
			EndReason: &ended.Reason,
		}); err != nil {
			return err //nolint:wrapcheck // the caller names the operation
		}
	}
	return q.MapTaskToDeliverable(ctx, sqlcgen.MapTaskToDeliverableParams{TenantID: tenantID, Generation: generation, TaskID: task.TaskID})
}
