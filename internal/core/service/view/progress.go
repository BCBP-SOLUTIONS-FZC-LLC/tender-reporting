package view

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/view"
)

var errNoIdentity = errors.New("the request carries no identity")

// need is a peer answer a pass of the progress view cannot do without.
type need int

const (
	needNothing need = iota
	needGrant
	needCatalog
)

// known holds what the peers have answered, so a pass asks for each at most once.
type known struct {
	granted  *bool
	tenderBD *bool
}

// Progress reads a Tender's progress view for the reader in ctx. Each pass reads the standing and, when it has what it
// needs, the view, in one repeatable-read transaction. A restricted Tender needs the reader's grant from the Tender ACL
// Service and an ordinary one the Catalog's Tender/BD department when no other standing holds; both are asked outside
// any transaction (LLD §7.3), and the next pass reads again, since the Tender may have been restricted meanwhile.
func (s *Service) Progress(ctx context.Context, tenderID uuid.UUID) (view.Progress, error) {
	id, ok := identity.From(ctx)
	if !ok {
		return view.Progress{}, errcode.Wrap(errcode.InternalError, "", errNoIdentity)
	}
	var k known
	for {
		var (
			out  view.Progress
			next need
		)
		err := s.d.Tx.RunInSnapshot(ctx, id.TenantID, func(ctx context.Context) (err error) {
			out, next, err = s.pass(ctx, id, tenderID, k)
			return err
		})
		if err != nil || next == needNothing {
			return out, err
		}
		switch next { //nolint:exhaustive // needNothing returned above
		case needGrant:
			granted, err := s.grants(ctx, id, []uuid.UUID{tenderID})
			if err != nil {
				return view.Progress{}, err
			}
			has := len(granted) > 0
			k.granted = &has
		case needCatalog:
			depts, err := s.d.Departments.SystemDepartments(ctx, id.TenantID)
			if err != nil {
				return view.Progress{}, fmt.Errorf("resolve the system departments: %w", err)
			}
			is := depts.TenderBD != uuid.Nil && id.LevelIn(depts.TenderBD) != identity.LevelNone
			k.tenderBD = &is
		}
	}
}

// pass reads the Tender's standing for the reader (LLD §2.4) and, with standing, the view.
func (s *Service) pass(ctx context.Context, id identity.Identity, tenderID uuid.UUID, k known) (view.Progress, need, error) {
	g, err := s.open(ctx, id.TenantID)
	if err != nil {
		return view.Progress{}, needNothing, err
	}
	st, err := s.d.Store.TenderStanding(ctx, id.TenantID, g.generation, tenderID, id.UserID, slices.Collect(maps.Keys(id.Departments)))
	if err != nil {
		return view.Progress{}, needNothing, fmt.Errorf("read the standing: %w", err)
	}
	notFound := errcode.New(errcode.TenderNotFound, "")
	switch {
	case !st.Found:
		return view.Progress{}, needNothing, notFound
	case st.Restricted:
		if k.granted == nil {
			return view.Progress{}, needGrant, nil
		}
		if !*k.granted {
			return view.Progress{}, needNothing, notFound
		}
	case id.IsTenderAdmin(), id.IsTenantAdmin(), st.ByDepartment, st.ByOpenTask, k.tenderBD != nil && *k.tenderBD:
	case len(id.Departments) == 0, k.tenderBD != nil:
		return view.Progress{}, needNothing, notFound
	default:
		return view.Progress{}, needCatalog, nil
	}
	rows, err := s.d.Store.Progress(ctx, id.TenantID, g.generation, tenderID)
	if err != nil {
		return view.Progress{}, needNothing, fmt.Errorf("read the progress view: %w", err)
	}
	return view.Progress{TenderID: tenderID, AsOf: g.asOf, Deliverables: rows}, needNothing, nil
}
