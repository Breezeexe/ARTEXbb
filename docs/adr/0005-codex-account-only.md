# ADR-0005: Codex account is the only AI connection

- Status: accepted by implementation request for [#41](https://github.com/Breezeexe/ARTEXbb/issues/41), following operator acceptance of #40.
- Supersedes: the multi-provider compatibility requirement in the foundation plan (#1), connection settings (#6), the compatibility clause of #40 and AGENTS.md.

## Decision

All model inference uses the official Codex auth/app-server and a ChatGPT account.
An explicit account-advertised model and Standard/Daybreak program selection applies
to chat, task roles, custom agents and AI helpers. The adapter returns structured
host-tool requests to the existing ARTEX harness; Codex built-in tools remain disabled.
Only ARTEX executes tools under its existing grants, scope evaluator and sandbox.

AI API keys, alternate/local providers, custom model endpoints, provider binding and
cross-provider failover are removed from product execution and connection UI.
Legacy connection mutation/model-list endpoints return 410; profile lists are empty.
Historical profile rows remain as record references, not executable connections.
Migration 0073 clears retired AI credentials/bindings without deleting local content.
No AI account is borrowed from environment variables, personal Codex homes or other logins.

## Failure and local access

Every completion rechecks the account identity, connection revision and model/program
entitlement. Logout closes the shared stream and invalidates outstanding results.
Errors do not choose another account, model, access program, API key or provider.
Local workspace authorization remains unchanged (ADR-0004). Dashboard, programs and
local documents do not require AI login. Account/catalog availability does not prove
the effective Daybreak program applied by the upstream server.

## Verification

Imitated official protocol tests cover text, structured tool calls, task goal-tool
execution, chat and shared task-role routing, explicit selection and logout refusal.
A real isolated PostgreSQL fixture covers retirement and local content preservation.
Live account/network-target actions require a separate operator command.
