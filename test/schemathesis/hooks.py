"""Schemathesis hooks of the Tender Reporting Service run (test/schemathesis/run.sh).

The service has no command route that takes an Idempotency-Key and no fresh-authentication route, so no hook is needed
yet. schemathesis.toml names this file, so a hook added here applies to every call of the run.
"""
