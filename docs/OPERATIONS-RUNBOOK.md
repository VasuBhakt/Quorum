# Quorum — Hosting Hardening & Operations Runbook

This runbook documents Quorum's zero-spend hosting hardening, health/readiness probes, external uptime monitoring, offline UI behavior, key/configuration rotation, and post-submission availability plan through **3 February 2027** (`P4-06`, `docs/05` Section 7).

> Keep private alert emails, monitor dashboard URLs, and Render credentials **outside** the public repository.

---

## 1. Hosting Architecture & Durability

- **Compute:** Render Free Web Service (`https://quorum-agent.onrender.com`), built from [Dockerfile](../Dockerfile) (`golang:alpine` builder → `alpine:3.21` non-root `quorum` user).
- **Zero-spend constraint:** No paid tier, credit card, or paid external database (`AGENTS.md` Section 4.1).
- **SSE & timeouts:** HTTP server `WriteTimeout` is `120s` with `SSE_KEEPALIVE_INTERVAL=15s` and `X-Accel-Buffering: no` so reverse proxies stream unbuffered SSE cleanly.
- **Storage:** Configure `DATABASE_PATH=/tmp/quorum.db` on Render for pure-Go SQLite (`modernc.org/sqlite`) WAL durability across graceful process restarts, or omit for `MemoryStore`. Because Render free instances sleep after 15 minutes of inactivity (which resets ephemeral `/tmp` state), **continuous external `/healthz` pinging is required** during evaluation.

---

## 2. Health & Readiness Endpoints

| Endpoint | Methods | Purpose | Expected Response |
|---|---|---|---|
| `/healthz` | `GET`, `HEAD` | Lightweight liveness probe for Docker `HEALTHCHECK`, Render, and external uptime monitors. | `200 OK` JSON: `{"status":"ok","service":"quorum-agent","version":"1.0.0","uptimeSeconds":...}` (`Cache-Control: no-store`). |
| `/readyz` | `GET`, `HEAD` | Dependency readiness check: pings backing store (`Ping`), verifies `FORGE_APP_ID` is non-empty, and confirms sample fixtures load cleanly. | `200 OK` JSON (`status: "ready"`) or `503 Service Unavailable` (`status: "not_ready"`, per-check `"ok"`/`"error"`). |

Neither `/healthz` nor `/readyz` logs or returns tokens, secrets, DSNs, or tenant data.

---

## 3. External Uptime Monitor Setup (`[HUMAN]`)

Configure a zero-spend external monitor (e.g., **UptimeRobot** or **Cron-job.org** free tier):
1. **Target URL:** `https://quorum-agent.onrender.com/healthz`
2. **Method:** `GET` (or `HEAD`)
3. **Interval:** Every **5 minutes** (keeps Render below its 15-minute idle spin-down threshold).
4. **Timeout / Alerting:** `10s` timeout; send human email alert after **2 consecutive failures**.
5. **Post-deploy check:** After every Render deploy, manually curl both `GET /healthz` and `GET /readyz` and verify `200 OK`.

---

## 4. Offline UI Behavior

If the backend is temporarily unreachable, sleeping, or returns `5xx`:
- **Jira Issue Panel (`panel.jsx`):** Catches `invokeRemote` errors / HTTP `>= 400`, switches status lozenge to **`Agent Offline`**, displays the error message, last successful check timestamp, and `/healthz` + **Refresh** instructions without crashing Jira.
- **Quorum Setup Wizard (`admin.jsx`):** Switches badge to **`Backend Unreachable`**, disables Load/Reset buttons until reachable, and surfaces **Test Connection** to wake/re-verify the backend.

---

## 5. Secret, JWKS & Token Rotation Procedure

Quorum stores **zero** long-lived Atlassian OAuth secrets or API keys:
1. **Atlassian FIT Signing Keys (JWKS):**
   - `CachedKeySet` ([jwks.go](../agent/internal/auth/jwks.go)) caches Atlassian's public RSA keys from `FORGE_JWKS_URL` (`FORGE_JWKS_CACHE_TTL=1h`).
   - When Atlassian rotates keys and signs a FIT with an unknown `kid`, `GetKey` automatically refreshes JWKS on demand with zero downtime or manual action.
2. **User OAuth Tokens (`x-forge-oauth-user`):**
   - Short-lived per-invocation tokens injected by Atlassian Forge Gateway. Quorum uses them strictly in-memory for the active request and never persists or logs them.
3. **Configuration / App ARI Rotation (`FORGE_APP_ID`, `SKIP_FIT_VERIFICATION`):**
   - Verify `SKIP_FIT_VERIFICATION=false` in Render Environment Variables.
   - If `FORGE_APP_ID` or `FORGE_JWKS_URL` must change: update the Render environment variable → trigger a manual Render restart/deploy → verify `GET /readyz` returns `fitVerification: "enabled"`.
   - Never commit `.env` or secret URLs to git (`AGENTS.md` Rule 4.2).

---

## 6. Post-Submit Operations & Rollback Plan (Through 3 Feb 2027)

1. **Feature freeze & tags:**
   - Tag `v1.0-rc` at Feature Freeze (14 Dec) and `submission` at submission (20 Dec).
   - **Zero feature deployments** between submission (20 Dec) and end of judging (**3 Feb 2027**).
2. **Monitoring cadence:**
   - Automated 5-minute external `/healthz` monitor active continuously through **3 Feb 2027**.
   - Weekly human spot-check: verify `/readyz` returns `200 OK` and run **Test Connection** + **Reset Sample** on the live Jira site.
3. **Outage-only rollback procedure:**
   - If a production outage occurs during judging:
     1. Inspect Render service logs (`[FATAL]`, `[AUTH REJECT]`, `/readyz` output) and Atlassian Developer Status.
     2. If caused by a bad deploy, use Render's **Rollback to previous healthy deploy** (or `git revert` + push on `main`).
     3. Do **not** alter Forge scopes (`forge-app/manifest.yml`) during judging unless fixing a critical outage, as scope changes require user re-consent (`forge install --upgrade`).
