# Tender Reporting Service — Low-Level Design

| Field | Value |
| :--- | :--- |
| Version | 0.2 |
| Date | 20 December 2026 |
| Status | Draft for review |
| HLD | Tender HLD v0.24 (`tender_hld.md`), §5.7; the business response of 9 December 2026 (rows A8 and A12, rules R27, R28 and R30) |
| Contracts | Tender–Reporting contract v0.6 (`contracts/tender_reporting_contract.md`); Reporting–Workflow Engine contract v0.3 (`contracts/reporting_workflow_engine_contract.md`) |
| Phase | 2 (Tender HLD §19.9) |
| Companion files | `tender_reporting_openapi.yaml`, `tender_reporting_asyncapi.yaml`, `tender_reporting_alerts.yaml`, `tender_reporting_alerts_test.yaml`, `db/tender_reporting.dbml` |

## Table of Contents

<!-- toc -->
- [1. Scope](#1-scope)
  - [1.1 Purpose](#11-purpose)
  - [1.2 In and out of scope](#12-in-and-out-of-scope)
  - [1.3 Peers](#13-peers)
- [2. Read Model](#2-read-model)
  - [2.1 Contents](#21-contents)
  - [2.2 Ordering and mapping](#22-ordering-and-mapping)
  - [2.3 Generations and rebuild](#23-generations-and-rebuild)
  - [2.4 Standing and restriction](#24-standing-and-restriction)
  - [2.5 Reports](#25-reports)
  - [2.6 Progress and workload views](#26-progress-and-workload-views)
- [3. Data Model](#3-data-model)
  - [3.1 `tenant_state`](#31-tenant_state)
  - [3.2 `rm_tender`](#32-rm_tender)
  - [3.3 `rm_deliverable`](#33-rm_deliverable)
  - [3.4 `rm_section`](#34-rm_section)
  - [3.5 `rm_record`](#35-rm_record)
  - [3.6 `rm_outcome`](#36-rm_outcome)
  - [3.7 `rm_task`](#37-rm_task)
  - [3.8 `rm_exchange_rates`](#38-rm_exchange_rates)
  - [3.9 Library-owned table](#39-library-owned-table)
  - [3.10 Schema check](#310-schema-check)
- [4. API](#4-api)
  - [4.1 Callers and authorization](#41-callers-and-authorization)
  - [4.2 Errors](#42-errors)
  - [4.3 Reads](#43-reads)
  - [4.4 Analytics](#44-analytics)
  - [4.5 Progress view](#45-progress-view)
  - [4.6 Workload view](#46-workload-view)
  - [4.7 Mesh routes](#47-mesh-routes)
  - [4.8 Error codes](#48-error-codes)
- [5. Events](#5-events)
  - [5.1 Event handlers](#51-event-handlers)
- [6. Security](#6-security)
  - [6.1 Database and tenant isolation](#61-database-and-tenant-isolation)
  - [6.2 Mesh and network](#62-mesh-and-network)
- [7. Operations](#7-operations)
  - [7.1 Workloads](#71-workloads)
  - [7.2 Caching](#72-caching)
  - [7.3 Failure handling](#73-failure-handling)
  - [7.4 Observability](#74-observability)
- [8. Deployment](#8-deployment)
  - [8.1 Chart values and probes](#81-chart-values-and-probes)
- [9. Recovery](#9-recovery)
  - [9.1 Restores and recovery](#91-restores-and-recovery)
- [10. Edge Cases](#10-edge-cases)
  - [10.1 Read model](#101-read-model)
  - [10.2 API](#102-api)
  - [10.3 Operations](#103-operations)
- [Appendix A — Design Decisions](#appendix-a--design-decisions)
- [Appendix B — Open Items](#appendix-b--open-items)
- [Revision history](#revision-history)
<!-- /toc -->

## 1. Scope

### 1.1 Purpose

The Tender Reporting Service is the reporting read side of the Tender subsystem (Tender HLD §5.7). It builds a read model from the Tender Service's events and the Workflow Engine's task events, rebuilds it from the Tender Service's reporting export and the engine's open-task read, and serves the analytics reports, a Tender's progress view and a person's workload view. It holds no source of truth.

### 1.2 In and out of scope

| In scope | Out of scope |
| :--- | :--- |
| The read model, its ordering rules and its rebuild | Any write to Tender data |
| Six analytics reports with an optional base-currency total, the progress view, and the workload view of a person or a department | Names of clients, sectors, regions and bid cost categories (the front end reads them from their owners) |
| The restricted-Tender filter and small-group suppression | Planned effort, capacity and resource planning (Tender HLD §6.9.10) |
| Tenant deletion of the read model | Contacts and document content |

### 1.3 Peers

| Peer | Direction | What |
| :--- | :--- | :--- |
| Tender Service | Inbound events; outbound export read | `tender-reporting-q` and the reporting export, the tenant's exchange rates included (Tender–Reporting contract) |
| Workflow Engine | Inbound events; outbound reads | `wf-workflow-reporting-q`, the task list and the open-task read (Reporting–Workflow Engine contract) |
| Tender ACL Service | Outbound | TAC-5 batch grant checks |
| Catalog | Outbound | The department read for `TENDER_BD` and `CONTRACTS` |
| Gateway | Inbound | The three user routes |
| Tender Service departure job, operator tooling | Inbound | The deletion and rebuild routes |

## 2. Read Model

### 2.1 Contents

1. The read model holds, per tenant, a copy of what the reports and views read: the tenant's base currency and exchange rates; each Tender's state, details, departments and restricted flag; each Deliverable's state, workflow nodes, owner and due date; each Section's state; each Submission record, counterparty response, decision and sealed approval; each outcome record; and each open or ended workflow task of a Tender.
2. It holds identifiers, states, dates, values and outcomes. It holds no title, no document content and no contact (Tender HLD §6.9.7).
3. It is built from the Tender Service's events on `tender-reporting-q` (inbox consumer `tender_reporting`), the Workflow Engine's task events on `wf-workflow-reporting-q` (inbox consumer `wf_reporting`), the Tender Service's reporting export and the engine's open-task read, as the two contracts define them.

### 2.2 Ordering and mapping

1. Every Tender event and export item carries `chain_seq`, except the exchange-rates event and item, which are ordered by `settings_version` (item 10). A row keeps one sequence per field group and applies an event or item to a group when its `chain_seq` is at or above the group's (Tender–Reporting contract §3.1).
2. The Tender row's groups are state (`state`, `held_from_state`, `state_changed_at`, `terminal_at`), details (`client_id`, `sector`, `region`, `estimated_value`, `estimated_value_currency`, `bd_owner_user_id`, `submission_deadline`) and departments (`shared_department_ids`, `departments_version`).
3. `received_at` is set once, by `TenderReceived` or an export item, whichever arrives first, outside the sequence guard.
4. `TenderDepartmentsChanged` sets `shared_department_ids` to the `department_id` of every `departments` entry whose `relation` is `shared`, and `departments_version` to its `version`.
5. The restricted flag is only ever set. Any event or item with `restricted: true`, and `TenderRestricted`, sets it on the Tender row and on the Tender's outcome row; nothing clears it. Every event and export item of a Tender is applied under a transaction-level advisory lock on the tenant, the generation and the Tender, taken before its first write, so the transactions of one Tender follow one another and cannot deadlock. An outcome that arrives while a restriction is uncommitted therefore still takes the flag. Deliverable, Section and record events carry no `restricted` field.
6. A Deliverable, a Section, a record and an outcome are each one row with one sequence. A record row takes `record_type` from the event type: `submission` from `TenderSubmissionIssued`, `response` from `TenderSubmissionResponseReceived`, `decision` from `TenderDecisionRecorded` (with its `state`), and `approval` from `TenderDeliverableApproved`, with state `sealed`.
7. `TenderDeliverableAbandoned` sets the Deliverable's state to `abandoned` under its sequence. When it arrives before the Deliverable's row, it creates the row with the Tender, the Deliverable, the state, the sequence, and the Stage and owning department the event carries (`stage_id`, `owning_department_id`, Tender–Reporting contract §3.2), and leaves the other columns empty until `TenderDeliverableChanged` or the export fills them.
8. A task row has no sequence. `WorkflowTaskCreated` creates the row or fills only its empty columns, and adds the holders it names whom no reassignment has replaced. `WorkflowTaskClaimed` sets the lead. `WorkflowTaskReassigned` replaces `old_user_id` with `new_user_id` among the holders, and makes `new_user_id` the lead when `old_user_id` was the lead, as the engine carries the lead with the assignment. The row keeps who was replaced and by whom, so a creation or an open-task read applied later neither brings a replaced holder back nor loses the others, and a lead it names who was replaced passes to the replacement. Either applies whatever its order with `WorkflowTaskCreated`; between claims and reassignments the last to arrive stands until the task ends, because the engine sends no per-task sequence. `WorkflowTaskCompleted`, `WorkflowTaskDeferred`, `WorkflowTaskSuperseded` and `WorkflowTaskFailed` end a task, setting `ended_at` to the event's envelope time, and an ended task never changes again. An end that arrives first creates the row as ended (Reporting–Workflow Engine contract §3). A task event whose `subject_id` or `business_key` is not a UUID belongs to another workflow and changes nothing (§5.1 item 2).
9. A task maps to a Deliverable by its Tender, its Stage and its node key (that contract §3 item 2). A task whose Deliverable is not yet known keeps a null Deliverable and is mapped when the Deliverable's row arrives. The lock of item 5 lets one of the two see the other when both arrive at the same moment.
10. `TenderTenantExchangeRatesChanged` (Tender–Reporting contract §3.3) and the export's `exchange_rates` item (§4.7) replace the tenant's `rm_exchange_rates` row (base currency and the whole rate list) when their `settings_version` is at or above the row's. The event and the export kind are published by the Tender Service (open item B6). The event's subject is the tenant id; it names no Tender and carries no `chain_seq`. A change of the base currency arrives as the same event, with the new base currency and an empty rate list. The export kind is always one page of one item; for a tenant with no settings row the item has a null base currency, no rates and `settings_version` 0, which writes a row with no base currency. The payload's `changed_at` is not stored: each rate carries its own `as_of`. Like every Tender event, it is dropped when its envelope time is before the restore cutoff (§2.3 item 6), so a rebuilt generation holds the restored settings row's rates and only later changes. After a Tender restore (§9.1 item 1) the restored version may be lower than the current generation's, so until the rebuild flips the current generation refuses a later change whose version is lower than its own and keeps answering from its old read model (Tender–Reporting contract §6).
11. An outcome row keeps `bid_cost_currency`, `bid_cost_by_category` and `withdrawn_by` as the event or item gives them; an absent `bid_cost_by_category` is stored as an empty object.

### 2.3 Generations and rebuild

1. `tenant_state` holds, per tenant, the current generation, the generation being rebuilt during a rebuild, the next generation number to hand out, the rebuild's lease, the last restore cutoff and a deletion marker.
2. Every read-model row carries the generation it belongs to. A reader reads the tenant's current generation only.
3. An event transaction reads the tenant's `tenant_state` row with a key-share lock (`FOR KEY SHARE`), then applies the event to the current generation and, during a rebuild, to the rebuilding generation, each under the ordering rules. Two event transactions of one tenant may both update the row's `last_applied_at`, which a key-share lock allows and a share lock would deadlock. The flip and the deletion marker take an update lock (`FOR UPDATE`), so each waits for every event transaction in flight.
4. A rebuild of a tenant:
   1. is requested by setting `rebuild_requested_at`; a request also raises `restore_cutoff` to its cutoff when one is given and later. A request made while an earlier one is unclaimed keeps the first `rebuild_requested_at`. A runner claims a tenant with no `deleted_at` whose lease is free and that has a request, or a rebuilding generation whose lease expired; it takes the lease, clears the request, sets the rebuilding generation to `next_generation` and raises `next_generation` by one. A request that arrives during a rebuild waits, and a new rebuild runs after the flip;
   2. reads every page of the Tender export (`tender`, `deliverable`, `section`, `record`, `outcome`, `exchange_rates`) and every page of the engine's open-task read (open item B1) into the rebuilding generation, applying each item under the ordering rules and extending the lease after each page. The open-task read applies each task as a creation (§2.2 item 8): it fills only the empty columns of the task row, its lead included, and adds the holders nobody has replaced, so a field an event already set stands. Before the first page the rebuild removes the rows of every generation that is neither current nor rebuilding, extending the lease between batches. An engine task whose `subject_id` or `business_key` is not a UUID belongs to no Tender and is skipped;
   3. flips the current generation to the rebuilding one, clears the rebuilding generation and the lease, sets `seeded_at` on the first flip, and raises `last_applied_at` to the newest export page snapshot time when that is later, in one statement; the restore cutoff stays;
   4. deletes, in batches, every row of the tenant whose generation is neither current nor rebuilding.
5. Events queued during the rebuild apply to both generations, so none is lost and none is applied twice (Tender–Reporting contract §4.6).
6. A Tender event whose envelope time is before the tenant's last restore cutoff is dropped and recorded in the inbox, during the rebuild and after the flip, so a redelivered event from before the restore never applies.
7. A rebuild stops when it finds `deleted_at` set on a lease extension; the deletion route clears the lease. A rebuild that fails or loses its lease leaves the current generation in place. A new rebuild takes a new generation number, and removes the failed one's rows when it starts.
8. A rebuild is started by the mesh rebuild route, by the Tender restore runbook through that route with a cutoff, and automatically the first time an event arrives for a tenant with no `tenant_state` row. That first event inserts the row (current generation 1; an insert that finds the row already present skips it, so two first events insert one), applies itself to generation 1, and requests the seed rebuild in the same transaction.
9. The tenant deletion route first sets `deleted_at` on the tenant's `tenant_state` row, creating it when absent, and clears the lease and the request; it then deletes the tenant's read-model rows in batches of 1,000 rows per table, each in its own transaction, stopping after 8 seconds. It repeats the batches until one deletes fewer than 1,000 rows from every table, and then answers `204`; with rows left when the 8 seconds end it answers `503 SERVICE_UNAVAILABLE`, and a repeat resumes. Inbox rows carry no tenant and expire with the 8-day prune. Every event transaction and every rebuild page write reads `deleted_at` under the key-share lock and writes nothing for a deleted tenant. An event for a deleted tenant is dropped without an inbox row, and the tenant is never rebuilt.

### 2.4 Standing and restriction

1. A reader has standing on an ordinary Tender when the reader is a Tender Admin, a Tenant Admin or a Tender/BD user; or when one of the reader's departments owns or contributes to a Deliverable of the Tender that is not abandoned, or is in its `shared_department_ids`; or while the reader is an assignee or the lead of an open task of the Tender.
2. A Tender/BD user and a Contracts member are members, at any level, of the departments the Catalog codes `TENDER_BD` and `CONTRACTS` resolve to. The ids are resolved through the Catalog's department read (open item B4), cached per tenant for 600 seconds and, while the Catalog fails, served for up to 24 hours past expiry. An answer that lacks a code is cached like any other and resolves that code to no department, so a reader whose route needs it answers `403 ROLE_INSUFFICIENT`. With no usable id after a Catalog read that failed by a transport error, a timeout or a `5xx`, a route that needs one answers `503 DEPARTMENTS_UNAVAILABLE`; any other refusal of the Catalog answers `500 INTERNAL_ERROR` (Tender LLD 0.35 §7.1.0 item 6). The progress view asks the Catalog only for a reader who holds a department and has no other standing on the Tender, so a reader with no department never meets `DEPARTMENTS_UNAVAILABLE` there.
3. On a restricted Tender a reader has standing only through a grant at `view`, `edit` or `approve` level that has not expired, read through the Tender ACL Service's TAC-5 (open item B2) in batches of at most 50 pairs, as many batches as needed. TAC-5 failing answers `503 TENDER_ACL_UNAVAILABLE`, and an answer whose count of pairs differs from the request answers `500 INTERNAL_ERROR`.
4. A reader without standing on a Tender receives `404 TENDER_NOT_FOUND` from its progress view (Tender HLD §15.4).
5. A report leaves out every restricted Tender, and every restricted outcome row, the reader holds no grant on.
6. The workload view, for the reader's own tasks and for a department, leaves out a task whose Tender is restricted without a grant, and a task whose Tender is not yet in the read model.
7. A department's workload is read by a member whose `x-departments` holds that department at level `approver`, by a Tender Admin or by a Tenant Admin. The `approver` level is the Tender HLD's Head of Department. Another reader receives `403 ROLE_INSUFFICIENT`.

### 2.5 Reports

Every report returns its groups, and every report except `pipeline` takes a period (`from`, `to`, inclusive dates, UTC); the pipeline reads the current state. A group, or a currency sub-group within it, that counts fewer than 3 Tenders is returned as suppressed, with its key and no figures. A breakdown of a figure the answer also shows whole (the On hold group by the state held from, and a currency entry's bid cost by category) suppresses an entry that counts fewer than 3 Tenders, and then suppresses every entry of that breakdown, so no hidden entry can be found by subtraction. An entry that is a sum of other entries is suppressed when any of its parts is suppressed, so no suppressed count can be found by subtracting one shown entry from another. Money is summed per currency. A `by` parameter of `client`, `sector`, `region` or `all` chooses the grouping where a report offers one; a Tender with no client, sector or region groups under a null key.

| Report | Rows read | Period basis | Groups and figures |
| :--- | :--- | :--- | :--- |
| `pipeline` | Tenders in Received, Assessing, Active, Submitted, Won or On hold | None: the current state | By state: count, and estimated value summed per currency. The On hold group also counts its Tenders by the state each was held from. The report also returns the bid capacity in use: Active Tenders plus On hold Tenders held from Active |
| `hit-rate` | Outcome rows with a `submitted_at` in the period, and Tender rows in Active, Submitted or On hold that have no outcome row and whose first `main_offer` Submission record is in the period, a revised offer in progress included | `submitted_at`, the first main-offer submission | By `by`: submitted; won (final state `won` or `contracted`); lost (`lost`, or `withdrawn` with `withdrawn_by` `company`); withdrawn by the counterparty (`withdrawn` with `withdrawn_by` `counterparty`); lapsed (`lapsed`); awaiting (no final outcome); and the rate won ÷ (won + lost). Withdrawn by the counterparty, lapsed and awaiting are shown apart and left out of the rate |
| `awarded-value` | Outcome rows with final state `won` or `contracted` | `closed_on` | By `by`: count, awarded value summed per currency |
| `bid-cost` | Outcome rows with a bid cost | `closed_on` | By `by`: count, hours summed, amount summed per `bid_cost_currency`, the average hours and amount per Tender, and each category's amount summed per currency |
| `outcome-reasons` | Outcome rows with final state `lost` or `declined` | `closed_on` | By final state and reason category: count |
| `competitors` | Outcome rows with competitors | `closed_on` | By competitor name, trimmed and compared ignoring case: appearances, and the lowest, highest and median price per currency. A price without a currency takes the outcome's currency |

1. An outcome row with final state `rejected` or `declined` has no `submitted_at` and stays out of the hit rate.
2. A Tender won and later withdrawn has final state `withdrawn` after submission. It counts as lost when the company withdrew it, and apart when the counterparty did. A `withdrawn` outcome with no `withdrawn_by`, which the Tender Service never writes, counts as lost.
3. Outcome rows outlive their Tender's purge, so every report except `pipeline` covers purged Tenders.
4. Client, sector and region are identifiers and codes, and bid cost categories are the tenant's category keys; the front end shows names from the Company Records Service, the Domain Profile and the Tender Service's settings.
5. **Base-currency total** (business rule R30). With `base_total=true`, `pipeline`, `awarded-value` and `bid-cost` also return, per group, a total of its money figures in the tenant's base currency. Each currency entry that is not suppressed is converted at the rate in force for its currency (an amount in the base currency is taken as it is) and the results are summed, rounding half-even to two places after the sum. The total names the currencies with no rate, which it leaves out, and says whether a suppressed entry was left out. The answer carries the base currency and the date of each rate used. A tenant with no base currency answers `base_total` as null on every group. The rates and the base currency come from the Tender Service (open item B6).
6. The bid capacity in use counts every Active Tender and every On hold Tender whose `held_from_state` is Active, leaving out restricted Tenders the reader holds no grant on, as every figure does. It is the sum of the Active group's count and the On hold group's held-from-Active entry. It is shown only when both of those are shown, and is suppressed otherwise and when it is below 3. A part that counts no Tender is not suppressed. For a reader without every grant it can be lower than the count the Tender Service holds against the subscription limit.
7. A competitor name is trimmed and lowercased to merge records, and the group shows the spelling of the most recent outcome record (the latest `closed_on`, ties by outcome id). A record whose name is blank is skipped. A group's appearances count the distinct outcome records that name it.
8. A currency entry of the pipeline counts the Tenders that carry a value in that currency, and is suppressed below 3 of them whatever the group's count. A Tender with no currency or no value has no entry. A currency entry of the bid-cost report counts the Tenders that give an amount in that currency in the same way.
9. A bid-cost group shows `hours_total` and `hours_average` only when at least 3 of its Tenders give hours, and leaves both out when 1 or 2 do. A group in which no Tender gives hours shows both as `0.00`.

### 2.6 Progress and workload views

1. A Tender's progress view lists every Deliverable of a Tender the reader has standing on: its key, owning and contributing departments, state, owner (`owner_user_id`), due date (its own `due_at`), whether it is overdue, current holder (the lead, or the assignees, of its open task), the open step's due date, and its Sections with their states. Deliverables are ordered by key, one with no key last. When a Deliverable has several open tasks, the one due first names the holder and the step due date, a task with no due date last.
2. A Deliverable is overdue when its `due_at` is before the database's time at the read and its state is neither `approved` nor `abandoned` (Tender–Reporting contract §3.2).
3. The workload view lists the reader's own open tasks across Tenders, read live from the engine (Reporting–Workflow Engine contract §4), with each task's Tender and Deliverable from the read model, filtered as §2.4 item 6 states. The engine's list names no Tender, so each task takes its Tender and Deliverable from the task's row in the read model (open item B7). A task with no row, or whose Tender the read model does not hold, is dropped, a task of another workflow among them. The engine decides which tasks are open; the row's `ended_at` is not read.
4. A department's workload view lists the open task rows of the current generation whose `department_id` is that department, each with its Tender, Deliverable, node, holders, lead and due date, filtered as §2.4 item 6 states. It is read from the read model, so it is as current as `as_of`.

## 3. Data Model

Every table except the inbox carries `tenant_id` and row-level security on it; every read-model table also carries `generation`, which leads each primary key after the tenant. The database has the `btree_gin` extension for the combined GIN indexes. The platform events library creates `processed_events`, whose rows are keyed by event id and consumer, carry no tenant, and are pruned after 8 days.

```mermaid
erDiagram
  tenant_state ||--o{ rm_tender : "generations"
  rm_tender ||--o{ rm_deliverable : "deliverables"
  rm_deliverable ||--o{ rm_section : "sections"
  rm_tender ||--o{ rm_record : "records"
  rm_tender ||--o| rm_outcome : "outcome"
  rm_tender ||--o{ rm_task : "tasks"
  tenant_state ||--o{ rm_exchange_rates : "rates per generation"
```

The diagram names the logical links. The tables carry no foreign keys between them, because events arrive in any order.

### 3.1 `tenant_state`

| Column | Type | Notes |
| :--- | :--- | :--- |
| `tenant_id` | `uuid` | Primary key. |
| `current_generation` | `int NOT NULL DEFAULT 1` | The generation readers read. |
| `rebuilding_generation` | `int` | Set during a rebuild. CHECK `rebuilding_generation > current_generation`. |
| `next_generation` | `int NOT NULL DEFAULT 2` | The next number to hand out; only ever rises. |
| `rebuild_requested_at` | `timestamptz` | Set by the rebuild route or an unknown tenant's first event; cleared when a runner takes the lease. |
| `rebuild_lease_until` | `timestamptz` | The rebuild's lease, extended after each page. |
| `restore_cutoff` | `timestamptz` | The last Tender restore's completion time; events sent before it are dropped. Kept after the flip. |
| `seeded_at` | `timestamptz` | Set by the tenant's first rebuild when it flips; until then the tenant answers as seeding. |
| `last_applied_at` | `timestamptz` | The envelope time of the newest event applied to the tenant; answers carry it as `as_of`. |
| `deleted_at` | `timestamptz` | Set by the tenant deletion route, which keeps this row as the only trace of the tenant; events for the tenant are then dropped. |
| `created_at` | `timestamptz NOT NULL DEFAULT now()` | When the tenant was first seen; the age of the oldest seeding tenant is measured from it. |
| `updated_at` | `timestamptz NOT NULL DEFAULT now()` | |

### 3.2 `rm_tender`

| Column | Type | Notes |
| :--- | :--- | :--- |
| `tenant_id`, `generation`, `tender_id` | `uuid`, `int`, `uuid` | Primary key. |
| `state`, `held_from_state` | `text` | State group. |
| `state_changed_at`, `terminal_at` | `timestamptz` | State group. |
| `state_seq` | `bigint NOT NULL DEFAULT 0` | |
| `client_id`, `bd_owner_user_id` | `uuid` | Details group. |
| `sector`, `region`, `estimated_value_currency` | `text` | Details group. |
| `estimated_value` | `numeric(18,2)` | Details group. |
| `submission_deadline` | `timestamptz` | Details group. |
| `details_seq` | `bigint NOT NULL DEFAULT 0` | |
| `received_at` | `timestamptz` | Set once. |
| `shared_department_ids` | `uuid[] NOT NULL DEFAULT '{}'` | Departments group. |
| `departments_version` | `bigint NOT NULL DEFAULT 0` | Departments group. |
| `departments_seq` | `bigint NOT NULL DEFAULT 0` | |
| `restricted` | `boolean NOT NULL DEFAULT false` | Only ever set. |
| `updated_at` | `timestamptz NOT NULL DEFAULT now()` | |

Indexes: `rm_tender_state_idx` on `(tenant_id, generation, state)`, the pipeline and the awaiting count; `rm_tender_restricted_idx` on `(tenant_id, generation)` where `restricted`, the restricted filter.

### 3.3 `rm_deliverable`

| Column | Type | Notes |
| :--- | :--- | :--- |
| `tenant_id`, `generation`, `deliverable_id` | `uuid`, `int`, `uuid` | Primary key. |
| `tender_id` | `uuid NOT NULL` | |
| `stage_id`, `package_id` | `uuid` | `stage_id` comes from the abandonment event or `TenderDeliverableChanged`; `package_id` is empty until `TenderDeliverableChanged` or the export fills it. |
| `deliverable_key`, `owning_department_id` | `text`, `uuid` | `owning_department_id` as `stage_id`; `deliverable_key` as `package_id`. |
| `contributing_department_ids` | `uuid[] NOT NULL DEFAULT '{}'` | |
| `state` | `text NOT NULL` | |
| `prepare_node_key`, `review_node_key`, `approve_node_key` | `text` | |
| `owner_user_id` | `uuid` | The person responsible for the whole Deliverable; null when not set. |
| `due_at` | `timestamptz` | The Deliverable's own due date; null when not set. |
| `record_version` | `bigint` | |
| `occurred_at` | `timestamptz NOT NULL` | |
| `seq` | `bigint NOT NULL` | |

Indexes: `rm_deliverable_tender_idx` on `(tenant_id, generation, tender_id)`; `rm_deliverable_stage_idx` on `(tenant_id, generation, stage_id)`, the task mapping; `rm_deliverable_owner_idx` on `(tenant_id, generation, owning_department_id)` and `rm_deliverable_contributor_idx` GIN on `(tenant_id, generation, contributing_department_ids)` with `btree_gin`, the standing check.

### 3.4 `rm_section`

| Column | Type | Notes |
| :--- | :--- | :--- |
| `tenant_id`, `generation`, `section_id` | `uuid`, `int`, `uuid` | Primary key. |
| `tender_id`, `deliverable_id` | `uuid NOT NULL` | |
| `section_state` | `text NOT NULL` | |
| `occurred_at` | `timestamptz NOT NULL` | |
| `seq` | `bigint NOT NULL` | |

Indexes: `rm_section_deliverable_idx` on `(tenant_id, generation, deliverable_id)`.

### 3.5 `rm_record`

| Column | Type | Notes |
| :--- | :--- | :--- |
| `tenant_id`, `generation`, `record_id` | `uuid`, `int`, `uuid` | Primary key. |
| `record_type` | `text NOT NULL` | CHECK in (`submission`, `response`, `decision`, `approval`). |
| `tender_id` | `uuid NOT NULL` | |
| `deliverable_id` | `uuid` | |
| `kind`, `state` | `text` | |
| `occurred_at` | `timestamptz NOT NULL` | For a submission, its sent time. |
| `seq` | `bigint NOT NULL` | |

Indexes: `rm_record_submission_idx` on `(tenant_id, generation, tender_id, occurred_at)` where `record_type = 'submission' AND kind = 'main_offer'`, the first submission time of an awaiting Tender.

### 3.6 `rm_outcome`

| Column | Type | Notes |
| :--- | :--- | :--- |
| `tenant_id`, `generation`, `outcome_id` | `uuid`, `int`, `uuid` | Primary key. |
| `tender_id` | `uuid NOT NULL` | One outcome per Tender. |
| `final_state` | `text NOT NULL` | |
| `client_id` | `uuid` | |
| `sector`, `region`, `currency`, `reason_category` | `text` | |
| `estimated_value`, `awarded_value`, `bid_cost_amount` | `numeric(18,2)` | |
| `bid_cost_hours` | `numeric(9,2)` | |
| `bid_cost_currency` | `text` | The currency of `bid_cost_amount` and of every category amount. |
| `bid_cost_by_category` | `jsonb NOT NULL DEFAULT '{}'` | The amount of each category, a decimal string by category key. |
| `withdrawn_by` | `text` | `company` or `counterparty`; set only when `final_state` is `withdrawn`. |
| `submitted_at` | `timestamptz` | The first main-offer submission; null for a Tender never submitted. |
| `closed_on` | `date NOT NULL` | |
| `competitors` | `jsonb NOT NULL DEFAULT '[]'` | Name and price per competitor, with an optional currency and an optional `rank`. |
| `restricted` | `boolean NOT NULL DEFAULT false` | Only ever set. |
| `record_version` | `bigint NOT NULL` | |
| `seq` | `bigint NOT NULL` | |

Indexes: `rm_outcome_closed_idx` on `(tenant_id, generation, closed_on)`; `rm_outcome_submitted_idx` on `(tenant_id, generation, submitted_at)`, the hit rate; unique `rm_outcome_tender_uq` on `(tenant_id, generation, tender_id)`.

### 3.7 `rm_task`

| Column | Type | Notes |
| :--- | :--- | :--- |
| `tenant_id`, `generation`, `task_id` | `uuid`, `int`, `uuid` | Primary key. |
| `tender_id`, `stage_id` | `uuid NOT NULL` | The engine's `subject_id` and `business_key`. |
| `node_key` | `text NOT NULL` | |
| `department_id` | `uuid NOT NULL` | |
| `deliverable_id` | `uuid` | Mapped by §2.2 item 9; null for a Stage step or until the Deliverable arrives. |
| `assignee_user_ids` | `uuid[] NOT NULL DEFAULT '{}'` | |
| `replaced_user_ids` | `jsonb NOT NULL DEFAULT '{}'` | Each user a reassignment replaced, with the holder who has the place now (§2.2 item 8) |
| `lead_user_id` | `uuid` | Set by a claim, by a reassignment of the lead, or by the open-task read. |
| `due_at` | `timestamptz` | |
| `ended_at` | `timestamptz` | Set by an end event to its envelope time; final. |
| `end_reason` | `text` | `completed`, `deferred`, `superseded` or `failed`. |

Indexes: `rm_task_open_idx` on `(tenant_id, generation, tender_id)` where `ended_at IS NULL`; `rm_task_assignee_idx` GIN on `(tenant_id, generation, assignee_user_ids)` with `btree_gin`, where `ended_at IS NULL`, the standing check; `rm_task_node_idx` on `(tenant_id, generation, tender_id, stage_id, node_key)`, mapping a Deliverable that arrives late; `rm_task_department_idx` on `(tenant_id, generation, department_id, due_at, task_id)` where `ended_at IS NULL`, a department's workload.

### 3.8 `rm_exchange_rates`

| Column | Type | Notes |
| :--- | :--- | :--- |
| `tenant_id`, `generation` | `uuid`, `int` | Primary key. |
| `base_currency` | `text` | ISO 4217; null until the Tenant Admin sets it. |
| `rates` | `jsonb NOT NULL DEFAULT '[]'` | One entry per currency: `currency`, `rate` (a decimal string, the base-currency value of one unit) and `as_of` (the rate's date). |
| `settings_version` | `bigint NOT NULL` | The Tender settings row's version the row was taken from. |
| `updated_at` | `timestamptz NOT NULL DEFAULT now()` | |

A generation with no row has no base currency. The Tender Service publishes the row's content (open item B6).

### 3.9 Library-owned table

| Table | Owner | Use |
| :--- | :--- | :--- |
| `processed_events` | platform-events | The inbox of both queues, keyed by event id and consumer (`tender_reporting`, `wf_reporting`), written in the effect transaction. |

### 3.10 Schema check

The DBML converts to DDL that loads into PostgreSQL 18. The Tender row's group-guarded upsert keeps the latest state under out-of-order delivery: with `TenderRestricted` (sequence 12) first, `TenderWon` (sequence 11) next and an older lifecycle event (sequence 9) last, the row ends in state `won` with `state_seq` and `details_seq` at 11 and the restricted flag set.

## 4. API

### 4.1 Callers and authorization

1. A user route is reached through the gateway, which sets `x-user-id`, `x-tenant-id`, `x-tenant-roles` and `x-departments`. A missing `x-user-id`, `x-tenant-id` or `x-tenant-roles` answers `401 IDENTITY_MISSING`; an absent or empty `x-departments` means no departments. A header sent twice, an `x-user-id` or `x-tenant-id` that is not a UUID, and an `x-tenant-roles` or `x-departments` over its size limit answer `401 IDENTITY_MISSING` too.
2. A Tender Admin holds `tender_admin`. A Tenant Admin holds `tenant_admin` or `tenant_owner`. Tender/BD and Contracts members are resolved as §2.4 item 2 states.
3. A mesh route admits only the identities its table names, with the system-caller headers (`x-user-id: iam-system`, `x-tenant-roles: iam-system`, `x-tenant-id` equal to the path tenant). The caller is the URI in the `x-forwarded-client-cert` header that the mesh sets. The checks run in this order: a missing or malformed identity header answers `401 IDENTITY_MISSING`; an identity not on the route's list answers `403 CALLER_NOT_ADMITTED`; a request without `iam-system` answers `403 ROLE_INSUFFICIENT`; a path tenant that differs from `x-tenant-id` answers `403 TENANT_PATH_MISMATCH`.
4. A role refusal answers `403 ROLE_INSUFFICIENT`.

### 4.2 Errors

Every error is the platform's RFC 9457 problem document with `errorCode`. A parameter that fails validation answers `400 VALIDATION_FAILED`. The codes are listed in §4.8.

### 4.3 Reads

1. Every user route reads the tenant's current generation in read passes. Each pass is one repeatable-read transaction on one snapshot of that generation. Peer calls (TAC-5, the Catalog and the engine) run between passes, never inside a transaction (§7.3). The answer carries `as_of`, which is `tenant_state.last_applied_at`, or `seeded_at` while no event has been applied.
2. A tenant whose deletion has run answers `404 TENANT_NOT_FOUND`; this is the first check of the tenant-state step in item 8's order.
3. Otherwise a tenant with no `tenant_state` row, or with no `seeded_at`, answers `503 READ_MODEL_SEEDING` with `Retry-After: 30`.
4. A period has `from` and `to` as dates, `from` on or before `to`, spanning at most 10 years.
5. Nothing is cached apart from the Catalog department ids (§2.4 item 2). Rate limits are the gateway's plan limits.
6. Every route can also answer `401 IDENTITY_MISSING`, `500 INTERNAL_ERROR` and `503 SERVICE_UNAVAILABLE`.
7. A query parameter a route does not take, a parameter given more than once and a parameter with an empty value each answer `400 VALIDATION_FAILED`. The progress view takes no query parameter.
8. A route refuses in this order: `400` for the request, `403` for the role, then `404` or `503` for the tenant's state, the Tender's standing and the peers.

### 4.4 Analytics

`GET /api/v1/analytics/{report}`

| Facet | Detail |
| :--- | :--- |
| Who | A Tender Admin, a Tenant Admin or a Contracts member |
| Path | `report`: `pipeline`, `hit-rate`, `awarded-value`, `bid-cost`, `outcome-reasons` or `competitors` |
| Query | `from`, `to` (required on every report except `pipeline`, which takes neither); `by` (`client`, `sector`, `region` or `all`, default `all`) on `hit-rate`, `awarded-value` and `bid-cost`; `base_total` (`true` or `false`, default `false`) on `pipeline`, `awarded-value` and `bid-cost`. A parameter a report does not take answers `400 VALIDATION_FAILED` |
| `200` | The report's schema: `report`, `from`, `to`, `by`, `as_of`, `groups`. A suppressed group carries its key and `suppressed: true` and no figures; a suppressed currency entry carries its currency and `suppressed: true`. With `base_total=true`, also `base_currency` (null when the tenant has none) and `rates_used` (each currency converted, with its rate and `as_of`), and on each group not suppressed `base_total`: `amount`, `unconverted_currencies` and `excluded_suppressed` (§2.5 item 5); `base_total` is null when the tenant has no base currency |
| Errors | `VALIDATION_FAILED` 400, `ROLE_INSUFFICIENT` 403, `TENANT_NOT_FOUND` 404, `DEPARTMENTS_UNAVAILABLE` 503, `TENDER_ACL_UNAVAILABLE` 503, `READ_MODEL_SEEDING` 503 |

Figures per report:

| Report | Group key | Figures |
| :--- | :--- | :--- |
| `pipeline` | `state` | `count`; `values`: per currency, `amount`; on the `on_hold` group, `held_from`: per state, `count`. The report also carries `capacity_used`: `count`, or `suppressed: true` below 3 or when a part of it is suppressed (§2.5 item 6) |
| `hit-rate` | `client_id`, `sector` or `region` (null for no value), or none for `all` | `submitted`, `won`, `lost`, `withdrawn_by_counterparty`, `lapsed`, `awaiting`; `rate` (null when won + lost is 0) |
| `awarded-value` | As `hit-rate` | `count`; `values`: per currency, `amount` |
| `bid-cost` | As `hit-rate` | `count`, `hours_total`, `hours_average` (left out when 1 or 2 Tenders give hours, §2.5 item 9); `amounts`: per currency, `total` and `average`; `categories`: per category key and currency, `total` |
| `outcome-reasons` | `final_state`, `reason_category` | `count` |
| `competitors` | `name` | `appearances`; `prices`: per currency, `lowest`, `highest`, `median` |

Groups are ordered by key, a null key last: the pipeline by state name, and the competitors by lowercased name. Money and hours are decimal strings with two places. Averages and medians round half-even to two places; the median of an even count is the mean of the middle two. `rate` is a number rounded to four places. A competitor name merged ignoring case is shown in the spelling of its most recent outcome record.

### 4.5 Progress view

`GET /api/v1/tenders/{tender_id}/progress`

| Facet | Detail |
| :--- | :--- |
| Who | A member with standing on the Tender (§2.4) |
| `200` | `tender_id`, `as_of`, `deliverables`: each with `deliverable_id`, `deliverable_key`, `owning_department_id`, `contributing_department_ids`, `state`, `owner_user_id`, `due_at` (the Deliverable's own), `overdue`, `holder` (`lead_user_id`, `assignee_user_ids`), `step_due_at` (the open step's), and `sections` with `section_id` and `section_state`; ordered by `deliverable_key`. A Tender is sized at up to 150 Deliverables, so the view is not paged |
| Errors | `VALIDATION_FAILED` 400 (a malformed `tender_id`, or any query parameter), `DENY_TENDER_ACL_INSUFFICIENT` 403 (the gateway's restricted overlay, before Reporting runs), `TENDER_NOT_FOUND` 404 (unknown, or no standing), `TENANT_NOT_FOUND` 404, `DEPARTMENTS_UNAVAILABLE` 503, `TENDER_ACL_UNAVAILABLE` 503, `READ_MODEL_SEEDING` 503 |

The gateway routes this path to the service as one exact path (open item B3).

### 4.6 Workload view

`GET /api/v1/workload`

| Facet | Detail |
| :--- | :--- |
| Who | Any member, for their own tasks. With `department_id`: a member who holds that department at level `approver` (the Head of Department), a Tender Admin or a Tenant Admin (§2.4 item 7) |
| Query | `department_id` (uuid, optional), `cursor`, `limit` (1 to 100, default 50) |
| `200` | `as_of`; `items`: each open task with `task_id`, `tender_id`, `deliverable_id` (null for a Stage step or a Deliverable not yet known), `node_key`, `department_id`, `status` (`READY` or `IN_PROGRESS`; null in a department's list, which the read model does not know) and `due_at`, and in a department's list also `assignee_user_ids` and `lead_user_id`; ordered by `due_at` (no due date last) then `task_id`; `next_cursor`; `truncated`, true when more than 500 open tasks remain after the filter |
| Behaviour | Without `department_id`: reads the pages of the engine's task list with the reader's identity (open item B1), once per open status, at most 10 pages of 100 tasks per status, within an overall budget of 10 seconds for the engine reads of one request, and a read that exceeds the budget answers `503 WORKFLOW_ENGINE_UNAVAILABLE`; a request's own deadline is 30 seconds; a task listed under both statuses counts once, with the later status; maps each task to its Tender and Deliverable through the read model's task rows and drops one with no row (§2.6 item 3, open item B7); filters as §2.4 item 6 states; sorts; keeps the first 500; and pages the sorted list with an offset cursor. Each page reads the engine again, so a task that changed between pages may move. `truncated` is true when a status still had pages after the tenth or more than 500 tasks remain after the filter. With `department_id`: reads the department's open task rows of the current generation whose Tender is in the read model, in that order (§2.6 item 4), drops the restricted ones without a grant, keeps the first 500, and pages them with the same cursor; the engine is not called. In both lists the 500 count after the filter, across both statuses |
| Errors | `VALIDATION_FAILED` 400 (a `limit` out of range or a malformed `department_id`), `INVALID_CURSOR` 400 (a cursor this service did not issue, or one over 1,024 characters), `ROLE_INSUFFICIENT` 403 (a department the reader may not read), `TENANT_NOT_FOUND` 404, `WORKFLOW_ENGINE_UNAVAILABLE` 503, `TENDER_ACL_UNAVAILABLE` 503, `READ_MODEL_SEEDING` 503 |

### 4.7 Mesh routes

| Route | Callers | Behaviour |
| :--- | :--- | :--- |
| `DELETE /api/v1/internal/tenants/{tenant_id}/read-model` | `tender-app/tender-departure` | Sets the marker, then deletes the tenant's read-model rows in batches within 8 seconds (§2.3 item 9). `204` once a round deletes fewer than a full batch from every table; `503 SERVICE_UNAVAILABLE` with rows left, and a repeat resumes (Tender–Reporting contract §5) |
| `POST /api/v1/internal/tenants/{tenant_id}/rebuild` | The operator tooling | Body `RebuildRequest`: `cutoff` (date-time, optional, for a Tender restore); the body holds only that field, and a body over 4 KiB, an unknown field or data after the object answers `400 VALIDATION_FAILED`. Records the request (§2.3 item 4), which the worker's rebuild runner claims; for a tenant with no `tenant_state` row it creates the row first. `202` with `next_generation`. A request made while a rebuild runs, or while an earlier request is unclaimed, keeps the first `rebuild_requested_at` and raises the cutoff to the later one, and a new rebuild follows the flip, so a restore's cutoff is never lost. `409 TENANT_DELETED` for a deleted tenant |
| `GET /api/v1/internal/tenants/{tenant_id}/rebuild` | The operator tooling | `200 RebuildStatus`: `current_generation`, `rebuilding_generation`, `rebuild_requested_at`, `rebuild_lease_until`, `restore_cutoff`, `seeded_at`, `last_applied_at`, `deleted_at`, each null when unset, and no `next_generation`, which only the `202` answer carries; `404 TENANT_NOT_FOUND` for a tenant with no row |

The operator tooling is the mesh identity in the chart value `mesh.callers.operator`; the restore runbooks call the rebuild route through it. A deletion that runs during a rebuild clears its lease, and the rebuild stops at its next lease extension.

### 4.8 Error codes

| Code | Status | Meaning |
| :--- | :--- | :--- |
| `VALIDATION_FAILED` | 400 | A parameter or body field is invalid. |
| `INVALID_CURSOR` | 400 | The cursor is invalid. |
| `IDENTITY_MISSING` | 401 | A gateway or system-caller header is missing. |
| `ROLE_INSUFFICIENT` | 403 | The caller's role does not allow the route. |
| `CALLER_NOT_ADMITTED` | 403 | The mesh identity is not on the route's allow-list. |
| `TENANT_PATH_MISMATCH` | 403 | The path tenant differs from `x-tenant-id`. |
| `DENY_TENDER_ACL_INSUFFICIENT` | 403 | Answered by the gateway's restricted overlay on the progress path, before Reporting runs. |
| `TENDER_NOT_FOUND` | 404 | The Tender is unknown, or the reader has no standing on it. |
| `TENANT_NOT_FOUND` | 404 | The tenant's read model was deleted, or a rebuild status was asked for an unknown tenant. |
| `TENANT_DELETED` | 409 | A rebuild was asked for a deleted tenant. |
| `INTERNAL_ERROR` | 500 | An unexpected fault, a row-level security refusal included. |
| `READ_MODEL_SEEDING` | 503 | The tenant's first rebuild has not finished. |
| `DEPARTMENTS_UNAVAILABLE` | 503 | The Catalog did not answer and no department id is cached. |
| `TENDER_ACL_UNAVAILABLE` | 503 | The Tender ACL Service's batch check failed. |
| `WORKFLOW_ENGINE_UNAVAILABLE` | 503 | The engine's task list did not answer, or its reads exceeded their overall budget. |
| `SERVICE_UNAVAILABLE` | 503 | The database did not answer, a deadlock outlasted its attempts, a lock timeout expired, or a deletion left rows within its budget. |

## 5. Events

### 5.1 Event handlers

Both streams are consumed through platform-events with the inbox of §3.9; the queue `tender-reporting-q` is provisioned by the platform (open item B4). A handler runs in one transaction that claims the envelope id in `processed_events`, reads `tenant_state` with a key-share lock (§2.3 rule 3), applies the event to the current and, during a rebuild, the rebuilding generation, and raises `last_applied_at` to the envelope time when later.

| Stream | Types | Effect |
| :--- | :--- | :--- |
| `tender-reporting-q` | The 14 lifecycle types | State and details groups of the Tender row; `received_at` once from `TenderReceived` (§2.2) |
| | `TenderDetailsChanged` | Details group |
| | `TenderRestricted` | Restricted flag on the Tender and outcome rows. Any other event carrying `restricted: true` also sets it (§2.2 item 5) |
| | `TenderDepartmentsChanged` | Departments group |
| | `TenderDeliverableChanged`, `TenderDeliverableAbandoned` | Deliverable row; maps waiting tasks |
| | `TenderSectionSubmitted`, `TenderSectionReviewed`, `TenderSectionReturned` | Section row |
| | `TenderSubmissionIssued`, `TenderSubmissionResponseReceived`, `TenderDecisionRecorded`, `TenderDeliverableApproved` | Record row |
| | `TenderOutcomeRecorded` | Outcome row |
| | `TenderTenantExchangeRatesChanged` | The tenant's exchange-rates row (§2.2 item 10) |
| `wf-workflow-reporting-q` | `WorkflowTaskCreated`, `WorkflowTaskClaimed`, `WorkflowTaskReassigned`, `WorkflowTaskCompleted`, `WorkflowTaskDeferred`, `WorkflowTaskSuperseded`, `WorkflowTaskFailed` | Task row (§2.2 items 8 and 9) |

1. A type the handler does not list is acknowledged and ignored, so a new type on the topic changes nothing.
2. A task event whose `subject_id` or `business_key` is not a UUID belongs to another workflow: it is acknowledged and skipped, counted on `events_dropped_total{reason="not_tender"}`, and never dead-lettered (open item B9).
3. The envelope is checked before the payload is decoded. An envelope whose tenant or id is not a UUID, or whose time is more than 300 seconds ahead, goes to the dead-letter queue with its reason (`invalid_envelope` or `future_time_clamp`). A payload that fails its schema goes there with the reason `schema_violation`.
4. A Tender event before the tenant's restore cutoff, and any event of a deleted tenant, is dropped as §2.3 states.
5. An event of a tenant with no `tenant_state` row starts the tenant's first rebuild (§2.3 item 8).
6. An event's transaction runs through the platform inbox, which does not retry a deadlock: the message stays on the queue and is delivered again.

## 6. Security

### 6.1 Database and tenant isolation

1. The service owns one PostgreSQL database, `tender_reporting`, reached through the platform pooler with platform-pgcommon in transaction mode. The database has the `btree_gin` extension, which the platform creates with the database.
2. Every tenant table has row-level security enabled and forced, comparing `tenant_id` with the transaction-local `app.tenant_id`, which pgcommon sets from `x-tenant-id`, the path tenant of a mesh route, or the tenant of the event or claimed rebuild.
3. Roles:

| Role | Login | Privileges |
| :--- | :--- | :--- |
| `tr_migrator` | Migration Job only, direct connection | Owns the schema; runs migrations. Member of `tr_system`, granted by the platform's role setup with the other roles, so the migration can hand the two functions to `tr_system`. It needs no superuser right: the migration lends `tr_system` CREATE on the schema for that step and takes it back. |
| `tr_app` | API pool | SELECT on the read-model tables; SELECT, INSERT and UPDATE on `tenant_state` (the rebuild request). Member of `tr_tenant_delete` with `INHERIT FALSE`, granted by the platform's role setup. |
| `tr_worker` | Worker pool and the CronJob | SELECT, INSERT, UPDATE and DELETE on the read-model tables and `tenant_state`; the inbox table; EXECUTE on the two functions of `tr_system`. No row-level security bypass. |
| `tr_system` | No login | Bypasses row-level security. Owns two `SECURITY DEFINER` functions: one claims requested tenants and returns their ids, the other returns the count of seeding tenants and the age of the oldest. |
| `tr_tenant_delete` | No login | SELECT and DELETE on the read-model tables; SELECT, INSERT and UPDATE on `tenant_state` for the marker. |

4. At start the service reads the role of each pool and refuses to start when it is not the role the pool expects, or when a pool that serves tenant requests holds a role that bypasses row-level security.
5. `security_events_total{event}` counts a security event once per refused request: `tenancy_violation` for a refusal by row-level security (`500 INTERNAL_ERROR`) and for a path tenant that differs from `x-tenant-id` (`403 TENANT_PATH_MISMATCH`), and `caller_not_admitted` for a mesh caller that is not on the route's allow-list (`403 CALLER_NOT_ADMITTED`). Either event pages. Both series exist at 0 from the start, so the first event alerts.

### 6.2 Mesh and network

AuthorizationPolicy on the `tender-reporting` pods:

| Path | Methods | Principal |
| :--- | :--- | :--- |
| `/api/v1/analytics/*`, `/api/v1/tenders/*/progress`, `/api/v1/workload` | GET | The gateway |
| `/api/v1/internal/tenants/*/read-model` | DELETE | `tender-app/tender-departure` |
| `/api/v1/internal/tenants/*/rebuild` | POST, GET | The operator tooling (`mesh.callers.operator`) |
| `/metrics` on port 9090 | GET | The metrics scraper |

The worker pods accept only the metrics scraper.

Egress, through a default-deny NetworkPolicy:

| Destination | Workload | Reason |
| :--- | :--- | :--- |
| The database pooler; the direct address (migration Job only) | All | Reads, writes and migrations |
| The Tender Service (`tender-app`, `tender-service`) | Worker | The reporting export |
| The Workflow Engine | API, worker | The task list for the workload view; the open-task read for a rebuild |
| The Tender ACL Service | API | TAC-5 (open item B2) |
| The Catalog | API | The department read (open item B4) |
| SQS and STS endpoints | Worker | Both queues |
| The Pushgateway | CronJob | Job metrics |
| The trace collector | All | Traces |

## 7. Operations

### 7.1 Workloads

| Workload | Kind | Runs | ServiceAccount, database login |
| :--- | :--- | :--- | :--- |
| `tender-reporting` | Deployment, 2 to 6 replicas | The three user routes and the three mesh routes | `tender-reporting`; `tr_app` (the deletion route switches to `tr_tenant_delete` in a transaction-local role) |
| `tender-reporting-worker` | Deployment, 2 to 8 replicas, scaled on the depth of both queues | The consumers of `tender-reporting-q` and `wf-workflow-reporting-q`; the rebuild runner, which claims requested tenants every 10 seconds, one tenant per runner at a time, including a tenant whose rebuild lease expired | `tender-reporting`; `tr_worker` |
| `tender-reporting-inbox-prune` | CronJob, daily 03:30 UTC | Deletes `processed_events` rows older than 8 days | `tender-reporting`; `tr_worker` |
| `tender-reporting-migrate` | Helm `pre-install` and `pre-upgrade` Job | The platform-events inbox migrations, then the service's migrations, which grant on the inbox table and so need it to exist. Its ServiceAccount and its NetworkPolicy are hooks ahead of it, so a first install has both | `tender-reporting-migrator`; `tr_migrator` |

1. The CronJob has `concurrencyPolicy: Forbid`, pushes `job_last_success_timestamp_seconds`, `job_interval_seconds` and `job_stale_after_seconds` on success (prefixed as §7.4 item 2 states), and exits non-zero on failure. Every run also pushes `job_items_total`, labelled by `result`, which counts what the run handled (the inbox prune counts `deleted`).
2. The runner extends its lease after each page and every `leaseSeconds / 2`, at most 30 seconds, while it waits between retries, and ticks its liveness heartbeat at each of those steps, well inside the 90 seconds after which a silent worker is restarted (§8.1). The worker exposes `rebuild_duration_seconds`, `rebuild_failures_total` and `oldest_seeding_age_seconds` on its metrics port; nothing per tenant is pushed.

### 7.2 Caching

The resolved ids of `TENDER_BD` and `CONTRACTS` are cached in process per tenant: fresh for 600 seconds, then served for up to 24 hours past expiry while the Catalog fails. Nothing else is cached.

### 7.3 Failure handling

| Dependency | Failure | Behaviour |
| :--- | :--- | :--- |
| PostgreSQL | Down or a statement timeout (5 s; 15 s for an analytics query) | `503 SERVICE_UNAVAILABLE`; a consumer leaves the message for redelivery. Readiness fails after 2 consecutive probe failures. |
| PostgreSQL | A deadlock, or a lock timeout (2 s) | A deadlock runs the transaction function again from its start, up to 5 attempts with a short growing wait, so the function holds no call to another service. A deadlock that outlasts the attempts, and a lock timeout, which is not retried, answer `503 SERVICE_UNAVAILABLE`, as a database that does not answer does. An event's transaction runs through the platform inbox, which does not retry a deadlock; the message stays on the queue and is delivered again. |
| Tender ACL Service | TAC-5 fails or times out (250 ms, one retry) | `503 TENDER_ACL_UNAVAILABLE`; nothing restricted is shown. |
| Catalog | Down | Cached ids served for 24 hours past expiry; with no id, `503 DEPARTMENTS_UNAVAILABLE`. A code the Catalog no longer knows is counted on `catalog_code_missing_total`. |
| Workflow Engine task list | `5xx` or 2 s timeout, one retry; an overall budget of 10 s for the engine reads of one request | `503 WORKFLOW_ENGINE_UNAVAILABLE` on the reader's own workload; a department's workload, reports and progress still answer. |
| Tender export or the engine's open-task read | A `4xx` refusal, a `5xx` or a timeout per page (`TENDER_TIMEOUT` for the export, `REBUILD_ENGINE_PAGE_TIMEOUT` for the engine, 5 s each by default); the Tender export answers during the Tender Service's restore hold (Tender LLD §20.3) | The runner retries a page whose read or apply failed with backoff (15 s doubling, capped at 5 minutes) while its lease holds; after 12 failed attempts it stops, counts `rebuild_failures_total`, and lets the lease expire, so another runner resumes the tenant with a new generation. A lease extension and the flip that fail on the database are retried in the same way. The current generation keeps serving. |
| Tender export | An item that fails to decode | The rebuild fails at once with no retry, counts `rebuild_failures_total` and lets the lease expire, as after the last attempt above. |
| Any peer | An answer that times out or breaks off while it is read | Counts as the peer being unavailable, with the retries and the answer of that case. |
| SQS | Down | The consumers retry with the library's backoff; freshness degrades and alerts. |
| Message schema | A message fails its schema | The dead-letter queue, as the platform library does. |

### 7.4 Observability

1. Logs, metrics and traces go through platform-gincommon. A request's log line carries the tenant, the route, the Tender id where the route has one and the trace id. An event's log line carries the tenant, the event type, the Tender id where the event has one, the event id and the trace id. No log line carries a reader's report figures.
2. Service metrics, prefixed `tender_management_tender_reporting_`: `event_apply_lag_seconds` (histogram, envelope time to apply, by `stream`), `events_dropped_total{reason}` (`cutoff`, `deleted_tenant`, `unknown_type`, `not_tender`), `rebuild_duration_seconds`, `rebuild_failures_total`, `oldest_seeding_age_seconds` (gauge, the age of the oldest seeding tenant), `security_events_total{event}` (§6.1 item 5), `catalog_code_missing_total{code}`, and the job metrics of §7.1. The service records `platform_dependency_request_seconds` on every attempt of every call to a peer (the Tender export, the engine, the Tender ACL Service and the Catalog), labelled by `dependency` (`tender-service`, `workflow-engine`, `tender-acl` or `catalog`), `operation` and `outcome` (`success` or `error`). Job metrics carry the `cronjob` label through the Pushgateway's grouping key, which adds the job's name (`inbox-prune`) to every series a run pushes; the service sets no such label itself. The platform libraries export the HTTP and queue metrics.
3. Objectives, over 30 days: availability 99.9 percent of requests answer without a `5xx`; 99 percent of progress and workload reads within 500 ms; 99 percent of analytics reads within 2 s; 99 percent of events applied within 60 s of their envelope time.
4. The alert rules are in `tender_reporting_alerts.yaml`, tested by `tender_reporting_alerts_test.yaml`. Each alert names its runbook step.

| Alert | Severity | Fires when | Runbook step |
| :--- | :--- | :--- | :--- |
| `TenderReportingAvailabilityFastBurn`, `...SlowBurn` | page, ticket | The availability budget burns 14.4x over 1 h and 5 m, or 6x over 6 h and 30 m | Check the database and recent deploys. |
| `TenderReportingViewLatencyFastBurn`, `...SlowBurn` | page, ticket | The progress and workload latency budget burns as above | Check the database, TAC-5 and the engine. |
| `TenderReportingAnalyticsLatencyFastBurn`, `...SlowBurn` | page, ticket | The analytics latency budget burns as above, with at least 20 analytics requests in the long window | Check the slow report queries. |
| `TenderReportingFreshnessFastBurn`, `...SlowBurn` | page, ticket | The freshness budget burns as above | Check the queue depth, the worker replicas and the database. |
| `TenderReportingCrossTenantViolation` | page | Any tenancy violation or unadmitted mesh caller in 5 minutes | Treat as a security incident. |
| `TenderReportingTenderAclDegraded` | ticket | At least 10 TAC-5 calls over a 10-minute window with more than half failing, for 10 minutes | Check the Tender ACL Service. |
| `TenderReportingEngineDegraded` | ticket | At least 10 engine calls over a 10-minute window with more than half failing, for 10 minutes | Check the Workflow Engine. |
| `TenderReportingDeadLetters` | ticket | A dead-letter queue holds a message for 5 minutes | Read the message's reason and redrive or discard it. |
| `TenderReportingRebuildFailing` | ticket | A rebuild failed in the last hour | Read the runner's log for the tenant and the dependency. |
| `TenderReportingSeedingSlow` | ticket | The oldest seeding tenant has been seeding for 30 minutes | Check the runner and the export. |
| `TenderReportingCatalogCodeMissing` | ticket | The Catalog no longer knows `TENDER_BD` or `CONTRACTS` | Align the configuration with the Catalog. |
| `TenderReportingJobStale` | ticket | The CronJob has not succeeded within its stale-after time | Read the job's last run. |
| `TenderReportingJobNeverSucceeded` | ticket | The CronJob has pushed an interval for two intervals and no success | Read the job's runs since the deploy. |
| `TenderReportingCronJobRunFailed` | ticket | Kubernetes reports a failed Job of the CronJob (the migration Job excluded) | Read the job's last run. |
| `TenderReportingPodRestarting` | ticket | A pod restarted more than 3 times in 30 minutes | Read the pod's logs and events. |

## 8. Deployment

### 8.1 Chart values and probes

| Chart value | Meaning | Default |
| :--- | :--- | :--- |
| `api.replicas.min`, `api.replicas.max` | The API autoscaler bounds, on CPU at 70 percent and memory at 80 percent | `2`, `6` |
| `worker.replicas.min`, `worker.replicas.max`, `worker.scale.queueDepth` | The worker autoscaler bounds and its target on the external metric `platform_queue_depth`, the depth of both queues, per replica (open item B8). The worker samples the depth every 30 seconds; the interval is not a setting | `2`, `8`, `500` |
| `pdb.minAvailable`, `worker.pdb.minAvailable` | PodDisruptionBudgets | `1`, `1` |
| `resources.*`, `worker.resources.*` | Per pod | `250m`/`256Mi`, `1`/`512Mi`; worker `500m`/`512Mi`, `2`/`1Gi` |
| `topologySpread` | Spread across availability zones | Zone, `maxSkew: 1` |
| `port`, `metricsPort` | The application port, which also serves the probes, and the metrics port | `8080`, `9090` |
| `database.urlFile`, `database.workerUrlFile`, `database.migrationUrlFile` | Mounted secret files: the API and worker pooler URLs and the direct migration URL | Per environment |
| `tender.baseUrl`, `engine.baseUrl`, `tenderAcl.baseUrl`, `catalog.baseUrl`, `pushgateway.url`, `otel.endpoint` | Peer addresses | Per environment |
| `queues.tenderUrl`, `queues.engineUrl` | `tender-reporting-q`, `wf-workflow-reporting-q` | Per environment |
| `rebuild.leaseSeconds`, `rebuild.pollSeconds` | The runner's lease and claim interval | `120`, `10` |
| `env.TENDER_TIMEOUT`, `env.REBUILD_ENGINE_PAGE_TIMEOUT` | The time allowed for one page of the Tender export and one page of the engine's open-task read | `5s`, `5s` |
| `env.PG_STATEMENT_TIMEOUT` | The statement timeout of every query except an analytics query | `5s` |
| `env.PG_ANALYTICS_STATEMENT_TIMEOUT` | The statement timeout of an analytics query | `15s` |
| `env.PG_LOCK_TIMEOUT` | The time a statement waits for a lock | `2s` |
| `env.TENDER_ACL_TIMEOUT` | The time allowed for one TAC-5 call, which is retried once | `250ms` |
| `env.ENGINE_TIMEOUT` | The time allowed for one call to the engine's task list, which is retried once | `2s` |
| `env.CATALOG_TIMEOUT` | The time allowed for one Catalog call | `1s` |
| `shutdownGraceSeconds` | `SHUTDOWN_GRACE` | `25` |
| `mesh.callers.*` | `gateway`, `tenderDeparture`, `operator`, `metricsScraper` | Per environment |

These values are fixed in the service and are not settings:

| Value | Meaning | Fixed at |
| :--- | :--- | :--- |
| Catalog cache | Fresh time, then the stale window while the Catalog fails | 600 s, 24 h |
| Tenant deletion | The time budget of one call, and the rows deleted per table in one batch | 8 s, 1,000 |
| Rebuild page retry | Attempts, the first wait, which doubles, and its cap | 12, 15 s, 5 min |
| Deadlock retry | Attempts of a transaction function | 5 |
| Engine reads of one request | The overall budget, and the request's own deadline | 10 s, 30 s |
| Liveness heartbeat | The time a consumer or the runner may go without ticking | 90 s |
| Inbox retention | The age after which the CronJob deletes `processed_events` rows | 8 days |

1. Probes, on the application port: startup `/healthz` every 2 s up to 60 s; liveness `/healthz` every 10 s, 3 failures, which on the worker also fails when a consumer or the runner has not ticked for 90 s; readiness `/readyz`, one trivial database query within 1 s, every 5 s, 2 failures. Each workload reports on `/readyz` the peers it calls, and a peer never gates readiness: the API reports the engine, TAC-5 and the Catalog; the worker reports the Tender Service and the engine. Readiness answers within its 1 s deadline whatever a peer does: a peer that has not answered by then is reported unavailable.
2. At start the service checks the pool roles (§6.1 item 4).
3. On the termination signal an API pod fails readiness, waits 5 seconds and drains within `SHUTDOWN_GRACE`; a worker pod stops receiving and claiming, finishes its in-flight messages and exits; a rebuild it held resumes on another runner when the lease expires.
4. The migration Job connects directly, sets a lock timeout of 5 seconds, builds an index on a populated table without blocking writes, and changes a column by expand and contract over two releases. A failed Job stops the rollout.
5. Configuration arrives as environment variables through the chart; secrets arrive as mounted files. The service runs in namespace `tender-app` under ServiceAccount `tender-reporting`.

## 9. Recovery

### 9.1 Restores and recovery

1. **Tender Service restore.** The Tender restore runbook calls the rebuild route for every tenant with `cutoff` set to the time the Tender restore completed, and waits for each tenant's flip, read through the status route, before it clears `RESTORE_HOLD` (Tender LLD §20.6). Reporting keeps answering from the current generation until each flip.
2. **Workflow Engine restore.** The engine's restore runbook calls the rebuild route for every tenant, with no cutoff, so the task rows are read again from the open-task read.
3. **Reporting database loss.** The database is recreated empty, the service starts, and the operator tooling calls the rebuild route for every active tenant, listed from IAM (open item B5). Each tenant answers `503 READ_MODEL_SEEDING` until its rebuild flips. A snapshot restore misses every event consumed since the snapshot, so it is followed by the same rebuild of every tenant.
4. **Tenant deletion.** The Tender Service's departure job calls the deletion route (contract §5); the route sets the marker, clears any rebuild lease and request, and deletes in batches within 8 seconds, resumed by the job's repeats.

## 10. Edge Cases

### 10.1 Read model

| Case | Behaviour |
| :--- | :--- |
| A Section event arrives before its Deliverable's | The Section row is written; the progress view shows it once the Deliverable arrives. |
| An abandonment arrives before its Deliverable | The Deliverable row is created in state `abandoned` with its Tender, Stage and owning department from the event, and its other columns empty until they arrive. |
| `TenderRestricted` arrives before an earlier lifecycle event | The flag is set; the lifecycle event later applies to the state group, whose sequence is lower. |
| `TenderAccepted` arrives before `TenderReceived` | The state group takes Accepted; `received_at` is set when `TenderReceived` arrives. |
| Two events of one transaction | They carry the same `chain_seq`, and each applies to its own group. |
| A claim before its task's creation | The row is created with the lead; the creation fills only the empty columns. |
| A reassignment before its task's creation | The row is created with the new holder and remembers whom that holder replaced; the creation adds the other holders. |
| A task's end before its creation | The row is created ended and never reopens. |
| A rebuild while events arrive | Events apply to both generations under the key-share lock; the flip makes the rebuilt one current. |
| Two rebuild requests for one tenant | The second is kept, its cutoff raised when later, and a new rebuild follows the flip. |
| A Tender purged at the end of its retention | Its rows stay until the next rebuild, which leaves them out; its outcome row stays in every generation. |
| A restricted Tender with an outcome | The outcome row is restricted too, and outcome reports leave it out for a reader without a grant. |
| A currency sub-group of 2 Tenders inside a group of 5 | The sub-group is suppressed and the rest of the group is returned. |
| An event for a deleted tenant | Dropped, with no inbox row. |
| Two rates events out of order | The one with the higher `settings_version` stands. |
| The base currency changes | The event carries the new base currency and an empty rate list; base totals then convert nothing until rates are entered, and name every other currency as unconverted. |
| A rate for the base currency itself | Never used: an amount already in the base currency is taken as it is. |
| A Tender won, then withdrawn by the counterparty | Counted apart from the rate, not as won. |
| A Deliverable with a due date and no open step | Shown with its due date, its owner, no holder and no step due date. |
| A task of a department whose Tender is restricted | Left out of that department's workload for a reader with no grant, as for the reader's own workload. |

### 10.2 API

| Case | Behaviour |
| :--- | :--- |
| A report over a period with no data | `200` with an empty `groups` list. |
| `hit-rate` with no won or lost Tender in a group | `rate` is null; the counts are returned. |
| A reader with standing loses it between two pages of the workload | The next page filters with the current standing. |
| A progress view during a rebuild | Served from the current generation, whole. |
| A rebuild asked while one runs | `202`; the request waits and a new rebuild follows the flip. |
| The engine down during a workload read | `503 WORKFLOW_ENGINE_UNAVAILABLE`; the progress view and reports still answer. |
| A new Tender event type published before Reporting knows it | Acknowledged and ignored. |
| `base_total=true` on a tenant with no base currency | `200`; `base_currency` and the `base_total` of every group that is not suppressed are null. |
| `base_total` on `hit-rate`, `outcome-reasons` or `competitors` | `400 VALIDATION_FAILED`: those reports carry no money total. |
| A department's workload asked by a reviewer of that department | `403 ROLE_INSUFFICIENT`. |
| A department's workload while the engine is down | Served from the read model. |

### 10.3 Operations

| Case | Behaviour |
| :--- | :--- |
| Two runners claim one tenant | The claim function hands a tenant to one runner under the lease; the other gets the next. |
| A worker dies mid-rebuild | The lease expires; the claim function hands the tenant to another runner, which starts a new generation after removing the half-built one. |
| A queue surge during a rebuild | The worker scales out; freshness may burn, and the rebuild continues. |
| A rebuild requested for every tenant at once | The runners take one tenant each; the rest wait in the request list. |
| The engine's open-task read answers `403` because the engine has not admitted the service (open item B1) | The rebuild page fails and retries as any failed page does; the current generation keeps serving. |
| An event type unknown to this version | Acknowledged, counted on `events_dropped_total{reason="unknown_type"}`. |

## Appendix A — Design Decisions

| # | Decision | Options | Choice | Reason |
| :--- | :--- | :--- | :--- | :--- |
| R1-1 | Read model, rebuild and reports scope | The read model only; the read model with rebuild and report definitions | The read-model tables with their field-group sequences, the task rows, the inbox, the rebuild, and the definitions of every report and view | A report is defined by the rows it reads, so both are settled together. |
| R1-2 | Field-group sequences | Columns on one row; a table per group | One `rm_tender` row per Tender with `state_seq`, `details_seq` and `departments_seq`; Deliverables, Sections, records and outcomes are rows of their own with one sequence each | One row per Tender keeps the report queries to one table. |
| R1-3 | Rebuild | A generation per tenant; hold and reload | Every row carries its tenant's generation. A rebuild writes a new generation beside the current one while events apply to both, then flips the tenant's current generation and deletes every other generation | Readers always see a whole read model, including during a rebuild. |
| R1-4 | Report computation | Aggregates on read; precomputed aggregates | One aggregate query per report over the current generation, with the restricted filter and small-group suppression applied per reader | The restricted filter depends on the reader, so precomputed totals would have to be undone per reader. A tenant holds a few thousand Tenders at most. |
| R1-5 | Task rebuild source | A new engine read; tasks outside generations; a live read | A rebuild reads the tenant's open tasks through the engine's mesh-only system-caller task list, whose items carry the Tender and the Stage (Reporting–Workflow Engine contract v0.3 §5) | The read model then holds nothing it cannot rebuild. |
| R1-6 | Currency | Per currency; converted | Every money figure is grouped by its ISO currency. A report may also return a total in the tenant's base currency, converted at the Tender Service's rates (R1-13 and R1-14) | Figures per currency stay exact; the base-currency total is the business's optional addition. |
| R1-7 | Who reads the reports | Any member; Tender Admin, Tenant Admin and Contracts | A Tender Admin, a Tenant Admin, or a member of the department the Catalog code `CONTRACTS` resolves to (a Contracts user as Tender LLD 0.35 §7.1.0 item 5 defines one) | Reports span the tenant's whole pipeline and its commercial results. |
| R1-8 | Who reads a progress view | Any member; the Tender Service's standing rule | The Tender Service's standing rule (Tender LLD §7.1.0), evaluated on the read model and the task rows | A reader sees in Reporting exactly the Tenders they see in the Tender Service. |
| R1-9 | Hit-rate basis | Tender rows; outcome rows | Closed Tenders are counted from outcome rows by `submitted_at`; awaiting Tenders from Tender rows. A withdrawal by the company counts as lost; a withdrawal by the counterparty and a lapse are left out of the rate and counted apart. A Tender won and later withdrawn counts by who withdrew it. A Tender with no client groups under a null key. An `all` grouping gives the whole tenant | A past period never changes after a purge. Tender HLD §6.9.7 sets the treatment of withdrawals and lapses. |
| R1-10 | Pipeline states | Without Won; with Won | Received, Assessing, Active, Submitted, Won and On hold, the Tender Service's live states | Won shows value awaiting its contract. |
| R1-11 | What starts a rebuild | A mesh route and an automatic seed; a runbook only | A mesh-only rebuild route for operator tooling and runbooks, and an automatic rebuild the first time an event arrives for a tenant Reporting does not know | Existing tenants are seeded when the service first goes live, and an operator can rebuild one tenant at a time. |
| R1-12 | Events from before a Tender restore | A cutoff time on the rebuild; purging the queue | A rebuild started by the Tender restore runbook carries a cutoff, the time the Tender restore completed, kept on the tenant after the flip. A Tender event whose envelope time is before it is dropped | A restored chain reuses sequence numbers, so an older event could otherwise beat the export. |
| R1-13 | Exchange rates | A call to the Tender Service when a report is read; a copy in the read model | One `rm_exchange_rates` row per tenant and generation: the base currency and the rates in force, from `TenderTenantExchangeRatesChanged` and the export kind `exchange_rates`, ordered by the Tender settings row's version (Tender–Reporting contract 0.6 §3.3 and §4.7) | Reporting answers from its read model only, and a rebuild restores the rates with everything else. |
| R1-14 | Base-currency total | Converted at the rate in force when read; at the rate of each Tender's closing | The rates in force when the report is read. A currency with no rate is listed as unconverted and left out of the total. A suppressed currency entry is left out of the total, and the total says so | The Tender Service keeps only the rate in force. Leaving out suppressed entries stops a reader from working out a small group's figure by subtraction. |
| R1-15 | Deliverable owner and dates | The task's due date only; the Deliverable's own date as well | The progress view shows the Deliverable's owner and its own due date, flags it overdue when that date has passed and it is neither approved nor abandoned, and keeps the open step's due date beside them | The Tender Admin chases a Deliverable by its date and its owner (business row N5); the step date tells who is late within it. |
| R1-16 | Bid capacity | No figure; Active and On hold from Active | The pipeline returns the count of Active Tenders plus On hold Tenders held from Active, and splits the On hold group by the state each was held from | The figure the subscription limit counts (business row A8), seen beside the pipeline. The fewer-than-3 suppression applies to it and to the pipeline for every reader (Tender HLD §15.4). |
| R1-17 | Bid cost by category | The total only; per category as well | The bid-cost report also sums each bid cost category per currency, keyed by the tenant's category key | Bid cost is recorded by category so that it can be reported (business row A12). The front end shows the labels from the Tender Service's settings. |
| R1-18 | Department workload | The engine's task list; the read model | A department's approver, a Tender Admin or a Tenant Admin reads the open tasks of a department from the read model's task rows, with each task's holders | Department heads see their own department's workload (business rule R27); a head is read as the department's `approver` level (§2.4 item 7). The read model already holds every open task of a Tender; the engine's list is by assignee. A Tender Admin and a Tenant Admin read every department's workload. |
| R1-19 | Encryption under a tenant key | Encrypt some columns with platform-encryption; none | None | The read model holds identifiers, states, dates, values and outcomes. Its only personal data are user ids, which the Tender Service also stores unencrypted. Tenant deletion removes every row. |
| R2-1 | API and events scope | Routes and specs; routes, mesh routes, event handlers and specs | The three user routes, the three mesh routes, the handlers of both consumed streams, the error codes, and the OpenAPI and AsyncAPI files | A team building the service needs the whole surface in one place. |
| R2-2 | Progress path | The HLD path with an exact gateway route; a `/reporting/` prefix | `GET /api/v1/tenders/{tender_id}/progress`, routed by the gateway to Reporting as one exact path ahead of the Tender Service's `/tenders/*` prefix | The HLD path stands, and the gateway's restricted overlay applies to it as well. |
| R2-3 | Analytics route typing | One route typed per report; one route per report | `GET /api/v1/analytics/{report}` with `report` one of the six reports, and a response that is one of six typed schemas sharing an envelope | The HLD route stands, and each report's fields are explicit. |
| R2-4 | Rebuild route | Asynchronous with a status read; synchronous | `POST /api/v1/internal/tenants/{tenant_id}/rebuild` answers `202`; `GET` on the same path reads its status | A rebuild can take minutes, longer than a mesh call. |
| R2-5 | `as_of` | The request time; the newest event applied | The envelope time of the newest event applied to the tenant's current generation, kept on `tenant_state.last_applied_at` | It tells the reader how current the answer is, as the HLD requires. |
| R2-6 | A tenant still being seeded | Empty answers; a refusal | `503 READ_MODEL_SEEDING` with `Retry-After` while the tenant has no `tenant_state` row or no `seeded_at` | An empty report would read as no business. |
| R2-7 | Workload order | The engine's order; due date | Reporting reads the pages of the reader's open tasks (at most 10 pages per status, and 500 tasks after the filter, with `truncated` beyond), sorts by due date then task id, and pages that list with an offset cursor. A department's list is read from the read model in the same order, keyed by due date and task id | The most urgent task comes first, and a person holds tens of tasks. |
| R2-8 | Base-currency total on the wire | Always returned; asked for | A query flag `base_total` (default `false`) on `pipeline`, `awarded-value` and `bid-cost`; with it, each group carries `base_total` and the answer carries `base_currency` and `rates_used` | A reader who wants exact per-currency figures is not handed converted ones, and the answer shows the rates behind the total. |
| R2-9 | Department workload path | A new path; a query on the workload route | `GET /api/v1/workload?department_id=` on the existing route | No new gateway route is needed, and one route serves both lists. |
| R3-1 | Operations scope | Full operations, then assembly; without alerts | Workloads, database roles, mesh and egress, caching, failure handling, observability with alert rules and promtool tests, deployment, restores and tenant deletion; then the LLD is assembled | The service is deployable from its LLD alone. |
| R3-2 | Workloads | An API and a worker; one Deployment | Deployment `tender-reporting` serves the API; Deployment `tender-reporting-worker` runs both consumers and the rebuild runner, and scales on queue depth | A rebuild or a queue surge never competes with user requests. |
| R3-3 | Freshness objective | 60 s; 5 minutes; 15 s | 99 percent of events applied within 60 seconds of their envelope time, over 30 days | Reports and progress lag the Tender Service by about a minute at worst. |
| R3-4 | Backups | Daily snapshots with recovery by rebuild; point-in-time restore | Daily snapshots, kept for operational diagnosis; a lost or damaged database is recovered by rebuilding every tenant, including after a snapshot restore | The read model holds nothing that cannot be rebuilt, so one recovery path is kept. |
| R3-5 | Rebuild hand-off | The route runs the rebuild; the route records a request the worker claims | The rebuild route sets `rebuild_requested_at` (and the cutoff); the worker's runner claims requested tenants through a claim function under a lease | The API answers at once, and the runner's lease holds across pod restarts. |
| R3-6 | Database roles | One role; a role per workload | `tr_migrator`, `tr_app`, `tr_worker`, `tr_system` and `tr_tenant_delete` | Each workload holds the least privilege it needs, and cross-tenant claims go through functions only. |

## Appendix B — Open Items

| Id | Owner | What is open | Working assumption in this document | Sections |
| :--- | :--- | :--- | :--- | :--- |
| B1 | Workflow Engine (built by the same team) | The Execution Service change that adds `subject_id` and `business_key` to its system-caller task list and admits `tender-reporting` to both task lists (Reporting–Workflow Engine contract v0.3 §5 and §6), and the provisioning of `wf-workflow-reporting-q` with the platform's queues (Tender HLD TND-Q64). The service depends on both | Deployed before phase 2 | §2.3, §4.6, §10.3 |
| B2 | IAM (Tender ACL) | Admission of `tender-reporting` to TAC-5 (Tender HLD TND-Q63) | Admitted before phase 2 | §2.4, §6.2 |
| B3 | Platform (passed on by IAM) | The gateway routes `GET /api/v1/tenders/:tender_id/progress` to this service as one exact path, ahead of the Tender Service's prefix (Tender LLD open item B2) | The gateway does so | §4.5 |
| B4 | Platform, Catalog | The queue `tender-reporting-q` on `tender.events`; admission of `tender-reporting` to the Catalog's department read | Provisioned before phase 2 | §2.4, §5.1, §6.2 |
| B5 | IAM | A list of the active tenants for the operator tooling, used to rebuild every tenant after a database loss | The operator tooling reads it from IAM | §9.1 |
| B6 | Tender Service | Publication of `TenderTenantExchangeRatesChanged` (§3.3) and the export kind `exchange_rates` (§4.7) of the Tender–Reporting contract 0.6. The base-currency total depends on both | Published with the fields of §2.2 item 10 and §3.8 | §2.2, §2.5, §3.8 |
| B7 | Workflow Engine (built by the same team) | How the workload view obtains a Tender id from the public task list (Reporting–Workflow Engine contract §4). The list names no Tender, so the view maps each task through the read model's task rows, and a task the read model lacks is dropped. A `subject_id` and `business_key` on the public list would remove that dependency | The view maps through the task rows | §2.6, §4.6 |
| B8 | Platform | The external metric `platform_queue_depth`, the depth of `tender-reporting-q` and `wf-workflow-reporting-q` summed, offered to the worker's autoscaler through the external-metrics adapter | Provisioned before phase 2, with a target of 500 per replica | §8.1 |
| B9 | Workflow Engine (built by the same team) | ~~Whether the engine can limit the events on `wf-workflow-reporting-q` to Tender workflows by a filter on the subscription, so that Reporting receives no task event of another workflow~~ RESOLVED (rev 0.2 — no subscription filter: the engine's message attributes carry no subject type, and its event body is registry-encoded on the wire. The queue receives every workflow's task events, and Reporting skips and counts the others) | Reporting skips a task event whose `subject_id` or `business_key` is not a UUID and counts it | §2.2, §5.1 |

## Revision history

| Version | Date | Change |
| :--- | :--- | :--- |
| 0.1 | 3 December 2026 | First version: read model, rebuild and reports; API and events; operations. Follows Tender HLD v0.15, the Tender–Reporting contract v0.3 and the Reporting–Workflow Engine contract v0.2. |
| 0.2 | 20 December 2026 | Follows the Tender–Reporting contract v0.6, the Tender Service LLD 0.35 and the business response of 9 December 2026. The Deliverable's owner, due date and an overdue flag in the progress view. Outcomes carry the bid cost currency, its categories and who withdrew. The hit rate counts a company's withdrawal as lost and shows withdrawals by the counterparty and lapses apart (rule R28). The pipeline shows the bid capacity in use and On hold by the state held from (row A8). Bid cost by category (row A12). An optional total in the base currency from the Tender Service's exchange rates, held in the new `rm_exchange_rates` table (rule R30). A department's workload for its approver (rule R27). No encryption under a tenant key (Appendix A, R1-19). Follows the Reporting–Workflow Engine contract v0.3: a rebuild reads open tasks from the engine's system-caller task list. Rebuild: a fill of empty task columns only, per-page timeout, retry rule and the skip of a task of another workflow. Reports: the suppression of a sum when a part is suppressed, bid-cost hours shown from 3 Tenders, competitor name merging, and pipeline value entries counted by valued Tenders. Views: the workload's mapping through task rows, its page cap, budget and offset cursor, and the standing of a task's assignee or lead. API: the order of the checks, the strict query and rebuild body rules, one snapshot per read pass, and the error codes sorted by status. Events: envelope checks before decoding, and no subscription filter on the engine queue (open item B9). Operations: readiness per workload, the autoscaling metric, the settings and fixed values of §8.1, the alert for an unadmitted caller, and log fields. Tender HLD v0.24. |
