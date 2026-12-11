/**
 * Quorum Jira Issue Panel — Native Forge UI Kit (`render: native`).
 *
 * Replaces the legacy Custom UI iframe bundle so Jira renders Quorum natively inside
 * the host page without loading a `*.cdn.prod.atlassian-dev.net` iframe origin.
 *
 * Workflow & Security Invariants:
 *   - Context is read directly from Jira via `useProductContext()` (`extension.issue.key`).
 *   - All data comes from the Go backend's tenant- and user-scoped `GET /api/panel` endpoint
 *     via Forge Remote (`invokeRemote`), authenticated by FIT + Jira `x-forge-oauth-user`.
 *   - The issue panel is strictly read-only in v1; human approvals happen solely in the active
 *     Rovo Chat thread using the typed single-use command (`APPROVE CONFIRM-...`).
 */
import React, { useCallback, useEffect, useRef, useState } from 'react';
import ForgeReconciler, {
  Box,
  Button,
  Code,
  CodeBlock,
  DynamicTable,
  Heading,
  Inline,
  Link,
  List,
  ListItem,
  Lozenge,
  SectionMessage,
  Spinner,
  Stack,
  Tab,
  TabList,
  TabPanel,
  Tabs,
  Text,
  useProductContext,
  xcss,
} from '@forge/react';
import { invokeRemote } from '@forge/bridge';

const POLL_INTERVAL_MS = 4000;

/** Maps backend `PanelView.state` values to UI Kit `Lozenge` appearances and labels. */
const STATE_META = {
  not_configured: { label: 'Not Configured', appearance: 'moved' },
  agent_offline: { label: 'Agent Offline', appearance: 'removed' },
  empty: { label: 'No Issue Context', appearance: 'inprogress' },
  ready: { label: 'Ready', appearance: 'inprogress' },
  running: { label: 'Running', appearance: 'inprogress' },
  partial: { label: 'Partial Evidence', appearance: 'moved' },
  conflict: { label: 'Conflict Detected', appearance: 'moved' },
  proposal_blocked: { label: 'Proposal Blocked', appearance: 'moved' },
  awaiting_user_input: { label: 'Awaiting Approval in Rovo Chat', appearance: 'moved' },
  done: { label: 'Completed', appearance: 'success' },
  failed: { label: 'Failed / Canceled', appearance: 'removed' },
};

const cardStyle = xcss({
  backgroundColor: 'elevation.surface.raised',
  borderColor: 'color.border',
  borderWidth: 'border.width',
  borderStyle: 'solid',
  borderRadius: 'radius.medium',
  padding: 'space.200',
});

const conflictBoxStyle = xcss({
  backgroundColor: 'color.background.warning',
  borderColor: 'color.border.warning',
  borderWidth: 'border.width',
  borderStyle: 'solid',
  borderRadius: 'radius.medium',
  padding: 'space.150',
});

function healthAppearance(health) {
  const val = String(health || '').toUpperCase();
  if (val === 'SUCCEEDED' || val === 'SUPPORTED' || val === 'ELIGIBLE' || val === 'SATISFIED') {
    return 'success';
  }
  if (val === 'FAILED' || val === 'TIMED_OUT' || val === 'PANICKED' || val === 'CONTRADICTED' || val === 'BLOCKED') {
    return 'removed';
  }
  if (val === 'UNKNOWN' || val === 'PLAUSIBLE' || val === 'ADVISORY_UNKNOWN') {
    return 'moved';
  }
  return 'default';
}

function KeyValueRow({ label, children }) {
  return (
    <Inline space="space.150" alignBlock="center" shouldWrap>
      <Text weight="semibold" color="color.text.subtle">
        {label}:
      </Text>
      {children}
    </Inline>
  );
}

function StateBanner({ data, lastSuccessTime }) {
  switch (data.state) {
    case 'not_configured':
      return (
        <SectionMessage appearance="warning" title="Quorum setup incomplete">
          <Text>
            Open <Text as="strong">Quorum</Text> under Jira Apps admin settings or reinstall the app to initialize site provisioning.
          </Text>
        </SectionMessage>
      );

    case 'agent_offline':
      return (
        <SectionMessage appearance="error" title="Agent unreachable">
          <Stack space="space.075">
            <Text>{data.errorMessage || 'Could not reach Quorum remote service.'}</Text>
            <Text size="small">
              Last successful check: {lastSuccessTime || 'None in this session'}. Check <Code>/healthz</Code> on your Quorum backend and click Refresh.
            </Text>
          </Stack>
        </SectionMessage>
      );

    case 'empty':
      return (
        <SectionMessage appearance="information" title="No issue context">
          <Text>
            Open a Jira incident work item with a <Code>Quorum context</Code> block to view deterministic diagnostic evidence.
          </Text>
        </SectionMessage>
      );

    case 'ready':
      return (
        <SectionMessage appearance="information" title={`Ready to investigate ${data.issueKey || 'this issue'}`}>
          <Text>
            Attach <Code>metrics.csv</Code>, <Code>logs.jsonl</Code>, <Code>runbook.md</Code>, and <Code>checks.json</Code>, then ask{' '}
            <Code>{`@Quorum please investigate ${data.issueKey || '<ISSUE-KEY>'}`}</Code> in Rovo Chat.
          </Text>
        </SectionMessage>
      );

    case 'running':
      return (
        <SectionMessage appearance="information" title={`Specialists running (${data.elapsedSeconds || 0}s elapsed)`}>
          <Inline space="space.100" alignBlock="center">
            <Spinner size="small" label="Investigating incident inputs" />
            <Text>{data.latestEvent || 'Investigating incident inputs...'}</Text>
          </Inline>
        </SectionMessage>
      );

    case 'partial':
      return (
        <SectionMessage appearance="warning" title="Partial diagnostic coverage">
          <Text>
            One or more specialists failed or timed out. Preserved findings are shown below; support cannot exceed{' '}
            <Code>plausible</Code> if a diagnostic role failed.
          </Text>
        </SectionMessage>
      );

    case 'conflict':
      return (
        <SectionMessage appearance="warning" title="Conflicting evidence detected">
          <Text>
            Telemetry and Logs disagree beyond the configured tolerance. Remediation is blocked until conflicts are resolved.
          </Text>
        </SectionMessage>
      );

    case 'proposal_blocked': {
      const reasons = (data.proposal?.blockingReasons || []).join('; ');
      return (
        <SectionMessage appearance="warning" title="Remediation blocked">
          <Text>{reasons || 'One or more deterministic recovery gates did not pass.'}</Text>
        </SectionMessage>
      );
    }

    case 'awaiting_user_input': {
      const expectedCmd = data.expectedCommand || `APPROVE ${data.approvalCode || ''}`;
      return (
        <SectionMessage appearance="warning" title="Human approval required in Rovo Chat (Panel is read-only)">
          <Stack space="space.100">
            <Text>Send this exact single-use command in the active Rovo Chat thread:</Text>
            <CodeBlock text={expectedCmd} language="text" showLineNumbers={false} />
            {data.expiresAt ? (
              <Text size="small">
                Expires: {data.expiresAt} | Bound user: <Code>{data.boundIdentity || 'owner'}</Code>
              </Text>
            ) : null}
          </Stack>
        </SectionMessage>
      );
    }

    case 'done':
      return (
        <SectionMessage appearance="success" title="Investigation & simulated workflow complete">
          <Text>Review the diagnosis, simulated execution outcome, and immutable audit timeline below.</Text>
        </SectionMessage>
      );

    case 'failed':
      return (
        <SectionMessage appearance="error" title="Task stopped">
          <Text>
            {data.failureReason || 'The task failed or was canceled.'} Start a new Rovo Chat message with{' '}
            <Code>{`@Quorum please investigate ${data.issueKey || ''}`}</Code> to begin a fresh task.
          </Text>
        </SectionMessage>
      );

    default:
      return null;
  }
}

function DiagnosisTab({ data }) {
  const diag = data.diagnosis || {};
  const specs = data.specialists || [];
  const conflicts = diag.conflicts || [];
  const evidenceIds = diag.evidenceIds || [];

  const specialistHead = {
    cells: [
      { key: 'id', content: 'Specialist' },
      { key: 'role', content: 'Role' },
      { key: 'health', content: 'Health' },
      { key: 'findings', content: 'Findings' },
      { key: 'unknowns', content: 'Unknowns' },
    ],
  };

  const specialistRows = specs.map((s, idx) => ({
    key: `spec-${s.id || idx}`,
    cells: [
      { key: 'id', content: <Code>{String(s.id || '')}</Code> },
      { key: 'role', content: String(s.role || '') },
      {
        key: 'health',
        content: <Lozenge appearance={healthAppearance(s.health)}>{String(s.health || 'unknown')}</Lozenge>,
      },
      { key: 'findings', content: String(s.findingsCount ?? 0) },
      { key: 'unknowns', content: String(s.unknownsCount ?? 0) },
    ],
  }));

  return (
    <Stack space="space.200">
      <Box xcss={cardStyle}>
        <Stack space="space.100">
          <Heading as="h3" size="xsmall">
            Diagnosis Summary
          </Heading>
          <KeyValueRow label="Hypothesis">
            <Code>{diag.hypothesis || 'H-deploy-associated-regression'}</Code>
          </KeyValueRow>
          <KeyValueRow label="Support Level">
            <Lozenge appearance={healthAppearance(diag.support)}>{String(diag.support || 'unknown')}</Lozenge>
          </KeyValueRow>
          <KeyValueRow label="Summary">
            <Text>{diag.summary || data.latestEvent || 'Awaiting specialist correlation.'}</Text>
          </KeyValueRow>
          <KeyValueRow label="Evidence IDs">
            {evidenceIds.length > 0 ? (
              <Inline space="space.075" shouldWrap>
                {evidenceIds.map((id) => (
                  <Code key={String(id)}>{String(id)}</Code>
                ))}
              </Inline>
            ) : (
              <Text color="color.text.subtle">None yet</Text>
            )}
          </KeyValueRow>
        </Stack>
      </Box>

      {conflicts.length > 0 ? (
        <Box xcss={cardStyle}>
          <Stack space="space.100">
            <Heading as="h3" size="xsmall">
              Conflicts ({conflicts.length})
            </Heading>
            {conflicts.map((c, idx) => (
              <Box key={`conflict-${c.code || idx}`} xcss={conflictBoxStyle}>
                <Stack space="space.050">
                  <Text weight="bold" color="color.text">
                    {String(c.code || 'CONFLICT')}
                  </Text>
                  <Text color="color.text">{String(c.description || '')}</Text>
                  <Inline space="space.075" shouldWrap>
                    <Text size="small" weight="semibold" color="color.text">
                      Sources:
                    </Text>
                    {(c.evidenceIds || []).map((id) => (
                      <Code key={String(id)}>{String(id)}</Code>
                    ))}
                  </Inline>
                </Stack>
              </Box>
            ))}
          </Stack>
        </Box>
      ) : null}

      {specs.length > 0 ? (
        <Box xcss={cardStyle}>
          <Stack space="space.100">
            <Heading as="h3" size="xsmall">
              Specialist Roles
            </Heading>
            <DynamicTable label="Specialist roles and health" head={specialistHead} rows={specialistRows} />
          </Stack>
        </Box>
      ) : null}
    </Stack>
  );
}

function EvidenceTab({ data }) {
  const findings = data.findings || [];
  const unknowns = data.unknowns || [];
  const accessIssues = data.accessIssues || [];
  const issueKey = data.issueKey || '';

  const findingsHead = {
    cells: [
      { key: 'id', content: 'Evidence ID' },
      { key: 'support', content: 'Support' },
      { key: 'source', content: 'Source & Locator' },
      { key: 'claim', content: 'Claim' },
    ],
  };

  const findingsRows = findings.map((f, idx) => {
    const id = String(f.ID || f.id || `ev-${idx}`);
    const support = String(f.Support || f.support || 'unknown');
    const ref = String(f.SourceRef || f.sourceRef || '');
    const loc = String(f.Locator || f.locator || '');
    const claim = String(f.Claim || f.claim || '');
    return {
      key: `finding-${id}-${idx}`,
      cells: [
        { key: 'id', content: <Code>{id}</Code> },
        { key: 'support', content: <Lozenge appearance={healthAppearance(support)}>{support}</Lozenge> },
        {
          key: 'source',
          content: (
            <Inline space="space.050" shouldWrap>
              {issueKey ? (
                <Link href={`/browse/${encodeURIComponent(issueKey)}`}>{ref || 'attachment'}</Link>
              ) : (
                <Text>{ref}</Text>
              )}
              {loc ? <Code>{loc}</Code> : null}
            </Inline>
          ),
        },
        { key: 'claim', content: claim },
      ],
    };
  });

  return (
    <Stack space="space.200">
      <Box xcss={cardStyle}>
        <Stack space="space.100">
          <Heading as="h3" size="xsmall">
            Source-Linked Findings ({findings.length})
          </Heading>
          {findings.length === 0 ? (
            <Text color="color.text.subtle">No verified findings recorded for this task yet.</Text>
          ) : (
            <DynamicTable label="Source-linked diagnostic findings" head={findingsHead} rows={findingsRows} rowsPerPage={10} />
          )}
        </Stack>
      </Box>

      {accessIssues.length > 0 || unknowns.length > 0 ? (
        <Box xcss={cardStyle}>
          <Stack space="space.100">
            <Heading as="h3" size="xsmall">
              Unknowns & Input Gaps ({unknowns.length + accessIssues.length})
            </Heading>
            <List type="unordered">
              {accessIssues.map((a, idx) => (
                <ListItem key={`acc-${idx}`}>
                  <Text>
                    <Text as="strong">{String(a.Type || a.type || 'access_issue')}</Text> (<Code>{String(a.Source || a.source || '')}</Code> @{' '}
                    <Code>{String(a.Locator || a.locator || '')}</Code>): {String(a.Message || a.message || '')}
                  </Text>
                </ListItem>
              ))}
              {unknowns.map((u, idx) => (
                <ListItem key={`unk-${idx}`}>
                  <Text>{String(u)}</Text>
                </ListItem>
              ))}
            </List>
          </Stack>
        </Box>
      ) : null}
    </Stack>
  );
}

function RemediationTab({ data }) {
  const prop = data.proposal || {};
  const outcome = data.outcome;
  const preconds = prop.preconditions || [];

  const precondHead = {
    cells: [
      { key: 'id', content: 'ID' },
      { key: 'class', content: 'Class' },
      { key: 'status', content: 'Status' },
      { key: 'source', content: 'Evidence Source' },
    ],
  };

  const precondRows = preconds.map((p, idx) => ({
    key: `pre-${p.id || idx}`,
    cells: [
      { key: 'id', content: <Code>{String(p.id || '')}</Code> },
      { key: 'class', content: <Code>{String(p.class || '')}</Code> },
      { key: 'status', content: <Lozenge appearance={healthAppearance(p.status)}>{String(p.status || '')}</Lozenge> },
      {
        key: 'source',
        content: p.source ? (
          <Inline space="space.050" shouldWrap>
            <Code>{String(p.source)}</Code>
            {p.locator ? <Text>{`(${String(p.locator)})`}</Text> : null}
          </Inline>
        ) : (
          'None'
        ),
      },
    ],
  }));

  return (
    <Stack space="space.200">
      <Box xcss={cardStyle}>
        <Stack space="space.100">
          <Heading as="h3" size="xsmall">
            Remediation Gate (Read-Only)
          </Heading>
          <KeyValueRow label="Proposal Status">
            <Lozenge appearance={healthAppearance(prop.proposalStatus)}>{String(prop.proposalStatus || 'not_evaluated')}</Lozenge>
          </KeyValueRow>
          <KeyValueRow label="Environment">
            <Code>{String(prop.environment || 'simulated')}</Code>
          </KeyValueRow>
          <KeyValueRow label="Action">
            <Code>{String(prop.action || 'none')}</Code>
          </KeyValueRow>
          <KeyValueRow label="Proposal Hash">
            <Code>{String(prop.proposalHash || 'n/a')}</Code>
          </KeyValueRow>
        </Stack>
      </Box>

      {preconds.length > 0 ? (
        <Box xcss={cardStyle}>
          <Stack space="space.100">
            <Heading as="h3" size="xsmall">
              Prerequisites
            </Heading>
            <DynamicTable label="Remediation prerequisites" head={precondHead} rows={precondRows} />
          </Stack>
        </Box>
      ) : null}

      {outcome ? (
        <Box xcss={cardStyle}>
          <Stack space="space.100">
            <Heading as="h3" size="xsmall">
              Simulated Execution Outcome
            </Heading>
            <KeyValueRow label="Before">
              <Text>
                <Code>{String(outcome.before?.activeDeployment || '')}</Code> ({String(outcome.before?.status || '')})
              </Text>
            </KeyValueRow>
            <KeyValueRow label="After">
              <Text>
                <Code>{String(outcome.after?.activeDeployment || '')}</Code> ({String(outcome.after?.status || '')})
              </Text>
            </KeyValueRow>
            <KeyValueRow label="Approved By">
              <Text>
                <Code>{String(outcome.approvedBy || '')}</Code> (<Code>{String(outcome.approvalCode || '')}</Code>)
              </Text>
            </KeyValueRow>
            {(outcome.verificationResults || []).length > 0 ? (
              <List type="unordered">
                {(outcome.verificationResults || []).map((v, idx) => (
                  <ListItem key={`ver-${idx}`}>
                    <Text>{String(v)}</Text>
                  </ListItem>
                ))}
              </List>
            ) : null}
          </Stack>
        </Box>
      ) : null}
    </Stack>
  );
}

function AuditTab({ data }) {
  const audit = data.audit || [];
  if (audit.length === 0) {
    return (
      <Box xcss={cardStyle}>
        <Stack space="space.100">
          <Heading as="h3" size="xsmall">
            Audit Timeline
          </Heading>
          <Text color="color.text.subtle">No immutable audit records logged for this task yet.</Text>
        </Stack>
      </Box>
    );
  }

  const auditHead = {
    cells: [
      { key: 'stage', content: 'Stage' },
      { key: 'actor', content: 'Actor' },
      { key: 'ts', content: 'Timestamp' },
    ],
  };

  const auditRows = audit.map((a, idx) => ({
    key: `audit-${a.id || idx}`,
    cells: [
      { key: 'stage', content: <Code>{String(a.eventType || '')}</Code> },
      { key: 'actor', content: <Code>{String(a.actorId || '')}</Code> },
      { key: 'ts', content: <Code>{String(a.createdAt || '')}</Code> },
    ],
  }));

  return (
    <Box xcss={cardStyle}>
      <Stack space="space.100">
        <Heading as="h3" size="xsmall">
          Append-Only Audit Timeline ({audit.length})
        </Heading>
        <DynamicTable label="Append-only audit timeline" head={auditHead} rows={auditRows} rowsPerPage={10} />
      </Stack>
    </Box>
  );
}

const IssuePanelApp = () => {
  const context = useProductContext();
  const issueKey = context?.extension?.issue?.key || '';
  const [panelData, setPanelData] = useState(null);
  const [loading, setLoading] = useState(true);
  const [lastSuccessTime, setLastSuccessTime] = useState('');
  const pollTimerRef = useRef(null);
  const mountedRef = useRef(true);

  const fetchPanelState = useCallback(async () => {
    if (!context) {
      return;
    }
    setLoading(true);
    let nextData;
    try {
      const resp = await invokeRemote({
        path: `/api/panel?issueKey=${encodeURIComponent(issueKey)}`,
        method: 'GET',
      });
      const body = typeof resp?.body === 'string' ? JSON.parse(resp.body) : resp?.body;
      if (!resp || resp.status >= 400 || !body?.state) {
        throw new Error(`HTTP ${resp?.status || 'unknown'}`);
      }
      if (mountedRef.current) {
        setLastSuccessTime(new Date().toLocaleTimeString());
      }
      nextData = body;
    } catch (err) {
      nextData = {
        state: 'agent_offline',
        issueKey,
        errorMessage: err?.message || 'Remote backend did not respond.',
      };
    }

    if (!mountedRef.current) {
      return;
    }
    setPanelData(nextData);
    setLoading(false);

    if (pollTimerRef.current) {
      clearTimeout(pollTimerRef.current);
      pollTimerRef.current = null;
    }
    if (nextData?.state === 'running') {
      pollTimerRef.current = setTimeout(fetchPanelState, POLL_INTERVAL_MS);
    }
  }, [context, issueKey]);

  useEffect(() => {
    mountedRef.current = true;
    if (context) {
      fetchPanelState();
    }
    return () => {
      mountedRef.current = false;
      if (pollTimerRef.current) {
        clearTimeout(pollTimerRef.current);
        pollTimerRef.current = null;
      }
    };
  }, [context, fetchPanelState]);

  if (!context || (!panelData && loading)) {
    return (
      <Box padding="space.200">
        <Inline space="space.150" alignBlock="center">
          <Spinner size="medium" label="Loading Quorum investigation panel" />
          <Text>Loading Quorum investigation state...</Text>
        </Inline>
      </Box>
    );
  }

  const data = panelData || { state: 'ready', issueKey };
  const stateInfo = STATE_META[data.state] || { label: String(data.state || 'Unknown'), appearance: 'default' };
  const hasDetails = !['not_configured', 'agent_offline', 'empty', 'ready'].includes(data.state);
  const metaParts = [data.issueKey, data.service ? `${data.service}${data.deployment ? ` (${data.deployment})` : ''}` : '']
    .filter(Boolean)
    .join(' • ');

  return (
    <Box padding="space.100">
      <Stack space="space.150">
        <Inline spread="space-between" alignBlock="center" shouldWrap>
          <Stack space="space.025">
            <Heading as="h2" size="small">
              Quorum Investigation
            </Heading>
            {metaParts ? (
              <Text size="small" color="color.text.subtle">
                {metaParts}
              </Text>
            ) : null}
          </Stack>

          <Inline space="space.100" alignBlock="center">
            {loading && panelData ? <Spinner size="small" label="Refreshing investigation status" /> : null}
            <Lozenge appearance={stateInfo.appearance}>{stateInfo.label}</Lozenge>
            <Button appearance="subtle" iconBefore="refresh" onClick={fetchPanelState} isDisabled={loading}>
              {loading ? 'Refreshing...' : 'Refresh'}
            </Button>
          </Inline>
        </Inline>

        <StateBanner data={data} lastSuccessTime={lastSuccessTime} />

        {hasDetails ? (
          <Tabs id="quorum-panel-tabs">
            <TabList>
              <Tab>Diagnosis</Tab>
              <Tab>{`Evidence (${(data.findings || []).length})`}</Tab>
              <Tab>Remediation</Tab>
              <Tab>{`Audit (${(data.audit || []).length})`}</Tab>
            </TabList>
            <TabPanel>
              <Box paddingBlockStart="space.150">
                <DiagnosisTab data={data} />
              </Box>
            </TabPanel>
            <TabPanel>
              <Box paddingBlockStart="space.150">
                <EvidenceTab data={data} />
              </Box>
            </TabPanel>
            <TabPanel>
              <Box paddingBlockStart="space.150">
                <RemediationTab data={data} />
              </Box>
            </TabPanel>
            <TabPanel>
              <Box paddingBlockStart="space.150">
                <AuditTab data={data} />
              </Box>
            </TabPanel>
          </Tabs>
        ) : null}

        <Text size="small" color="color.text.subtle">
          {data.privacyNotice || 'Quorum reads Jira with your own permissions and runs simulated remediation only.'}
        </Text>
      </Stack>
    </Box>
  );
};

ForgeReconciler.render(
  <React.StrictMode>
    <IssuePanelApp />
  </React.StrictMode>,
);
