// Package readmodel writes the read model's rows under the ordering rules of LLD §2.2, in the transaction of the context.
package readmodel

import (
	"context"
	"encoding/json"
	"errors"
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

// texts sends a list of ids as text, which the statement casts to uuid[]: a pool in PgBouncer mode has no prepared
// statement to give the driver the parameter's type (LLD §6.1 item 1).
func texts(ids []uuid.UUID) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = id.String()
	}
	return out
}

func (s *Store) run(ctx context.Context, fn func(q *sqlcgen.Queries) error) error {
	return postgres.Exec(ctx, s.pool, func(db postgres.DBTX) error { return fn(sqlcgen.New(db)) })
}

// chain runs the statements of one command in order and stops at the first failure.
func chain(steps ...func() error) error {
	for _, step := range steps {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

// jsonOf encodes a column value made of strings and numbers only, which cannot fail to encode.
func jsonOf(v any) json.RawMessage {
	raw, _ := json.Marshal(v)
	return raw
}

func (s *Store) LockTenant(ctx context.Context, tenantID uuid.UUID) (port.TenantGate, bool, error) {
	var gate port.TenantGate
	err := s.run(ctx, func(q *sqlcgen.Queries) error {
		row, err := q.LockTenantState(ctx, tenantID)
		if err == nil {
			gate = port.TenantGate{CurrentGeneration: row.CurrentGeneration, RestoreCutoff: row.RestoreCutoff, DeletedAt: row.DeletedAt}
			if row.RebuildingGeneration.Valid {
				g := row.RebuildingGeneration.Int32
				gate.RebuildingGeneration = &g
			}
		}
		return err //nolint:wrapcheck // the caller names the operation
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return gate, false, nil
	}
	return gate, err == nil, err
}

func (s *Store) RequestFirstRebuild(ctx context.Context, tenantID uuid.UUID) error {
	return s.run(ctx, func(q *sqlcgen.Queries) error { return q.InsertTenantForFirstEvent(ctx, tenantID) })
}

func (s *Store) RaiseLastApplied(ctx context.Context, tenantID uuid.UUID, at time.Time) error {
	return s.run(ctx, func(q *sqlcgen.Queries) error {
		return q.RaiseLastAppliedAt(ctx, sqlcgen.RaiseLastAppliedAtParams{TenantID: tenantID, AppliedAt: at})
	})
}

// Purge deletes up to batch rows of each table of the tenant (LLD §2.3 items 4.4 and 9).
func (s *Store) Purge(ctx context.Context, tenantID uuid.UUID, everything bool, batch int) (bool, error) {
	more := false
	err := s.run(ctx, func(q *sqlcgen.Queries) error {
		size := int32(batch) //nolint:gosec // a fixed batch size
		purges := []func() (int64, error){
			func() (int64, error) {
				return q.PurgeTenders(ctx, sqlcgen.PurgeTendersParams{TenantID: tenantID, Everything: everything, Batch: size})
			},
			func() (int64, error) {
				return q.PurgeDeliverables(ctx, sqlcgen.PurgeDeliverablesParams{TenantID: tenantID, Everything: everything, Batch: size})
			},
			func() (int64, error) {
				return q.PurgeSections(ctx, sqlcgen.PurgeSectionsParams{TenantID: tenantID, Everything: everything, Batch: size})
			},
			func() (int64, error) {
				return q.PurgeRecords(ctx, sqlcgen.PurgeRecordsParams{TenantID: tenantID, Everything: everything, Batch: size})
			},
			func() (int64, error) {
				return q.PurgeOutcomes(ctx, sqlcgen.PurgeOutcomesParams{TenantID: tenantID, Everything: everything, Batch: size})
			},
			func() (int64, error) {
				return q.PurgeTasks(ctx, sqlcgen.PurgeTasksParams{TenantID: tenantID, Everything: everything, Batch: size})
			},
			func() (int64, error) {
				return q.PurgeExchangeRates(ctx, sqlcgen.PurgeExchangeRatesParams{TenantID: tenantID, Everything: everything, Batch: size})
			},
		}
		for _, purge := range purges {
			n, err := purge()
			if err != nil {
				return err
			}
			more = more || n >= int64(batch)
		}
		return nil
	})
	return more, err
}

// Apply writes one command to one generation. A command type the store does not know is a programming error.
func (s *Store) Apply(ctx context.Context, tenantID uuid.UUID, generation int32, cmd readmodel.Command) error {
	return s.run(ctx, func(q *sqlcgen.Queries) error {
		w := writer{ctx: ctx, q: q, tenant: tenantID, generation: generation}
		// Taken before the command writes a row: a transaction that holds rows of a Tender then holds its lock too, so
		// two transactions of one Tender cannot deadlock.
		if tenderID, ok := tenderOf(cmd); ok {
			if err := w.lockTender(tenderID); err != nil {
				return err
			}
		}
		switch c := cmd.(type) {
		case readmodel.TenderState:
			return w.tenderState(c)
		case readmodel.TenderDetails:
			return w.tenderDetails(c)
		case readmodel.TenderDepartments:
			return w.tenderDepartments(c)
		case readmodel.TenderReceived:
			return w.tenderReceived(c)
		case readmodel.TenderRestricted:
			return w.tenderRestricted(c)
		case readmodel.Deliverable:
			return w.deliverable(c)
		case readmodel.DeliverableAbandoned:
			return w.abandoned(c)
		case readmodel.Section:
			return w.section(c)
		case readmodel.Record:
			return w.record(c)
		case readmodel.Outcome:
			return w.outcome(c)
		case readmodel.ExchangeRates:
			return w.rates(c)
		case readmodel.TaskCreated:
			return w.task(c.Task, func() error {
				return q.CreateTask(ctx, sqlcgen.CreateTaskParams{
					TenantID: tenantID, Generation: generation, TaskID: c.TaskID, TenderID: c.TenderID, StageID: c.StageID, NodeKey: c.NodeKey,
					DepartmentID: c.DepartmentID, AssigneeUserIds: texts(c.AssigneeUserIDs), DueAt: c.DueAt,
				})
			})
		case readmodel.TaskClaimed:
			return w.task(c.Task, func() error {
				return q.ClaimTask(ctx, sqlcgen.ClaimTaskParams{
					TenantID: tenantID, Generation: generation, TaskID: c.TaskID, TenderID: c.TenderID, StageID: c.StageID, NodeKey: c.NodeKey,
					DepartmentID: c.DepartmentID, AssigneeUserIds: texts(c.AssigneeUserIDs), LeadUserID: &c.ClaimedBy,
				})
			})
		case readmodel.TaskLeadFilled:
			return w.task(c.Task, func() error {
				return q.FillTaskLead(ctx, sqlcgen.FillTaskLeadParams{
					TenantID: tenantID, Generation: generation, TaskID: c.TaskID, TenderID: c.TenderID, StageID: c.StageID, NodeKey: c.NodeKey,
					DepartmentID: c.DepartmentID, AssigneeUserIds: texts(c.AssigneeUserIDs), LeadUserID: &c.LeadUserID,
				})
			})
		case readmodel.TaskReassigned:
			return w.task(c.Task, func() error {
				return q.ReassignTask(ctx, sqlcgen.ReassignTaskParams{
					TenantID: tenantID, Generation: generation, TaskID: c.TaskID, TenderID: c.TenderID, StageID: c.StageID, NodeKey: c.NodeKey,
					DepartmentID: c.DepartmentID, AssigneeUserIds: texts(c.AssigneeUserIDs), OldUserID: c.OldUserID, NewUserID: c.NewUserID,
				})
			})
		case readmodel.TaskEnded:
			return w.task(c.Task, func() error {
				return q.EndTask(ctx, sqlcgen.EndTaskParams{
					TenantID: tenantID, Generation: generation, TaskID: c.TaskID, TenderID: c.TenderID, StageID: c.StageID, NodeKey: c.NodeKey,
					DepartmentID: c.DepartmentID, AssigneeUserIds: texts(c.AssigneeUserIDs), EndedAt: &c.At, EndReason: &c.Reason,
				})
			})
		}
		return fmt.Errorf("readmodel store: unknown command %T", cmd)
	})
}

// writer carries what every statement of one command shares.
type writer struct {
	ctx        context.Context //nolint:containedctx // scoped to one command
	q          *sqlcgen.Queries
	tenant     uuid.UUID
	generation int32
}

func (w writer) tenderState(c readmodel.TenderState) error {
	return w.q.UpsertTenderState(w.ctx, sqlcgen.UpsertTenderStateParams{
		TenantID: w.tenant, Generation: w.generation, TenderID: c.TenderID, State: &c.State, HeldFromState: c.HeldFromState,
		StateChangedAt: &c.StateChangedAt, TerminalAt: c.TerminalAt, Seq: c.Seq,
	})
}

func (w writer) tenderDetails(c readmodel.TenderDetails) error {
	return w.q.UpsertTenderDetails(w.ctx, sqlcgen.UpsertTenderDetailsParams{
		TenantID: w.tenant, Generation: w.generation, TenderID: c.TenderID, ClientID: c.ClientID, BdOwnerUserID: c.BDOwnerUserID,
		Sector: c.Sector, Region: c.Region, EstimatedValue: c.EstimatedValue, EstimatedValueCurrency: c.Currency,
		SubmissionDeadline: c.SubmissionDeadline, Seq: c.Seq,
	})
}

func (w writer) tenderDepartments(c readmodel.TenderDepartments) error {
	return w.q.UpsertTenderDepartments(w.ctx, sqlcgen.UpsertTenderDepartmentsParams{
		TenantID: w.tenant, Generation: w.generation, TenderID: c.TenderID, SharedDepartmentIds: texts(c.SharedDepartmentIDs),
		Version: c.Version, Seq: c.Seq,
	})
}

func (w writer) tenderReceived(c readmodel.TenderReceived) error {
	return w.q.SetTenderReceivedAt(w.ctx, sqlcgen.SetTenderReceivedAtParams{
		TenantID: w.tenant, Generation: w.generation, TenderID: c.TenderID, ReceivedAt: &c.ReceivedAt,
	})
}

// tenderOf names the Tender whose rows cmd writes. The exchange rates belong to none.
func tenderOf(cmd readmodel.Command) (uuid.UUID, bool) {
	switch c := cmd.(type) {
	case readmodel.TenderState:
		return c.TenderID, true
	case readmodel.TenderDetails:
		return c.TenderID, true
	case readmodel.TenderDepartments:
		return c.TenderID, true
	case readmodel.TenderReceived:
		return c.TenderID, true
	case readmodel.TenderRestricted:
		return c.TenderID, true
	case readmodel.Deliverable:
		return c.TenderID, true
	case readmodel.DeliverableAbandoned:
		return c.TenderID, true
	case readmodel.Section:
		return c.TenderID, true
	case readmodel.Record:
		return c.TenderID, true
	case readmodel.Outcome:
		return c.TenderID, true
	case readmodel.TaskCreated:
		return c.TenderID, true
	case readmodel.TaskClaimed:
		return c.TenderID, true
	case readmodel.TaskLeadFilled:
		return c.TenderID, true
	case readmodel.TaskReassigned:
		return c.TenderID, true
	case readmodel.TaskEnded:
		return c.TenderID, true
	}
	return uuid.Nil, false
}

// lockTender serialises the transactions that write one Tender's rows of a generation until each ends.
func (w writer) lockTender(tenderID uuid.UUID) error {
	return w.q.LockTender(w.ctx, fmt.Sprintf("rm_tender:%s:%d:%s", w.tenant, w.generation, tenderID))
}

// tenderRestricted flags the Tender row and the Tender's outcome row (LLD §2.2 item 5).
func (w writer) tenderRestricted(c readmodel.TenderRestricted) error {
	return chain(
		func() error {
			return w.q.SetTenderRestricted(w.ctx, sqlcgen.SetTenderRestrictedParams{TenantID: w.tenant, Generation: w.generation, TenderID: c.TenderID})
		},
		func() error {
			return w.q.SetOutcomeRestricted(w.ctx, sqlcgen.SetOutcomeRestrictedParams{TenantID: w.tenant, Generation: w.generation, TenderID: c.TenderID})
		},
	)
}

// mapTasks maps the tasks waiting for the Deliverable, once its row exists (LLD §2.2 item 9).
func (w writer) mapTasks(deliverableID uuid.UUID) error {
	return w.q.MapOpenTasksToDeliverable(w.ctx, sqlcgen.MapOpenTasksToDeliverableParams{TenantID: w.tenant, Generation: w.generation, DeliverableID: deliverableID})
}

func (w writer) deliverable(c readmodel.Deliverable) error {
	return chain(
		func() error {
			return w.q.UpsertDeliverable(w.ctx, sqlcgen.UpsertDeliverableParams{
				TenantID: w.tenant, Generation: w.generation, DeliverableID: c.DeliverableID, TenderID: c.TenderID, StageID: &c.StageID,
				PackageID: c.PackageID, DeliverableKey: &c.DeliverableKey, OwningDepartmentID: &c.OwningDepartmentID,
				ContributingDepartmentIds: texts(c.ContributingDepartmentIDs), State: c.State, PrepareNodeKey: c.PrepareNodeKey,
				ReviewNodeKey: c.ReviewNodeKey, ApproveNodeKey: c.ApproveNodeKey, OwnerUserID: c.OwnerUserID, DueAt: c.DueAt,
				RecordVersion: pgtype.Int8{Int64: c.RecordVersion, Valid: true}, OccurredAt: c.OccurredAt, Seq: c.Seq,
			})
		},
		func() error { return w.mapTasks(c.DeliverableID) },
	)
}

func (w writer) abandoned(c readmodel.DeliverableAbandoned) error {
	return chain(
		func() error {
			return w.q.UpsertDeliverableAbandoned(w.ctx, sqlcgen.UpsertDeliverableAbandonedParams{
				TenantID: w.tenant, Generation: w.generation, DeliverableID: c.DeliverableID, TenderID: c.TenderID, StageID: &c.StageID,
				OwningDepartmentID: &c.OwningDepartmentID, OccurredAt: c.OccurredAt, Seq: c.Seq,
			})
		},
		func() error { return w.mapTasks(c.DeliverableID) },
	)
}

func (w writer) section(c readmodel.Section) error {
	return w.q.UpsertSection(w.ctx, sqlcgen.UpsertSectionParams{
		TenantID: w.tenant, Generation: w.generation, SectionID: c.SectionID, TenderID: c.TenderID, DeliverableID: c.DeliverableID,
		SectionState: c.SectionState, OccurredAt: c.OccurredAt, Seq: c.Seq,
	})
}

func (w writer) record(c readmodel.Record) error {
	return w.q.UpsertRecord(w.ctx, sqlcgen.UpsertRecordParams{
		TenantID: w.tenant, Generation: w.generation, RecordID: c.RecordID, RecordType: c.RecordType, TenderID: c.TenderID,
		DeliverableID: c.DeliverableID, Kind: c.Kind, State: c.State, OccurredAt: c.OccurredAt, Seq: c.Seq,
	})
}

func (w writer) outcome(c readmodel.Outcome) error {
	return w.q.UpsertOutcome(w.ctx, sqlcgen.UpsertOutcomeParams{
		TenantID: w.tenant, Generation: w.generation, OutcomeID: c.OutcomeID, TenderID: c.TenderID, FinalState: c.FinalState,
		ClientID: c.ClientID, Sector: c.Sector, Region: c.Region, Currency: c.Currency, ReasonCategory: c.ReasonCategory,
		EstimatedValue: c.EstimatedValue, AwardedValue: c.AwardedValue, BidCostHours: c.BidCostHours,
		BidCostAmount: c.BidCostAmount, BidCostCurrency: c.BidCostCurrency, BidCostByCategory: jsonOf(c.BidCostByCategory),
		WithdrawnBy: c.WithdrawnBy, SubmittedAt: c.SubmittedAt, ClosedOn: pgtype.Date{Time: c.ClosedOn, Valid: true},
		Competitors: jsonOf(c.Competitors), Restricted: c.Restricted, RecordVersion: c.RecordVersion, Seq: c.Seq,
	})
}

func (w writer) rates(c readmodel.ExchangeRates) error {
	return w.q.UpsertExchangeRates(w.ctx, sqlcgen.UpsertExchangeRatesParams{
		TenantID: w.tenant, Generation: w.generation, BaseCurrency: c.BaseCurrency, Rates: jsonOf(c.Rates), SettingsVersion: c.SettingsVersion,
	})
}

// task writes the task statement and then maps the task to its Deliverable (LLD §2.2 item 9).
func (w writer) task(t readmodel.Task, write func() error) error {
	return chain(write, func() error {
		return w.q.MapTaskToDeliverable(w.ctx, sqlcgen.MapTaskToDeliverableParams{TenantID: w.tenant, Generation: w.generation, TaskID: t.TaskID})
	})
}
