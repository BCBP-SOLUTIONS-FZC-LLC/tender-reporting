# Security Policy

## Supported versions

| Version | Supported |
| :--- | :--- |
| `main` (latest) | Yes |
| Older tags | No |

Only the latest commit on `main` receives security fixes before the first release.

## Reporting a vulnerability

Report a vulnerability privately through [GitHub Security Advisories](https://github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/security/advisories/new). Do not open a public issue.

Include:

- the vulnerability and the affected component: an HTTP route, the identity checks, a row-level security policy, a database role, the restricted-Tender filter or an event consumer;
- steps to reproduce;
- the impact: tenant data leakage, a restricted Tender shown to a reader without access, a row-level security bypass, privilege escalation or denial of service;
- any suggested fix or workaround.

### Response timeline

| Step | Target |
| :--- | :--- |
| Acknowledgement | 48 hours |
| Severity assessment | 5 business days |
| Patch release, critical or high | 14 days |
| Public disclosure | After the patch ships |

## Sensitive areas

- **Row-level security.** Every tenant table forces row-level security on the setting `app.tenant_id` (LLD §6.1). The database library sets it transaction-local from the verified identity, the path tenant of a mesh route, or the tenant of the event or claimed rebuild. A session-level setting would leak a tenant across pooled connections.
- **Database roles.** The API, the worker and the tenant deletion each run under their own role (`tr_app`, `tr_worker`, `tr_tenant_delete`), and the service refuses to start when a pool's role is not the one it expects (LLD §6.1 item 4).
- **Identity headers.** The service trusts the gateway's identity headers only after its own checks (LLD §4.1). Internal routes under `/api/v1/internal` admit only the mesh principals each route names (LLD §6.2).
- **Restricted Tenders.** A reader sees only the Tenders the Tender ACL Service allows; when it fails, nothing restricted is shown (LLD §2.4, §7.3).
- **Report figures in logs.** A log line never carries a reader's report figures (LLD §7.4 item 1).

## Dependency vulnerabilities

`govulncheck` (`make vuln-check`) and OWASP Dependency-Check run on every CI run, and Trivy scans the image. Report a vulnerable transitive dependency through the advisory process above.
