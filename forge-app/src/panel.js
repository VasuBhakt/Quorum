import { invokeRemote, view } from '@forge/bridge';

const STATE_META = {
  not_configured: { label: 'Not Configured', cls: 'badge-warn' },
  agent_offline: { label: 'Agent Offline', cls: 'badge-err' },
  empty: { label: 'No Issue Context', cls: 'badge-info' },
  ready: { label: 'Ready', cls: 'badge-info' },
  running: { label: 'Running', cls: 'badge-info' },
  partial: { label: 'Partial Evidence', cls: 'badge-warn' },
  conflict: { label: 'Conflict Detected', cls: 'badge-warn' },
  proposal_blocked: { label: 'Proposal Blocked', cls: 'badge-warn' },
  awaiting_user_input: { label: 'Awaiting Approval in Rovo Chat', cls: 'badge-warn' },
  done: { label: 'Completed', cls: 'badge-ok' },
  failed: { label: 'Failed / Canceled', cls: 'badge-err' },
};

let currentTab = 'diagnosis';
let latestData = null;
let lastSuccessTime = null;
let pollTimer = null;

function esc(val) {
  return String(val ?? '')
    .replaceAll('&', '&amp;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;')
    .replaceAll("'", '&#39;');
}

function setBadge(state) {
  const el = document.getElementById('state-badge');
  const info = STATE_META[state] || { label: state, cls: 'badge-info' };
  el.textContent = info.label;
  el.className = `badge ${info.cls}`;
}

function renderStateBanner(data) {
  const banner = document.getElementById('state-banner');
  switch (data.state) {
    case 'not_configured':
      banner.innerHTML = `<div class="banner banner-warn"><strong>Quorum setup incomplete:</strong> Open <strong>Quorum setup</strong> (Jira Apps admin page) or reinstall the app to initialize site provisioning.</div>`;
      return;
    case 'agent_offline':
      banner.innerHTML = `<div class="banner banner-err"><strong>Agent unreachable:</strong> ${esc(data.errorMessage || 'Could not reach Quorum service.')}<br/>Last successful check: ${lastSuccessTime ? esc(lastSuccessTime) : 'None in this session'}.<br/>Remedy: Check <code>/healthz</code> on your Quorum backend and click <strong>Refresh</strong>.</div>`;
      return;
    case 'empty':
      banner.innerHTML = `<div class="banner banner-info">Open a Jira incident work item with a <code>Quorum context</code> block to view diagnostic evidence.</div>`;
      return;
    case 'ready':
      banner.innerHTML = `<div class="banner banner-info"><strong>Ready to investigate ${esc(data.issueKey)}.</strong> Attach <code>metrics.csv</code>, <code>logs.jsonl</code>, <code>runbook.md</code>, and <code>checks.json</code>, then ask <code>@Quorum please investigate ${esc(data.issueKey)}</code> in Rovo Chat.</div>`;
      return;
    case 'running':
      banner.innerHTML = `<div class="banner banner-info"><strong>Specialists running</strong> (${esc(data.elapsedSeconds || 0)}s elapsed): ${esc(data.latestEvent || 'Investigating incident inputs...')}</div>`;
      return;
    case 'partial':
      banner.innerHTML = `<div class="banner banner-warn"><strong>Partial diagnostic coverage:</strong> One or more specialists failed or timed out. Preserved findings are shown below; support cannot exceed <code>plausible</code> if a diagnostic role failed.</div>`;
      return;
    case 'conflict':
      banner.innerHTML = `<div class="banner banner-warn"><strong>Conflicting evidence detected:</strong> Telemetry and Logs disagree beyond the configured tolerance. Remediation is blocked until conflicts are resolved.</div>`;
      return;
    case 'proposal_blocked':
      banner.innerHTML = `<div class="banner banner-warn"><strong>Remediation blocked:</strong> ${esc((data.proposal?.blockingReasons || []).join('; ') || 'One or more recovery gates did not pass.')}</div>`;
      return;
    case 'awaiting_user_input':
      banner.innerHTML = `<div class="banner banner-warn"><strong>Human approval required in Rovo Chat (Panel is read-only):</strong><br/>Send this exact command in the active Rovo Chat thread:<br/><code>${esc(data.expectedCommand || `APPROVE ${data.approvalCode || ''}`)}</code>${data.expiresAt ? `<br/><small>Expires: ${esc(data.expiresAt)} | Bound user: <code>${esc(data.boundIdentity || 'owner')}</code></small>` : ''}</div>`;
      return;
    case 'done':
      banner.innerHTML = `<div class="banner banner-ok"><strong>Investigation &amp; simulated workflow complete.</strong> Review the diagnosis, simulated outcome, and audit timeline below.</div>`;
      return;
    case 'failed':
      banner.innerHTML = `<div class="banner banner-err"><strong>Task stopped:</strong> ${esc(data.failureReason || 'The task failed or was canceled.')} Start a new Rovo Chat message with <code>@Quorum please investigate ${esc(data.issueKey || '')}</code> to begin a fresh task.</div>`;
      return;
    default:
      banner.innerHTML = '';
  }
}

function renderDiagnosisTab(data) {
  const diag = data.diagnosis || {};
  const specs = data.specialists || [];
  const conflicts = diag.conflicts || [];
  let html = '';

  html += `<div class="card"><h3>Diagnosis Summary</h3><div class="kv">
    <div class="k">Hypothesis</div><div><code>${esc(diag.hypothesis || 'H-deploy-associated-regression')}</code></div>
    <div class="k">Support Level</div><div><code>${esc(diag.support || 'unknown')}</code></div>
    <div class="k">Summary</div><div>${esc(diag.summary || data.latestEvent || 'Awaiting specialist correlation.')}</div>
    <div class="k">Evidence IDs</div><div>${(diag.evidenceIds || []).map((id) => `<code>${esc(id)}</code>`).join(' ') || 'None yet'}</div>
  </div></div>`;

  if (conflicts.length > 0) {
    html += `<div class="card"><h3>Conflicts (Side by Side)</h3><div class="split">`;
    for (const c of conflicts) {
      html += `<div class="banner banner-warn"><strong>${esc(c.code)}</strong><br/>${esc(c.description)}<br/><small>Sources: ${(c.evidenceIds || []).map((id) => `<code>${esc(id)}</code>`).join(', ')}</small></div>`;
    }
    html += `</div></div>`;
  }

  if (specs.length > 0) {
    html += `<div class="card"><h3>Specialist Roles</h3><table><thead><tr><th>Specialist</th><th>Role</th><th>Health</th><th>Findings</th><th>Unknowns</th></tr></thead><tbody>`;
    for (const s of specs) {
      html += `<tr><td><code>${esc(s.id)}</code></td><td>${esc(s.role)}</td><td><code>${esc(s.health)}</code></td><td>${esc(s.findingsCount)}</td><td>${esc(s.unknownsCount)}</td></tr>`;
    }
    html += `</tbody></table></div>`;
  }

  return html;
}

function renderEvidenceTab(data) {
  const findings = data.findings || [];
  const unknowns = data.unknowns || [];
  const accessIssues = data.accessIssues || [];
  const issueKey = data.issueKey || '';
  let html = '';

  html += `<div class="card"><h3>Source-Linked Findings (${findings.length})</h3>`;
  if (findings.length === 0) {
    html += `<p class="muted">No verified findings recorded for this task yet.</p>`;
  } else {
    html += `<table><thead><tr><th>Evidence ID</th><th>Support</th><th>Source &amp; Locator</th><th>Claim</th></tr></thead><tbody>`;
    for (const f of findings) {
      const ref = esc(f.SourceRef || f.sourceRef || '');
      const loc = esc(f.Locator || f.locator || '');
      const srcLink = issueKey
        ? `<a href="/browse/${encodeURIComponent(issueKey)}" target="_top" title="Open ${esc(issueKey)} attachments">${ref}</a>`
        : ref;
      html += `<tr><td><code>${esc(f.ID || f.id)}</code></td><td><code>${esc(f.Support || f.support)}</code></td><td>${srcLink} <code>${loc}</code></td><td>${esc(f.Claim || f.claim)}</td></tr>`;
    }
    html += `</tbody></table>`;
  }
  html += `</div>`;

  if (accessIssues.length > 0 || unknowns.length > 0) {
    html += `<div class="card"><h3>Unknowns &amp; Input Gaps (${unknowns.length + accessIssues.length})</h3><ul>`;
    for (const a of accessIssues) {
      html += `<li><strong>${esc(a.Type || a.type)}</strong> (<code>${esc(a.Source || a.source)}</code> @ <code>${esc(a.Locator || a.locator)}</code>): ${esc(a.Message || a.message)}</li>`;
    }
    for (const u of unknowns) {
      html += `<li>${esc(u)}</li>`;
    }
    html += `</ul></div>`;
  }

  return html;
}

function renderRemediationTab(data) {
  const prop = data.proposal || {};
  const outcome = data.outcome;
  const preconds = prop.preconditions || [];
  let html = '';

  html += `<div class="card"><h3>Remediation Gate (Read-Only)</h3><div class="kv">
    <div class="k">Proposal Status</div><div><code>${esc(prop.proposalStatus || 'not_evaluated')}</code></div>
    <div class="k">Environment</div><div><code>${esc(prop.environment || 'simulated')}</code></div>
    <div class="k">Action</div><div><code>${esc(prop.action || 'none')}</code></div>
    <div class="k">Proposal Hash</div><div><code>${esc(prop.proposalHash || 'n/a')}</code></div>
  </div></div>`;

  if (preconds.length > 0) {
    html += `<div class="card"><h3>Prerequisites</h3><table><thead><tr><th>ID</th><th>Class</th><th>Status</th><th>Evidence Source</th></tr></thead><tbody>`;
    for (const p of preconds) {
      html += `<tr><td><code>${esc(p.id)}</code></td><td><code>${esc(p.class)}</code></td><td><code>${esc(p.status)}</code></td><td>${p.source ? `<code>${esc(p.source)}</code> (${esc(p.locator || '')})` : 'None'}</td></tr>`;
    }
    html += `</tbody></table></div>`;
  }

  if (outcome) {
    html += `<div class="card"><h3>Simulated Execution Outcome</h3><div class="kv">
      <div class="k">Before</div><div><code>${esc(outcome.before?.activeDeployment || '')}</code> (${esc(outcome.before?.status || '')})</div>
      <div class="k">After</div><div><code>${esc(outcome.after?.activeDeployment || '')}</code> (${esc(outcome.after?.status || '')})</div>
      <div class="k">Approved By</div><div><code>${esc(outcome.approvedBy || '')}</code> (<code>${esc(outcome.approvalCode || '')}</code>)</div>
    </div><ul>${(outcome.verificationResults || []).map((v) => `<li>${esc(v)}</li>`).join('')}</ul></div>`;
  }

  return html;
}

function renderAuditTab(data) {
  const audit = data.audit || [];
  if (audit.length === 0) {
    return `<div class="card"><h3>Audit Timeline</h3><p class="muted">No immutable audit records logged for this task yet.</p></div>`;
  }
  const rows = audit.map((a) => `<tr><td><code>${esc(a.eventType)}</code></td><td><code>${esc(a.actorId)}</code></td><td><code>${esc(a.createdAt || '')}</code></td></tr>`).join('');
  return `<div class="card"><h3>Append-Only Audit Timeline (${audit.length})</h3><table><thead><tr><th>Stage</th><th>Actor</th><th>Timestamp</th></tr></thead><tbody>${rows}</tbody></table></div>`;
}

function renderActiveView() {
  if (!latestData) return;
  setBadge(latestData.state);
  const metaEl = document.getElementById('meta-line');
  metaEl.textContent = latestData.issueKey
    ? `${latestData.issueKey}${latestData.service ? ` • ${latestData.service}` : ''}${latestData.deployment ? ` (${latestData.deployment})` : ''}`
    : '';

  renderStateBanner(latestData);

  const tabsBar = document.getElementById('tabs-bar');
  const content = document.getElementById('panel-content');
  const hasDetails = !['not_configured', 'agent_offline', 'empty', 'ready'].includes(latestData.state);
  tabsBar.hidden = !hasDetails;

  if (!hasDetails) {
    content.innerHTML = '';
  } else if (currentTab === 'evidence') {
    content.innerHTML = renderEvidenceTab(latestData);
  } else if (currentTab === 'remediation') {
    content.innerHTML = renderRemediationTab(latestData);
  } else if (currentTab === 'audit') {
    content.innerHTML = renderAuditTab(latestData);
  } else {
    content.innerHTML = renderDiagnosisTab(latestData);
  }

  document.getElementById('privacy-footer').textContent =
    latestData.privacyNotice || 'Quorum reads Jira with your own permissions and runs simulated remediation only.';
}

async function fetchPanelState() {
  try {
    const ctx = await view.getContext();
    const issueKey = ctx?.extension?.issue?.key || '';
    const resp = await invokeRemote({
      path: `/api/panel?issueKey=${encodeURIComponent(issueKey)}`,
      method: 'GET',
    });
    const body = typeof resp?.body === 'string' ? JSON.parse(resp.body) : resp?.body;
    if (!resp || resp.status >= 400 || !body?.state) {
      throw new Error(`HTTP ${resp?.status || 'unknown'}`);
    }
    lastSuccessTime = new Date().toLocaleTimeString();
    latestData = body;
  } catch (err) {
    latestData = {
      state: 'agent_offline',
      errorMessage: err?.message || 'Remote backend did not respond.',
    };
  }
  renderActiveView();

  if (pollTimer) clearTimeout(pollTimer);
  if (latestData?.state === 'running') {
    pollTimer = setTimeout(fetchPanelState, 4000);
  }
}

async function initPanel() {
  try {
    if (view?.theme?.enable) {
      await view.theme.enable();
    }
  } catch (_err) {
    // Theme API optional outside Jira dark/light containers
  }
  await fetchPanelState();
}

document.querySelectorAll('.tab').forEach((btn) => {
  btn.addEventListener('click', () => {
    currentTab = btn.dataset.tab;
    document.querySelectorAll('.tab').forEach((b) => {
      b.setAttribute('aria-selected', String(b === btn));
    });
    renderActiveView();
  });
});

document.getElementById('refresh-btn').addEventListener('click', fetchPanelState);
initPanel();

