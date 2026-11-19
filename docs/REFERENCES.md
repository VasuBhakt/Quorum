# References and source register

**Last checked:** 19 November 2026. Official Atlassian documentation is the source of truth for platform behavior. Re-open the relevant page before implementing or relying on a manifest key, protocol shape, state or permission scope.

## 1. Official competition sources

| Topic | Source |
|---|---|
| Codegeist 2026 rules, eligibility, categories, judging, prizes and submission requirements | https://codegeist2026.devpost.com/rules |
| Codegeist 2026 dates | https://codegeist2026.devpost.com/details/dates |
| Atlassian Codegeist 2025 winners (historical context) | https://www.atlassian.com/blog/development/meet-the-winners-of-codegeist-2025-atlassian-williams-racing-edition |

## 2. Remote agents and A2A

| Topic | Official source |
|---|---|
| Integrate remote agents with Jira — methods, payload, context, task lifecycle, streaming, privacy, identity and errors | https://developer.atlassian.com/platform/forge/remote-agents-in-jira/ |
| Forge module: Rovo Agent Connector (A2A 1.0, JSON-RPC, SSE, connector timeouts, contributor limitation) | https://developer.atlassian.com/platform/forge/manifest-reference/modules/rovo-agent-connector/ |
| A2A specification | https://a2a-protocol.org/latest/specification/ |
| A2A JSON-RPC transport | https://a2a-protocol.org/latest/specification/ |

## 3. Forge Remote security and API access

| Topic | Official source |
|---|---|
| Forge Remote essentials — FIT headers and claims, `principal` claim, JWKS verification | https://developer.atlassian.com/platform/forge/remote/essentials/ |
| Calling Atlassian app APIs from a remote — app-user / app-system tokens and `apiBaseUrl` | https://developer.atlassian.com/platform/forge/remote/calling-product-apis/ |
| Forge Remote manifest: remotes | https://developer.atlassian.com/platform/forge/manifest-reference/remotes/ |
| Forge endpoint manifest | https://developer.atlassian.com/platform/forge/manifest-reference/modules/endpoint/ |
| Forge scopes | https://developer.atlassian.com/platform/forge/manifest-reference/scopes-forge/ |
| Add scopes to call an Atlassian REST API | https://developer.atlassian.com/platform/forge/add-scopes-to-call-an-atlassian-rest-api/ |
| Jira Cloud REST API v3: current user (`GET /rest/api/3/myself`) | https://developer.atlassian.com/cloud/jira/platform/rest/v3/api-group-myself/ |
| Jira Cloud REST API v3 overview and Forge API base paths | https://developer.atlassian.com/cloud/jira/platform/rest/v3/ |

## 4. Install, hosting and optional platform extensions

| Topic | Official source |
|---|---|
| Forge install / distribution | https://developer.atlassian.com/platform/forge/distribute-your-apps/ |
| Provision a Forge demo development site | https://developer.atlassian.com/platform/forge/provision-a-demo-development-site/ |
| Forge SQL limits | https://developer.atlassian.com/platform/forge/limits/ |
| Forge Container services (Preview) | https://developer.atlassian.com/platform/forge/containers-reference/ |
| Forge hosted storage access from a remote | https://developer.atlassian.com/platform/forge/remote/accessing-storage/ |
| Teamwork Graph API (not a v1 dependency) | https://developer.atlassian.com/platform/teamwork-graph/api-reference/overview/ |
| Rovo MCP (Preview; not a v1 dependency) | https://developer.atlassian.com/platform/forge/manifest-reference/modules/rovo-mcp/ |

## 5. Platform facts confirmed in this revision

- Jira remote agents use A2A 1.0 over JSON-RPC 2.0. Streaming is optional at protocol level but recommended; if declared, Jira calls `SendStreamingMessage` and expects SSE.
- `GetTask` is required even when streaming is enabled.
- `SubscribeToTask` reconnect begins with the current task state, then later events; do not substitute a `Last-Event-ID` assumption.
- New tasks begin in `TASK_STATE_SUBMITTED`; terminal tasks are not restarted. A retry creates a new task in the same context.
- `INPUT_REQUIRED` is an interrupted state while the agent waits for user input; Jira does not poll that task in this state.
- Initial work-item messages include a data part with the invoking user account ID and issue basics. Rovo Chat messages contain only a text part.
- The FIT `principal` claim is documented for UI modules only. Resolve the user for remote-agent messages from the app-user token and bind to the context owner.
- FIT must be verified using the official JWKS; the signed app ID must be compared with a trusted app ID.
- Jira REST calls use the `apiBaseUrl` in the FIT and the app-user token for user-permission-aware reads.
- Non-production apps may fail for non-contributor invokers; test a production install from a second site.

## 6. Competitor notes (incomplete discovery sample)

The following items were noted during earlier research and are not a complete market census. Re-validate listing / repository availability and actual feature overlap before making a public competitive claim:

- Forge Incident Commander — incident actions / rollback-oriented workflow.
- Change Suspects — recent changes related to an incident.
- ANTICIPATE — decision support / scenario comparison.
- Accord, Decision Receipt, Decision Drift Radar — adjacent decision / evidence concepts.
- incident.io — adjacent commercial incident-management platform.

Do not claim the market is empty. Public repos, Marketplace listings, Devpost submissions and adjacent products are all potential competitors.

## 7. Research hygiene

When a source is used to implement a behavior, record in `STATUS.md`: URL, date checked, relevant section and the resulting implementation decision. If an official source changes, update the corresponding ADR and document; do not silently rely on a cached summary.
