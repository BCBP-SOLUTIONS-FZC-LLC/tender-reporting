// Package catalog is the client of the Catalog's department read, which resolves the system department codes a report
// reader is checked against (LLD §4.4, §7.2, §7.3).
package catalog

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/peer"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

const (
	// freshFor and staleFor are the cache's life: an answer is current for 600 seconds and serves a Catalog that cannot
	// answer for up to 24 hours past its expiry (LLD §7.2).
	freshFor = 600 * time.Second
	staleFor = 24 * time.Hour

	codeTenderBD  = "TENDER_BD"
	codeContracts = "CONTRACTS"
)

var _ port.Departments = (*Departments)(nil)

// Departments reads the Catalog and keeps each tenant's answer in process.
type Departments struct {
	peer    *peer.Client
	timeout time.Duration
	clock   port.Clock
	metrics port.Metrics

	mu    sync.Mutex
	cache map[uuid.UUID]entry
}

type entry struct {
	got  port.SystemDepartments
	read time.Time
}

func New(p *peer.Client, timeout time.Duration, clock port.Clock, m port.Metrics) *Departments {
	return &Departments{peer: p, timeout: timeout, clock: clock, metrics: m, cache: map[uuid.UUID]entry{}}
}

type answer struct {
	Departments []struct {
		ID   uuid.UUID `json:"id"`
		Code string    `json:"code"`
	} `json:"departments"`
}

func (d *Departments) SystemDepartments(ctx context.Context, tenantID uuid.UUID) (port.SystemDepartments, error) {
	now := d.clock.Now()
	d.mu.Lock()
	cached, have := d.cache[tenantID]
	d.mu.Unlock()
	if have && now.Sub(cached.read) < freshFor {
		return cached.got, nil
	}
	var a answer
	err := d.peer.Get(ctx, peer.Call{
		Path: "/api/v1/internal/departments", Tenant: tenantID, Timeout: d.timeout, Operation: "departments", Response: &a,
	})
	switch {
	case err == nil:
	case unavailable(err):
		if have && now.Sub(cached.read) < freshFor+staleFor {
			return cached.got, nil
		}
		return port.SystemDepartments{}, errcode.Wrap(errcode.DepartmentsUnavailable, "", err)
	default:
		return port.SystemDepartments{}, errcode.Wrap(errcode.InternalError, "", err)
	}
	got := d.resolve(a)
	d.mu.Lock()
	d.cache[tenantID] = entry{got: got, read: now}
	d.mu.Unlock()
	return got, nil
}

// unavailable is a call that got no answer, or a server error: the Catalog being down. Any other refusal is ours.
func unavailable(err error) bool {
	var se *peer.StatusError
	return errors.Is(err, peer.ErrUnavailable) || (errors.As(err, &se) && se.Status >= http.StatusInternalServerError)
}

// resolve finds the two codes; a code the Catalog no longer lists is counted and left as the nil id (LLD §7.4).
func (d *Departments) resolve(a answer) port.SystemDepartments {
	var out port.SystemDepartments
	for _, dep := range a.Departments {
		switch dep.Code {
		case codeTenderBD:
			out.TenderBD = dep.ID
		case codeContracts:
			out.Contracts = dep.ID
		}
	}
	if out.TenderBD == uuid.Nil {
		d.metrics.CatalogCodeMissing(codeTenderBD)
	}
	if out.Contracts == uuid.Nil {
		d.metrics.CatalogCodeMissing(codeContracts)
	}
	return out
}
