/**
 * Quorum Jira Admin & Connection Status Page — Native Forge UI Kit (`render: native`).
 *
 * Replaces the legacy Custom UI admin page so Jira admins render Quorum natively without
 * requiring DNS resolution of `*.cdn.prod.atlassian-dev.net` iframes. Also performs a live
 * `invokeRemote` check against `/api/panel` so connection & site provisioning status are real.
 */
import React, { useCallback, useEffect, useState } from 'react';
import ForgeReconciler, {
  Box,
  Button,
  Code,
  Heading,
  Inline,
  List,
  ListItem,
  Lozenge,
  SectionMessage,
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

const AdminApp = () => {
  const context = useProductContext();
  const [connState, setConnState] = useState({ status: 'checking', message: '' });

  const checkBackend = useCallback(async () => {
    setConnState({ status: 'checking', message: '' });
    try {
      const resp = await invokeRemote({
        path: '/api/panel',
        method: 'GET',
      });
      const body = typeof resp?.body === 'string' ? JSON.parse(resp.body) : resp?.body;
      if (!resp || resp.status >= 400 || !body?.state) {
        throw new Error(`HTTP ${resp?.status || 'unknown'}`);
      }
      if (body.state === 'not_configured') {
        setConnState({
          status: 'warn',
          message: 'Remote reached, but site installation record is inactive or pending.',
        });
        return;
      }
      setConnState({ status: 'connected', message: `Panel API responded (${body.state})` });
    } catch (err) {
      setConnState({
        status: 'offline',
        message: err?.message || 'Could not reach Quorum remote backend.',
      });
    }
  }, []);

  useEffect(() => {
    if (context) {
      checkBackend();
    }
  }, [context, checkBackend]);

  const badge =
    connState.status === 'connected'
      ? { appearance: 'success', label: 'A2A 1.0 Connected' }
      : connState.status === 'warn'
        ? { appearance: 'moved', label: 'Setup Pending' }
        : connState.status === 'offline'
          ? { appearance: 'removed', label: 'Backend Unreachable' }
          : { appearance: 'inprogress', label: 'Checking...' };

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
                  Verify Connection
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
                <Text>{connState.message}</Text>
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
              <InfoRow label="Site URL">
                <Code>{context?.siteUrl || 'Loading...'}</Code>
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
          <Stack space="space.100">
            <Heading as="h2" size="small">
              Quick Verification
            </Heading>
            <List type="unordered">
              <ListItem>
                <Text>
                  Open <Text as="strong">Ask Rovo</Text> in Jira or open an incident issue with <Code>metrics.csv</Code>,{' '}
                  <Code>logs.jsonl</Code>, <Code>runbook.md</Code>, and <Code>checks.json</Code> attached.
                </Text>
              </ListItem>
              <ListItem>
                <Text>
                  Ask <Code>@Quorum please investigate &lt;ISSUE-KEY&gt;</Code> to stream live deterministic findings.
                </Text>
              </ListItem>
              <ListItem>
                <Text>No manual tenant mapping is required — site installation is auto-provisioned on install.</Text>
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
