# S5 Hosting and Persistence Evaluation

**Date:** 20 November 2026  
**Status:** Evaluation Completed (Resolves Phase 0 Task `P0-07`, Runbook `S5`, and `ADR-005`)

---

## 1. Hosting Requirements (AGENTS.md & S5 Criteria)

1. **Zero Spend ($0.00):** No paid plan, credit, or trial that expires before judging concludes (Judging runs Jan 5 – Feb 3, 2027).
2. **No Credit Card Required:** Must allow account creation and deployment without credit card authorization.
3. **HTTPS & Public Routing:** Valid SSL certificate for Forge egress.
4. **SSE Streaming Support:** Reverse proxy must not buffer `text/event-stream` chunks when `X-Accel-Buffering: no` is set.
5. **Request Duration:** Must tolerate connections up to 60–90 seconds for multi-specialist investigation runs.
6. **Persistence for v1:** Lightweight, isolated state storage without expensive multi-tenant infrastructure.

---

## 2. Platform Comparison Matrix

| Platform | Card Required? | Free Tier Terms | Idle / Sleep Behavior | SSE Streaming | Viability Through Feb 2027 | Recommendation |
|---|---|---|---|---|---|---|
| **Render** | **No** (GitHub signup) | Free Web Service (512 MB RAM, 0.1 CPU) | Sleeps after 15 min idle; wakes in ~45–50s on inbound request | **Yes** (supports unbuffered SSE with `X-Accel-Buffering: no`) | **High** (stable free tier) | **Primary Candidate (Free Tier)** |
| **Koyeb** | **Sometimes** (varies by IP/fraud risk) | Free Nano instance | Does not sleep on free tier | **Yes** (native HTTP/2 and SSE) | Medium (verification hurdle) | Backup Candidate |
| **Hugging Face Spaces (Docker)** | **No** (GitHub/Email signup) | 2 vCPU, 16 GB RAM container | Persistent; runs continuously without sleeping | **Yes** (direct HTTP streaming) | **High** (zero spend, robust) | **Alternative Candidate** |
| **Fly.io** | **Yes** (Card mandatory on signup) | N/A | N/A | Yes | **Rejected** (Violates Zero-Card Rule) | Disqualified |
| **Railway** | **Yes** (Paid/trial only) | No permanent free tier | N/A | Yes | **Rejected** (Violates Zero-Card Rule) | Disqualified |

---

## 3. Persistence Evaluation (State Storage)

### Options Evaluated:
1. **In-Memory Store (`MemoryTaskStore`) + In-Process SQLite:**
   * **Pros:** Zero cost, zero external credentials, microsecond latency, zero dependencies, completely isolated per instance.
   * **Cons:** Task state resets if the container restarts.
   * **Suitability:** In A2A 1.0, an incident investigation task is ephemeral (completes in 10–30 seconds during an incident). Once rendered into Jira comments or Rovo Chat, Jira preserves the chat transcript. Therefore, in-process store with local SQLite satisfies v1 requirements.
2. **Turso (LibSQL / Cloud SQLite):**
   * **Pros:** Generous free tier (9 GB storage, 500 databases), no credit card required, native Go driver.
   * **Suitability:** Excellent candidate for Phase 1 if durable cross-restart persistence is demanded.

---

## 4. Selection & Action Plan for S5

1. **Selected Deployment Target:** **Render Web Service (Docker)**
   * Deploy from the GitHub repository (`Dockerfile` provided).
   * Health endpoint: `/healthz`.
   * Environment variable configuration:
     - `FORGE_APP_ID=ari:cloud:ecosystem::app/021e1d66-e13e-4268-b459-94af2a451069`
     - `PORT=3000`
2. **24-Hour Uptime Monitoring Setup:**
   * Configure an external monitor (e.g. UptimeRobot or Cron-job.org) targeting `https://<render-subdomain>.onrender.com/healthz` on a 5-minute ping interval.
   * *Note:* The 5-minute ping also prevents the free Render instance from sleeping, eliminating cold-start latency for hackathon judges!
