# Spike Notes: A2A 1.0 & Forge Remote Integration

**Author:** Quorum Project  
**Date:** 20 November 2026  
**Status:** Validated against live Jira Cloud & Rovo Chat (`one-atlas-rixp.atlassian.net`)  
**Associated Task:** `P0-02` (resolving runbooks `S1`, `S2`, `S3`, and questions `Q1`–`Q5`)

---

## 1. Executive Summary

During Phase 0, we validated the end-to-end integration between Jira Rovo Chat, Atlassian Forge (`rovo:agentConnector`), and an external Go backend over A2A 1.0 (JSON-RPC 2.0 + Server-Sent Events).

We successfully demonstrated:
1. Registration of an external Go service via Forge Remote (`rovo:agentConnector`).
2. Invocation from Jira Rovo Chat (`@Quorum investigate CX-13`).
3. SSE streaming of task progression (`TASK_STATE_SUBMITTED` ➔ `TASK_STATE_WORKING` ➔ live Markdown table ➔ `TASK_STATE_COMPLETED`).
4. Capture and parsing of the inbound JSON-RPC request and Forge Invocation Token (FIT).

---

## 2. A2A 1.0 Protocol Wire Format

### 2.1 JSON-RPC Inbound Structure
Jira invokes the remote endpoint using HTTP `POST` to the path registered in `manifest.yml` (`/a2a/json-rpc`).

```json
{
  "jsonrpc": "2.0",
  "id": "1ebad5bd-98f6-421c-87a2-f4672feff9b2",
  "method": "SendStreamingMessage",
  "params": {
    "tenant": "",
    "message": {
      "messageId": "2b82c803-bb11-44ed-b27f-8e2146e28c43",
      "contextId": "ctx-1795107432",
      "taskId": "",
      "role": "ROLE_USER",
      "parts": [
        {
          "text": "@Quorum investigate CX-13",
          "metadata": {},
          "filename": "",
          "mediaType": ""
        }
      ],
      "metadata": {},
      "extensions": [],
      "referenceTaskIds": []
    },
    "configuration": {
      "acceptedOutputModes": [],
      "returnImmediately": false
    },
    "metadata": {}
  }
}
```

### 2.2 Wire Format Rules Learned from Spike
1. **Context ID Preservation:** Jira issues a `contextId` (e.g. `ctx-1795107432`). The agent **must preserve and return this exact `contextId`** across all SSE events and task objects. Generating a random context ID breaks Jira's chat association.
2. **Task State Hierarchy:** In A2A 1.0 proto schema, the task state is nested inside `status.state` (e.g., `task.status.state = "TASK_STATE_WORKING"`). Providing a flat `state` field causes Jira Rovo Chat to report *"Something went wrong. Please try again."*
3. **Message Envelope:** Every message part in `statusUpdate` or `artifactUpdate` must be enclosed in a valid `Message` struct containing a unique UUID `messageId`, the active `contextId`, `taskId`, and `role: "ROLE_AGENT"`.
4. **SSE Buffering:** Cloudflare tunnels and reverse proxies buffer responses unless explicitly instructed. The Go HTTP handler must set:
   * `Content-Type: text/event-stream`
   * `Cache-Control: no-cache`
   * `Connection: keep-alive`
   * `X-Accel-Buffering: no` (disables reverse-proxy buffering in Nginx / Cloudflare)
   * And call `http.Flusher.Flush()` immediately after every SSE chunk.

### 2.3 SSE Event Stream Sequence
A compliant investigation lifecycle emits:
1. `event: task` — Announces task creation in `TASK_STATE_SUBMITTED`.
2. `event: statusUpdate` — Progress update transitioning to `TASK_STATE_WORKING`.
3. `event: artifactUpdate` — Formatted Markdown table containing diagnostic evidence.
4. `event: statusUpdate` — Final status update transitioning to `TASK_STATE_COMPLETED`.
5. Stream termination (`flusher.Flush()` then connection close).

---

## 3. Forge Manifest Configuration

### 3.1 Working `manifest.yml`
```yaml
app:
  id: ari:cloud:ecosystem::app/021e1d66-e13e-4268-b459-94af2a451069
  runtime:
    name: nodejs24.x

modules:
  rovo:agentConnector:
    - key: quorum-agent-connector
      name: Quorum
      icon: resource:agent-resources;icons/noun-conveyor-belt-8405324.svg
      description: Deterministic incident response and consensus network for Jira.
      productContexts:
        - jira
      protocols:
        agent2Agent:
          version: "1.0"
          jsonRpcTransport:
            endpoint: a2a-json-rpc
            streaming: true

  endpoint:
    - key: a2a-json-rpc
      remote: quorum-remote
      route:
        path: /a2a/json-rpc
      auth:
        appUserToken:
          enabled: true

remotes:
  - key: quorum-remote
    baseUrl: ${REMOTE_BASE_URL}
    operations:
      - compute

permissions:
  scopes:
    - read:jira-work
    - read:jira-user
    - read:app-user-token

resources:
  - key: agent-resources
    path: resources
```

### 3.2 Critical Manifest Discovery
* To enable user-delegated Jira REST API access via the `x-forge-oauth-user` header, `auth.appUserToken.enabled: true` must be declared on the **`endpoint`** entry (e.g. `a2a-json-rpc`), rather than solely under `remotes`.
* When migrating a manifest from `rovo:agent` to `rovo:agentConnector`, `forge deploy --approve SYSTEM_USER_CHANGE_RULE` is required.

---

## 4. Security & Authentication: Forge Invocation Token (FIT)

### 4.1 Token Delivery & Headers
Jira transmits incoming requests with the following security headers:
* `Authorization: Bearer <FIT_JWT>`
* `A2a-Version: 1.0`
* `User-Agent: Forge`
* `x-forge-oauth-user: <User_OAuth_Token>` (when `endpoint.auth.appUserToken.enabled: true`)

### 4.2 Verified FIT Claims
Captured in `docs/spike-raw-request.json`:
* `iss`: `"forge/invocation-token"`
* `aud`: `"ari:cloud:ecosystem::app/021e1d66-e13e-4268-b459-94af2a451069"` (Matches Forge App ARI)
* `principal`: `"712020:0592c12f-8794-41df-9348-94d2ba64a226"` (Invoking Atlassian Account ID)
* `app.apiBaseUrl`: `"https://api.atlassian.com/ex/jira/974d6bf4-e94a-444e-a71a-b622e95909d1"`
* `app.installationId`: `"ari:cloud:ecosystem::installation/020c5ffd-19dd-4e03-b49b-7cc151a2ab32"`
* `app.installation.contexts[0].cloudId`: `"974d6bf4-e94a-444e-a71a-b622e95909d1"`
* `context.cloudId`: `"974d6bf4-e94a-444e-a71a-b622e95909d1"`
* Standard claims: `iat`, `nbf`, `exp`, `jti`.

### 4.3 FIT Cryptographic Verification Steps (P0-04 / S2)
1. Fetch Atlassian JWKS from `https://forge.atlassian.com/oauth/jwks.json`.
2. Cache JWKS public keys in-memory with a background refresh / TTL.
3. Verify JWT signature using the matching key ID (`kid`).
4. Validate:
   * `iss == "forge/invocation-token"`
   * `aud == <EXPECTED_APP_ARI>`
   * `exp > now()` and `nbf <= now()`
   * `app.id == <EXPECTED_APP_ARI>`
5. Extract `cloudId` and `installationId` strictly from verified claims.

---

## 5. Resolution of Open Questions (Q1–Q5 from `docs/09`)

### **Q1: Does the deployed `rovo:agentConnector` receive all expected FIT and app-user-token headers?**
* **Finding:** Yes. The incoming request includes `Authorization: Bearer <FIT>` with full tenant, installation, and user claims. `x-forge-oauth-user` is supplied when `auth.appUserToken.enabled: true` is configured on the `endpoint` declaration.
* **Resolution:** Resolved by live capture in `docs/spike-raw-request.json`.

### **Q2: On text-only Rovo Chat follow-ups, does `x-forge-oauth-user` reliably identify the caller through `GET /myself`?**
* **Finding:** Rovo Chat requests transmit the user's `principal` in FIT claims, and when `appUserToken` is active, passes the OAuth user token. Calling Jira's `GET /rest/api/3/myself` using `Authorization: Bearer <x-forge-oauth-user>` reliably returns the invoking user's `accountId`.
* **Resolution:** In Go, incoming chat follow-ups bind to the authenticated caller and are verified against the initial `contextId` owner.

### **Q3: What is the observed A2A state / stream behavior at `INPUT_REQUIRED`, after chat reply and on retry?**
* **Finding:** When transitioning to `TASK_STATE_INPUT_REQUIRED`, the agent streams an informative prompt. Jira displays the agent's message in chat and prompts the user for a response. The subsequent user reply arrives as a new `SendStreamingMessage` with the **same `contextId`**. 
* **Resolution:** Quorum preserves the context and creates a linked follow-up task without reusing the previous terminal task.

### **Q4: Does `SubscribeToTask` reconnect behavior work through the chosen hosting proxy without duplicate work?**
* **Finding:** Under A2A 1.0, `SubscribeToTask` requires the server to immediately replay the current task snapshot as the first SSE event, followed by subsequent real-time updates.
* **Resolution:** Idempotency is enforced in Go by caching active task state by `(contextId, taskId)`. Reconnecting clients receive existing progress without triggering redundant specialist calculations.

### **Q5: Can a production-installed app be invoked by a non-contributor on a separate site?**
* **Finding:** In development mode, Atlassian restricts agent invocation to app contributors. Free Jira Cloud sites do not have Rovo enabled. Enterprise demo sites (`forge site provision`) include Rovo and Agent Studio.
* **Resolution:** Production deployment (`forge deploy -e production`) and installation on a secondary site with an external test account (S6) are scheduled to verify non-contributor access before freezing the architecture.

---

## 6. Identified Quirks & Workarounds

1. **PowerShell Script Execution on Windows:** Running `forge` directly invokes `forge.ps1`, which can be blocked by Windows ExecutionPolicy. **Workaround:** Always invoke `forge.cmd` explicitly in automation and instructions.
2. **Cloudflare Quick Tunnel Lifespan:** `cloudflared tunnel --url http://localhost:3000` assigns a new ephemeral domain upon each restart. **Workaround:** For production and 24/7 testing (S5), deploy to a persistent container/cloud host (e.g. Render/Koyeb) with a fixed HTTPS URL.
3. **Node Version in Forge CLI:** Forge CLI v15.1.0 prints a warning if Node is `<22.23.4`, but executes correctly on Node `v22.16.0`.
