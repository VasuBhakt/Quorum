/**
 * Quorum Jira Setup Wizard & Admin Page — Native Forge UI Kit (`render: native`).
 *
 * Implements the 4-step guided onboarding flow (P4-04, docs/05 Section 2):
 *   Step 1: Verify auto-provisioned site installation & remote connection (GET /api/panel)
 *   Step 2: Load or idempotently reset the simulated sample Jira incident (P4-03)
 *   Step 3: Investigate the generated issue in Rovo Chat and inspect the read-only panel
 *   Step 4: Execute single-use typed approval in Rovo Chat and reset cleanly
 */
import React, { useCallback, useEffect, useState } from 'react';
import ForgeReconciler, {
  Box,
  Button,
  Code,
  CodeBlock,
  Heading,
  Inline,
  Label,
  Link,
  List,
  ListItem,
  Lozenge,
  SectionMessage,
  Select,
  Spinner,
  Stack,
  Text,
  useProductContext,
  xcss,
} from '@forge/react';
import { invokeRemote } from '@forge/bridge';

const cardStyle = xcss({
  backgroundColor: 'elevation.surface.raised',
  borderColor: 'color.border',
  borderWidth: 'border.width',
  borderStyle: 'solid',
  borderRadius: 'radius.medium',
  padding: 'space.250',
});

const stepBoxStyle = xcss({
  backgroundColor: 'elevation.surface',
  borderColor: 'color.border',
  borderWidth: 'border.width',
  borderStyle: 'solid',
  borderRadius: 'radius.medium',
  padding: 'space.200',
});

function InfoRow({ label, children }) {
  return (
    <Inline space="space.150" alignBlock="center" shouldWrap>
      <Text weight="semibold" color="color.text.subtle">
        {label}:
      </Text>
      {children}
    </Inline>
  );
}

function StepHeader({ number, title, statusLabel, statusAppearance }) {
  return (
    <Inline spread="space-between" alignBlock="center" shouldWrap>
      <Heading as="h3" size="xsmall">
        {`Step ${number}: ${title}`}
      </Heading>
      <Lozenge appearance={statusAppearance}>{statusLabel}</Lozenge>
    </Inline>
  );
}

function parseRemoteBody(resp) {
  if (!resp) return null;
  if (typeof resp.body === 'string') {
    try {
      return JSON.parse(resp.body);
    } catch (_err) {
      return { message: resp.body };
    }
  }
  return resp.body || null;
}

const AdminApp = () => {
  const context = useProductContext();
  const [connState, setConnState] = useState({ status: 'checking', message: '', lastSuccess: '' });
  const [sampleState, setSampleState] = useState(null);
  const [sampleError, setSampleError] = useState('');
  const [sampleNotice, setSampleNotice] = useState('');
  const [sampleAction, setSampleAction] = useState('');
  const [selectedProjectKey, setSelectedProjectKey] = useState('');
  const sampleBusy = sampleAction !== '';

  const fetchSampleStatus = useCallback(async () => {
    try {
      const resp = await invokeRemote({
        path: '/api/sample',
        method: 'GET',
      });
      const body = parseRemoteBody(resp);
      if (!resp || resp.status >= 400) {
        throw new Error(body?.message || body?.error || `HTTP ${resp?.status || 'unknown'}`);
      }
      setSampleState(body);
      setSampleError('');
      setSelectedProjectKey((prev) => {
        if (prev) return prev;
        if (body?.projectKey) return body.projectKey;
        if (Array.isArray(body?.projects) && body.projects.length > 0) {
          return body.projects[0].key;
        }
        return '';
      });
    } catch (err) {
      setSampleError(err?.message || 'Could not load sample incident status.');
    }
  }, []);

  const checkBackend = useCallback(async () => {
    setConnState((prev) => ({ ...prev, status: 'checking', message: '' }));
    try {
      const resp = await invokeRemote({
        path: '/api/panel',
        method: 'GET',
      });
      const body = parseRemoteBody(resp);
      if (!resp || resp.status >= 400 || !body?.state) {
        throw new Error(`HTTP ${resp?.status || 'unknown'}`);
      }
      const checkedAt = new Date().toLocaleTimeString();
      if (body.state === 'not_configured') {
        setConnState({
          status: 'warn',
          message: 'Remote reached, but site installation record is inactive or pending.',
          lastSuccess: checkedAt,
        });
        return;
      }
      setConnState({
        status: 'connected',
        message: `Panel API responded (${body.state})`,
        lastSuccess: checkedAt,
      });
      await fetchSampleStatus();
    } catch (err) {
      setConnState((prev) => ({
        status: 'offline',
        message: err?.message || 'Could not reach Quorum remote backend.',
        lastSuccess: prev.lastSuccess,
      }));
    }
  }, [fetchSampleStatus]);

  useEffect(() => {
    if (context) {
      checkBackend();
    }
  }, [context, checkBackend]);

  const runSampleAction = useCallback(
    async (actionKind, endpointPath) => {
      setSampleAction(actionKind);
      setSampleError('');
      setSampleNotice('');
      try {
        const resp = await invokeRemote({
          path: endpointPath,
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ projectKey: selectedProjectKey }),
        });
        const body = parseRemoteBody(resp);
        if (!resp || resp.status >= 400) {
          throw new Error(body?.message || body?.error || `HTTP ${resp?.status || 'unknown'}`);
        }
        setSampleState(body);
        if (body?.projectKey) {
          setSelectedProjectKey(body.projectKey);
        }
        setSampleNotice(body?.message || 'Sample incident operation succeeded.');
      } catch (err) {
        setSampleError(err?.message || 'Sample incident action failed.');
      } finally {
        setSampleAction('');
      }
    },
    [selectedProjectKey],
  );

  const isConnected = connState.status === 'connected';
  const badge = isConnected
    ? { appearance: 'success', label: 'A2A 1.0 Connected' }
    : connState.status === 'warn'
      ? { appearance: 'moved', label: 'Setup Pending' }
      : connState.status === 'offline'
        ? { appearance: 'removed', label: 'Backend Unreachable' }
        : { appearance: 'inprogress', label: 'Checking...' };

  const projects = Array.isArray(sampleState?.projects) ? sampleState.projects : [];
  const projectOptions = projects.map((p) => ({
    label: `${p.key} — ${p.name}`,
    value: p.key,
  }));
  const selectedOption = projectOptions.find((o) => o.value === selectedProjectKey) || null;
  const sampleLoaded = Boolean(sampleState?.issueKey && sampleState?.status !== 'missing_in_jira');
  const activeIssueKey = sampleLoaded ? sampleState.issueKey : '<ISSUE-KEY>';

  return (
    <Box padding="space.200">
      <Stack space="space.200">
        <Box xcss={cardStyle}>
          <Stack space="space.150">
            <Inline spread="space-between" alignBlock="center" shouldWrap>
              <Heading as="h1" size="medium">
                Quorum Setup Wizard
              </Heading>
              <Inline space="space.100" alignBlock="center">
                <Lozenge appearance={badge.appearance}>{badge.label}</Lozenge>
                <Button
                  appearance="subtle"
                  iconBefore="refresh"
                  onClick={checkBackend}
                  isDisabled={connState.status === 'checking'}
                >
                  {connState.status === 'checking' ? 'Checking...' : 'Test Connection'}
                </Button>
              </Inline>
            </Inline>

            <Text color="color.text.subtle">
              Follow the four steps below to verify connectivity, generate a simulated incident in Jira, and run your
              first deterministic consensus investigation in under 10 minutes.
            </Text>

            <Stack space="space.075">
              <InfoRow label="Protocol">
                <Text>
                  Agent2Agent (A2A) <Code>1.0</Code> over JSON-RPC 2.0 + SSE streaming
                </Text>
              </InfoRow>
              <InfoRow label="Jira Cloud ID">
                <Code>{context?.cloudId || 'Loading...'}</Code>
              </InfoRow>
              <InfoRow label="Environment">
                <Code>{context?.environmentType || 'Loading...'}</Code>
              </InfoRow>
              <InfoRow label="Auth & Identity">
                <Text>
                  Forge Invocation Token (JWKS) + User-scoped <Code>x-forge-oauth-user</Code> (never{' '}
                  <Code>appSystemToken</Code>)
                </Text>
              </InfoRow>
              <InfoRow label="Remediation Mode">
                <Text>Simulated only — requires explicit typed approval in Rovo Chat</Text>
              </InfoRow>
            </Stack>
          </Stack>
        </Box>

        <Box xcss={stepBoxStyle}>
          <Stack space="space.125">
            <StepHeader
              number={1}
              title="Verify Site Provisioning & Remote Connection"
              statusLabel={isConnected ? 'Done' : connState.status === 'checking' ? 'Checking' : 'Action Needed'}
              statusAppearance={isConnected ? 'success' : connState.status === 'checking' ? 'inprogress' : 'removed'}
            />
            <Text color="color.text.subtle">
              Site installation is auto-provisioned from your verified Forge Invocation Token — no manual secret or
              Cloud ID setup is required.
            </Text>
            {connState.status === 'checking' ? (
              <Inline space="space.100" alignBlock="center">
                <Spinner size="small" label="Checking backend health" />
                <Text size="small">Verifying FIT &amp; remote backend reachability...</Text>
              </Inline>
            ) : connState.status === 'offline' ? (
              <SectionMessage appearance="error" title="Remote backend unreachable">
                <Stack space="space.075">
                  <Text>{connState.message}</Text>
                  <Text size="small">
                    Remedy: Confirm your Quorum backend <Code>/healthz</Code> endpoint is awake (free Render tiers sleep
                    after 15m idle) and click <Text as="strong">Test Connection</Text> again.
                  </Text>
                </Stack>
              </SectionMessage>
            ) : connState.status === 'warn' ? (
              <SectionMessage appearance="warning" title="Site provisioning pending">
                <Text>
                  {connState.message} Reinstall or upgrade the Forge app on this site, then click Test Connection.
                </Text>
              </SectionMessage>
            ) : (
              <Text size="small" color="color.text.subtle">
                Verified at <Code>{connState.lastSuccess || 'now'}</Code> — FIT verification and Jira{' '}
                <Code>/rest/api/3/myself</Code> succeeded.
              </Text>
            )}
          </Stack>
        </Box>

        <Box xcss={stepBoxStyle}>
          <Stack space="space.125">
            <StepHeader
              number={2}
              title="Load Sample Incident (Simulated)"
              statusLabel={sampleLoaded ? `Done (${sampleState.issueKey})` : 'Next'}
              statusAppearance={sampleLoaded ? 'success' : isConnected ? 'inprogress' : 'default'}
            />
            <Text color="color.text.subtle">
              Creates a real Jira issue using your own permissions with a <Code>Quorum context</Code> block and the four
              evidence files (<Code>metrics.csv</Code>, <Code>logs.jsonl</Code>, <Code>runbook.md</Code>,{' '}
              <Code>checks.json</Code>). Confluence is not required.
            </Text>

            {sampleError ? (
              <SectionMessage appearance="error" title="Sample operation failed">
                <Text>{sampleError}</Text>
              </SectionMessage>
            ) : null}

            {sampleNotice ? (
              <SectionMessage appearance="success" title="Sample environment updated">
                <Stack space="space.075">
                  <Text>{sampleNotice}</Text>
                  {sampleState?.issueUrl ? (
                    <Text>
                      Open sample issue: <Link href={sampleState.issueUrl}>{sampleState.issueKey}</Link>
                    </Text>
                  ) : null}
                </Stack>
              </SectionMessage>
            ) : null}

            {projectOptions.length > 0 ? (
              <Stack space="space.050">
                <Label labelFor="sample-project-select">Target Jira Project</Label>
                <Select
                  inputId="sample-project-select"
                  options={projectOptions}
                  value={selectedOption}
                  onChange={(opt) => setSelectedProjectKey(opt?.value || '')}
                  isDisabled={sampleBusy}
                  placeholder="Select a Jira project..."
                />
              </Stack>
            ) : null}

            {sampleState?.issueKey ? (
              <Stack space="space.075">
                <InfoRow label="Sample Issue">
                  {sampleState.issueUrl ? (
                    <Link href={sampleState.issueUrl}>{sampleState.issueKey}</Link>
                  ) : (
                    <Code>{sampleState.issueKey}</Code>
                  )}
                </InfoRow>
                <InfoRow label="Simulated Service">
                  <Code>{sampleState.service || 'checkout-api'}</Code>
                </InfoRow>
                <InfoRow label="Active Deployment">
                  <Code>{sampleState.activeDeployment || 'release-2.8.1'}</Code>
                </InfoRow>
                <InfoRow label="Environment State">
                  <Code>{sampleState.environmentState || 'degraded (simulated)'}</Code>
                </InfoRow>
                {Array.isArray(sampleState.attachments) && sampleState.attachments.length > 0 ? (
                  <InfoRow label="Attached Inputs">
                    <Inline space="space.050" shouldWrap>
                      {sampleState.attachments.map((fname) => (
                        <Code key={fname}>{fname}</Code>
                      ))}
                    </Inline>
                  </InfoRow>
                ) : null}
              </Stack>
            ) : null}

            <Inline space="space.100" alignBlock="center" shouldWrap>
              <Button
                appearance="primary"
                onClick={() => runSampleAction('load', '/api/sample/load')}
                isDisabled={sampleBusy || !isConnected}
              >
                {sampleAction === 'load' ? 'Loading Sample...' : 'Load Sample Incident'}
              </Button>
              <Button
                appearance="default"
                onClick={() => runSampleAction('reset', '/api/sample/reset')}
                isDisabled={sampleBusy || !isConnected}
              >
                {sampleAction === 'reset' ? 'Resetting Sample...' : 'Reset Sample'}
              </Button>
              {sampleBusy ? <Spinner size="small" label="Updating Jira sample incident" /> : null}
            </Inline>
          </Stack>
        </Box>

        <Box xcss={stepBoxStyle}>
          <Stack space="space.125">
            <StepHeader
              number={3}
              title="Run Deterministic Investigation in Rovo Chat"
              statusLabel={sampleLoaded ? 'Ready' : 'Waiting for Step 2'}
              statusAppearance={sampleLoaded ? 'inprogress' : 'default'}
            />
            <Text>
              {sampleLoaded && sampleState?.issueUrl ? (
                <>
                  Open <Link href={sampleState.issueUrl}>{sampleState.issueKey}</Link>, click{' '}
                  <Text as="strong">Ask Rovo</Text> (or <Text as="strong">Agents</Text>), select{' '}
                  <Text as="strong">Quorum</Text>, and send:
                </>
              ) : (
                <>Open your sample Jira issue, open Ask Rovo, select Quorum, and send:</>
              )}
            </Text>
            <CodeBlock
              text={`@Quorum please investigate ${activeIssueKey}`}
              language="text"
              showLineNumbers={false}
            />
            <Text size="small" color="color.text.subtle">
              Open the <Text as="strong">Quorum</Text> panel on the issue to inspect{' '}
              <Text as="strong">Diagnosis</Text>, source-linked <Text as="strong">Evidence</Text>,{' '}
              <Text as="strong">Unknowns &amp; Input Gaps</Text>, <Text as="strong">Remediation</Text> prerequisites,
              and the append-only <Text as="strong">Audit</Text> timeline.
            </Text>
          </Stack>
        </Box>

        <Box xcss={stepBoxStyle}>
          <Stack space="space.125">
            <StepHeader
              number={4}
              title="Approve Simulated Remediation & Reset"
              statusLabel="Typed Gate"
              statusAppearance="default"
            />
            <List type="unordered">
              <ListItem>
                <Text>
                  The Issue Panel is <Text as="strong">strictly read-only</Text> in v1. Copy the exact single-use command
                  displayed in the panel or Rovo Chat (for example,{' '}
                  <Code>APPROVE CONFIRM-XXXXXX ACK notify-db-owner-notice</Code>) and send it in the{' '}
                  <Text as="strong">same Rovo Chat thread</Text>. Plain-language replies like <Code>yes</Code> are
                  rejected.
                </Text>
              </ListItem>
              <ListItem>
                <Text>
                  After reviewing the simulated rollback (<Code>release-2.8.1</Code> → <Code>release-2.8.0</Code>) and
                  audit timeline, click <Text as="strong">Reset Sample</Text> in Step 2 to return the issue and panel to{' '}
                  <Code>Ready</Code>.
                </Text>
              </ListItem>
            </List>
          </Stack>
        </Box>

        <Box xcss={cardStyle}>
          <Stack space="space.100">
            <Heading as="h2" size="small">
              Troubleshooting Quick Reference
            </Heading>
            <List type="unordered">
              <ListItem>
                <Text>
                  <Text as="strong">Agent unreachable / cold start:</Text> Free hosting may sleep after 15 minutes idle.
                  Click <Text as="strong">Test Connection</Text> above to wake the server, or verify{' '}
                  <Code>/healthz</Code>.
                </Text>
              </ListItem>
              <ListItem>
                <Text>
                  <Text as="strong">Rovo or Quorum agent missing:</Text> Rovo Agent Connector requires a Jira Cloud site
                  with Rovo enabled and app scopes consented via <Code>forge install --upgrade</Code>.
                </Text>
              </ListItem>
              <ListItem>
                <Text>
                  <Text as="strong">Permission denied (HTTP 403):</Text> Quorum acts strictly with your own Jira
                  permissions (<Code>x-forge-oauth-user</Code>). Ensure you have Browse, Create Issue, and Create
                  Attachment permissions on the selected project.
                </Text>
              </ListItem>
              <ListItem>
                <Text>
                  <Text as="strong">Expired approval challenge:</Text> Challenges expire after 15 minutes or on server
                  restart. Send <Code>@Quorum please investigate {activeIssueKey}</Code> again to start a fresh task.
                </Text>
              </ListItem>
            </List>
          </Stack>
        </Box>
      </Stack>
    </Box>
  );
};

ForgeReconciler.render(
  <React.StrictMode>
    <AdminApp />
  </React.StrictMode>,
);
