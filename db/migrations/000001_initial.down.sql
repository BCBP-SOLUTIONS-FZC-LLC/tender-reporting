-- The platform migration owns processed_events: only the service's grants on it are removed. Roles are cluster-wide
-- and stay.

REVOKE ALL ON processed_events FROM tr_worker;

DROP FUNCTION IF EXISTS reporting_gauges();
DROP FUNCTION IF EXISTS claim_rebuild_requests(int, int);

DROP TABLE IF EXISTS rm_exchange_rates, rm_task, rm_outcome, rm_record, rm_section, rm_deliverable, rm_tender, tenant_state;
