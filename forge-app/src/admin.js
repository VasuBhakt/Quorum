import { view } from '@forge/bridge';

async function init() {
  try {
    const ctx = await view.getContext();
    const siteEl = document.getElementById('site-id');
    const envEl = document.getElementById('env-type');
    if (siteEl && ctx?.cloudId) {
      siteEl.textContent = ctx.cloudId;
    }
    if (envEl && ctx?.environmentType) {
      envEl.textContent = ctx.environmentType;
    }
  } catch (_err) {
    // Fallback when previewed outside Jira iframe
  }
}

init();
