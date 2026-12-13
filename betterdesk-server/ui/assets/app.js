(() => {
  const message = document.getElementById('status-message');
  const indicator = document.getElementById('status-indicator');
  const engine = document.getElementById('engine');
  const devices = document.getElementById('devices');
  const controlPlane = document.getElementById('control-plane');
  const catalogHint = document.getElementById('catalog-hint');

  function setState(kind, text) {
    indicator.className = `indicator ${kind}`;
    message.textContent = text;
  }

  async function loadJSON(path) {
    const response = await fetch(path, {
      headers: { Accept: 'application/json' },
      credentials: 'same-origin',
    });
    const text = await response.text();
    let body = null;
    try {
      body = text ? JSON.parse(text) : null;
    } catch (_) {
      body = null;
    }
    return { response, body };
  }

  async function loadDatabaseStatus() {
    try {
      const { response, body } = await loadJSON('/api/system/database-status');
      if (response.status === 401 || response.status === 403) {
        setState('warn', 'Sign-in required for database status (server.config).');
        return;
      }
      if (!response.ok) {
        setState('error', (body && body.error) || `Database status failed (${response.status}).`);
        return;
      }

      const active = Number(body.activeDevices || 0);
      const limit = Number(body.limit || 0);
      engine.textContent = body.engine || '—';
      devices.textContent = limit > 0 ? `${active} / ${limit}` : String(active);

      if (body.migrationRequired) {
        setState('warn', 'SQLite device limit reached. Migrate to PostgreSQL from the admin console.');
        return;
      }
      setState('ok', 'Database status loaded from Panel API v1.');
    } catch (error) {
      setState('error', error && error.message ? error.message : 'Unable to reach the API.');
    }
  }

  async function loadControlPlane() {
    if (!controlPlane) return;
    try {
      const { response, body } = await loadJSON('/api/system/control-plane/status');
      if (!response.ok || !body) {
        controlPlane.textContent = 'Control plane status unavailable without auth.';
        return;
      }
      controlPlane.textContent = `updater=${body.updater || '?'} · backup=${body.backup || '?'} · migrate=${body.migrate || '?'} · consoleUI=${body.consoleUI || '?'}`;
    } catch (_) {
      controlPlane.textContent = 'Control plane status unavailable.';
    }
  }

  async function loadCatalog() {
    if (!catalogHint) return;
    try {
      const { response, body } = await loadJSON('/api/panel/catalog');
      if (!response.ok || !body) {
        catalogHint.textContent = 'Panel catalog requires authentication.';
        return;
      }
      const sections = (body.sections || body.panel_sections || []).length;
      const perms = (body.permissions || []).length;
      catalogHint.textContent = `Catalog OK — ${sections} sections, ${perms} permissions.`;
    } catch (_) {
      catalogHint.textContent = 'Panel catalog unavailable.';
    }
  }

  loadDatabaseStatus();
  loadControlPlane();
  loadCatalog();
})();
