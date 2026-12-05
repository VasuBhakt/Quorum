/**
 * Quorum Jira Admin & Connection Status Page — Native Forge UI Kit (`render: native`).
 *
 * Provides live connection verification (`GET /api/panel`), site provisioning status,
 * and one-click Sample Incident generation & idempotent reset (`P4-03`, `GET /api/sample`,
 * `POST /api/sample/load`, `POST /api/sample/reset`) using user-scoped `x-forge-oauth-user`.
 */
import React, { useCallback, useEffect, useState } from 'react';
import ForgeReconciler, {
  Box,
  Button,
  Code,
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
  const [sampleBusy, setSampleBusy] = useState(false);
  const [selectedProjectKey, setSelectedProjectKey] = useState('');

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
    async (endpointPath) => {
      setSampleBusy(true);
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
        setSampleBusy(false);
      }
    },
    [selectedProjectKey],
  );

  const badge =
    connState.status === 'connected'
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

  return (
    <Box padding="space.200">
      <Stack space="space.200">
        <Box xcss={cardStyle}>
          <Stack space="space.150">
            <Inline spread="space-between" alignBlock="center" shouldWrap>
              <Heading as="h1" size="medium">
                Quorum Incident Investigation Agent
              </Heading>
              <Inline space="space.100" alignBlock="center">
                <Lozenge appearance={badge.appearance}>{badge.label}</Lozenge>
                <Button appearance="subtle" onClick={checkBackend} isDisabled={connState.status === 'checking'}>
                  Test Connection
                </Button>
              </Inline>
            </Inline>

            <Text color="color.text.subtle">
              Deterministic incident investigation &amp; consensus verification for Jira via Rovo Agent Connector.
            </Text>

            {connState.status === 'checking' ? (
              <Inline space="space.100" alignBlock="center">
                <Spinner size="small" label="Checking backend health" />
                <Text size="small">Verifying FIT &amp; remote backend reachability...</Text>
              </Inline>
            ) : connState.status === 'offline' ? (
              <SectionMessage appearance="error" title="Remote connectivity issue">
                <Text>
                  {connState.message}
                  {connState.lastSuccess ? ` (Last successful check: ${connState.lastSuccess})` : ''}
                </Text>
              </SectionMessage>
            ) : connState.status === 'warn' ? (
              <SectionMessage appearance="warning" title="Site provisioning notice">
                <Text>{connState.message}</Text>
              </SectionMessage>
            ) : null}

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
              <InfoRow label="Last Verified">
                <Code>{connState.lastSuccess || 'Pending'}</Code>
              </InfoRow>
              <InfoRow label="Auth & Identity">
                <Text>
                  Forge Invocation Token (JWKS) + User-scoped <Code>x-forge-oauth-user</Code>
                </Text>
              </InfoRow>
              <InfoRow label="Remediation Mode">
                <Text>Simulated only — requires explicit typed approval in Rovo Chat</Text>
              </InfoRow>
            </Stack>
          </Stack>
        </Box>

        <Box xcss={cardStyle}>
          <Stack space="space.150">
            <Inline spread="space-between" alignBlock="center" shouldWrap>
              <Heading as="h2" size="small">
                Sample Incident Generator &amp; Reset (Simulated)
              </Heading>
              <Lozenge appearance={sampleLoaded ? 'success' : 'default'}>
                {sampleLoaded ? `${sampleState.issueKey} Ready` : 'No Sample Loaded'}
              </Lozenge>
            </Inline>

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
                onClick={() => runSampleAction('/api/sample/load')}
                isDisabled={sampleBusy || connState.status !== 'connected'}
              >
                {sampleBusy ? 'Working...' : 'Load Sample Incident'}
              </Button>
              <Button
                appearance="default"
                onClick={() => runSampleAction('/api/sample/reset')}
                isDisabled={sampleBusy || connState.status !== 'connected'}
              >
                Reset Sample
              </Button>
              {sampleBusy ? <Spinner size="small" label="Updating Jira sample incident" /> : null}
            </Inline>
          </Stack>
        </Box>

        <Box xcss={cardStyle}>
          <Stack space="space.100">
            <Heading as="h2" size="small">
              Quick Verification
            </Heading>
            <List type="unordered">
              <ListItem>
                <Text>
                  Click <Text as="strong">Load Sample Incident</Text> above to create a ready-to-run Jira incident with
                  all four sample attachments.
                </Text>
              </ListItem>
              <ListItem>
                <Text>
                  Open the generated issue and ask <Code>@Quorum please investigate &lt;ISSUE-KEY&gt;</Code> in Rovo
                  Chat, then watch the <Text as="strong">Quorum</Text> issue panel.
                </Text>
              </ListItem>
              <ListItem>
                <Text>
                  Click <Text as="strong">Reset Sample</Text> any time to idempotently restore the sample issue,
                  attachments, and simulated deployment state.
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
