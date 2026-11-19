# Quorum G0 spike report

**Owner:**  
**Date started:**  
**Date completed:**  
**Branch:** `spike/agent-connector`  
**Decision:** NOT DECIDED / GO / NO-GO

## Summary

- Forge app ID / environment:
- Jira site used:
- Non-contributor site/user:
- Go version:
- Node version:
- Forge CLI version:
- Host candidate:
- Spend incurred: must be zero

## Evidence table

| Spike | Result (Pass / Fail / Partial / Not run) | Evidence link / command / screenshot | Observed behavior and discrepancy |
|---|---|---|---|
| S1 Official sample | | | |
| S2 FIT + user token + `/myself` | | | |
| S3 Go endpoint + A2A + GetTask | | | |
| S4 protocol edges / INPUT_REQUIRED | | | |
| S5 host + durable state + 24h uptime | | | |
| S6 production install + non-contributor | | | |
| S7 Rovo visibility on judge-like site | | | |
| S8 install webhook / auto-provision | | | |

## Identity / permission results

- FIT issuer / audience / app ID verified:
- `installationId` and `cloudId` claim paths:
- Initial `data.userAccountId` matched `/myself.accountId`:
- Text-only chat follow-up identity verified:
- GetTask / SubscribeToTask / CancelTask owner checks verified:
- Limited-permission user test:
- Scopes actually required:

## A2A lifecycle observations

- Initial task state:
- SSE first event:
- `GetTask` behavior:
- `SubscribeToTask` request / response:
- `CancelTask` behavior:
- `INPUT_REQUIRED` stream behavior:
- Chat follow-up behavior / context ID:
- Retry after terminal state:
- Duplicate message behavior:

## Hosting and storage

- No-card / no-spend confirmed:
- HTTPS endpoint:
- SSE buffering / idle behavior:
- Cold-start duration:
- Durable store:
- Restart recovery:
- 24-hour uptime start/end and monitor:
- Path to remain available during judging:

## ADR updates required

- ADR-001:
- ADR-005:
- ADR-010:
- ADR-011:
- ADR-012:
- ADR-014:

## Final decision

**GO only if** the remote-agent path is proven with a non-contributor, caller identity is verified, no unsafe token fallback is needed, and a viable zero-cost host/storage path exists. If a critical security or judge-install gate fails, record NO-GO and follow `docs/08-FALLBACK-RIPCORD.md`.

**Human decision / date:**
