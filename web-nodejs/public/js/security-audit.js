/* Security Audit Dashboard — Phase 8 */
(function () {
  'use strict';
  const _ = window._ || (k => k);

  let activeTab = 'overview';
  let eventsPage = 0;
  let overviewChecks = [];
  const PAGE_SIZE = 25;

  /* ── Tab switching ── */
  function showTabPanels(tab) {
    document.querySelectorAll('.secaudit-panel').forEach(p => {
      const match = p.id === 'panel-' + tab;
      p.hidden = !match;
    });
  }

  function scrollToAuditLog() {
    const panel = document.getElementById('panel-events');
    if (!panel || panel.hidden) return;
    requestAnimationFrame(() => {
      panel.scrollIntoView({ behavior: 'smooth', block: 'start' });
      if (typeof panel.focus === 'function') panel.focus({ preventScroll: true });
    });
  }

  function switchTab(tab, options) {
    activeTab = tab;
    document.querySelectorAll('#secaudit-tabs .ui-tab').forEach(t => {
      const active = t.dataset.tab === tab;
      t.classList.toggle('is-active', active);
      t.setAttribute('aria-selected', active ? 'true' : 'false');
    });
    showTabPanels(tab);
    const hash = tab === 'events' && (options && options.scroll || window.location.hash === '#audit-log') ? '#audit-log' : '';
    history.replaceState(null, '', '?tab=' + tab + hash);
    if (tab === 'overview') loadOverview();
    else if (tab === 'events') loadEvents().then(() => {
      if (hash) scrollToAuditLog();
    });
    else if (tab === 'sessions') loadSessions();
  }

  /* ── Overview ── */
  async function loadOverview() {
    try {
      const res = await fetch('/api/panel/security-audit/overview');
      const json = await res.json();
      const d = json.data || json;

      const score = typeof d.score === 'number' ? d.score : 0;
      const scoreEl = document.getElementById('score-value');
      if (scoreEl) {
        scoreEl.textContent = score;
        scoreEl.classList.toggle('is-ok', score >= 80);
        scoreEl.classList.toggle('is-warn', score >= 50 && score < 80);
        scoreEl.classList.toggle('is-bad', score < 50);
      }

      // Stats
      const stats = d.stats || {};
      setText('stat-failed-logins', stats.failed_logins ?? '—');
      setText('stat-bans', stats.bans ?? stats.active_bans ?? '—');
      setText('stat-api-keys', stats.api_keys ?? '—');
      setText('stat-old-keys', stats.old_keys ?? '—');

      // Checks — clickable boxes open measured result + remediation
      const checksGrid = document.getElementById('checks-grid');
      const checks = d.checks || [];
      overviewChecks = checks;
      checksGrid.innerHTML = checks.map((c, index) => {
        const passed = c.pass ?? c.passed;
        const cls = passed ? 'pass' : (c.warn ? 'warn' : 'fail');
        const badge = passed ? _('security_audit.pass') : (c.warn ? _('security_audit.warning') : _('security_audit.fail'));
        const name = checkLabel(c);
        return `<button type="button" class="secaudit-check" data-check-index="${index}" data-bd-call="SecurityAudit.openCheckDetail" data-bd-args="[${index}]" aria-label="${esc(name)}">
          <span class="secaudit-check-name">${esc(name)}</span>
          <span class="badge badge-${passed ? 'success' : (c.warn ? 'warning' : 'danger')}">${badge}</span>
        </button>`;
      }).join('');

      // TLS
      const tls = d.tls || {};
      const tlsGrid = document.getElementById('tls-grid');
      const tlsItems = [
        { label: _('security_audit.tls_signal'), value: tls.signal },
        { label: _('security_audit.tls_relay'), value: tls.relay },
        { label: _('security_audit.tls_api'), value: tls.api },
        { label: _('security_audit.tls_wss'), value: tls.wss }
      ];
      tlsGrid.innerHTML = tlsItems.map(t => {
        const known = typeof t.value === 'boolean';
        const en = t.value === true;
        return `<div class="secaudit-tls-card">
          <div class="tls-label">${esc(t.label)}</div>
          <div class="tls-value ${!known ? '' : en ? 'enabled' : 'disabled'}">${
            !known ? '—' : en ? _('security_audit.enabled') : _('security_audit.disabled')
          }</div>
        </div>`;
      }).join('');
    } catch (e) {
      console.error('SecurityAudit overview error:', e);
    }
  }

  /* ── Audit Events ── */
  async function loadEvents() {
    try {
      const filter = document.getElementById('event-filter')?.value || '';
      const params = new URLSearchParams({ limit: PAGE_SIZE, offset: eventsPage * PAGE_SIZE });
      if (filter) params.set('action', filter);
      const res = await fetch('/api/panel/security-audit/events?' + params);
      const json = await res.json();
      const d = json.data || json;
      const events = d.events || d.items || [];
      const total = d.total || events.length;

      const tbody = document.getElementById('events-tbody');
      if (!events.length) {
        tbody.innerHTML = `<tr><td colspan="6" class="secaudit-empty"><span class="material-icons">history</span>${_('security_audit.no_events')}</td></tr>`;
      } else {
        tbody.innerHTML = events.map(ev => {
          const cls = actionClass(ev.action);
          return `<tr>
            <td>${formatTime(ev.timestamp || ev.created_at)}</td>
            <td><span class="secaudit-action-badge ${cls}">${esc(Utils.formatAuditAction ? Utils.formatAuditAction(ev.action) : ev.action)}</span></td>
            <td>${esc(ev.actor || ev.user || '—')}</td>
            <td>${esc(ev.target || ev.resource || '—')}</td>
            <td>${esc(ev.ip || '—')}</td>
            <td>${esc(formatDetails(ev.action, ev.details || ev.detail, ev.ip))}</td>
          </tr>`;
        }).join('');
      }

      // Pagination
      const totalPages = Math.ceil(total / PAGE_SIZE);
      const pag = document.getElementById('events-pagination');
      if (totalPages <= 1) { pag.innerHTML = ''; return; }
      let html = '';
      for (let i = 0; i < totalPages && i < 10; i++) {
        html += `<button type="button" class="btn btn-secondary btn-sm${i === eventsPage ? ' is-active' : ''}" data-bd-call="SecurityAudit.goPage" data-bd-args='[${i}]'>${i + 1}</button>`;
      }
      pag.innerHTML = html;
    } catch (e) {
      console.error('SecurityAudit events error:', e);
    }
  }

  function filterEvents() { eventsPage = 0; loadEvents(); }
  function goPage(p) { eventsPage = p; loadEvents(); }

  /* ── Panel sessions ── */
  async function loadSessions() {
    try {
      const res = await fetch('/api/auth/sessions', { credentials: 'same-origin' });
      const json = await res.json();
      if (!res.ok) throw new Error(json.error || 'Failed to load sessions');
      const d = json.data || json;
      const sessions = d.sessions || [];
      const policy = d.policy || {};
      const summary = document.getElementById('session-policy-summary');
      if (summary) {
        const idleMin = Math.round((policy.idleTimeoutMs || 0) / 60000);
        const maxH = Math.round((policy.maxAgeMs || 0) / 3600000);
        summary.textContent = _('security_audit.sessions_policy')
          .replace('{{idle}}', String(idleMin))
          .replace('{{max}}', String(maxH));
      }
      const tbody = document.getElementById('sessions-tbody');
      if (!sessions.length) {
        tbody.innerHTML = `<tr><td colspan="7" class="secaudit-empty"><span class="material-icons">devices</span>${_('security_audit.no_sessions')}</td></tr>`;
        return;
      }
      tbody.innerHTML = sessions.map(s => {
        const status = s.current
          ? _('security_audit.session_current')
          : (s.active ? _('security_audit.session_active') : _('security_audit.session_ended'));
        let reason = '—';
        if (s.endReason) {
          const key = 'security_audit.reason_' + s.endReason;
          const translated = _(key);
          reason = (translated && translated !== key) ? translated : s.endReason;
        }
        return `<tr>
          <td>${esc(status)}</td>
          <td>${esc(s.ipAddress || '—')}</td>
          <td>${formatTime(s.createdAt)}</td>
          <td>${formatTime(s.lastActivityAt)}</td>
          <td>${formatTime(s.endedAt)}</td>
          <td>${esc(reason)}</td>
          <td title="${esc(s.userAgent || '')}">${esc(shortUa(s.userAgent))}</td>
        </tr>`;
      }).join('');
    } catch (e) {
      console.error('SecurityAudit sessions error:', e);
    }
  }

  function shortUa(ua) {
    if (!ua) return '—';
    return ua.length > 64 ? ua.slice(0, 61) + '…' : ua;
  }

  /* ── Check detail modal ── */
  function checkLabel(check) {
    const id = check?.id || '';
    const key = `security_audit.check_${id}_name`;
    const translated = _(key);
    if (translated && translated !== key) return translated;
    return check?.name || id || _('security_audit.check_detail_title');
  }

  function checkResultText(check) {
    const id = check?.id || '';
    const passed = !!(check?.pass ?? check?.passed);
    const measured = check?.measured || {};
    const key = `security_audit.check_${id}_result_${passed ? 'ok' : 'fail'}`;
    const translated = _(key, measured);
    if (translated && translated !== key) return translated;
    return passed
      ? _('security_audit.check_detail_ok_note')
      : _('security_audit.check_detail_result');
  }

  function checkFixText(check) {
    const id = check?.id || '';
    const passed = !!(check?.pass ?? check?.passed);
    if (passed) return _('security_audit.check_detail_ok_note');
    const key = `security_audit.check_${id}_fix`;
    const translated = _(key, check?.measured || {});
    if (translated && translated !== key) return translated;
    return _('security_audit.check_detail_fix');
  }

  function openCheckDetail(index) {
    const check = overviewChecks[Number(index)];
    if (!check) return;
    const passed = !!(check.pass ?? check.passed);
    const warn = !!check.warn && !passed;
    const cls = passed ? 'pass' : (warn ? 'warn' : 'fail');
    const status = passed
      ? _('security_audit.pass')
      : (warn ? _('security_audit.warning') : _('security_audit.fail'));
    const name = checkLabel(check);
    const result = checkResultText(check);
    const fix = checkFixText(check);

    const content = `
      <div class="secaudit-check-detail">
        <div class="secaudit-check-detail-row">
          <span class="secaudit-check-detail-label">${esc(_('security_audit.check_detail_status'))}</span>
          <span class="secaudit-check-badge ${cls}">${esc(status)}</span>
        </div>
        <div class="secaudit-check-detail-block">
          <div class="secaudit-check-detail-label">${esc(_('security_audit.check_detail_result'))}</div>
          <p class="secaudit-check-detail-text">${esc(result)}</p>
        </div>
        <div class="secaudit-check-detail-block">
          <div class="secaudit-check-detail-label">${esc(_('security_audit.check_detail_fix'))}</div>
          <p class="secaudit-check-detail-text">${esc(fix)}</p>
        </div>
      </div>`;

    if (window.Modal && typeof Modal.show === 'function') {
      Modal.show({
        title: name,
        content,
        size: 'medium',
        buttons: [{
          label: _('security_audit.check_detail_close') || _('common.close'),
          class: 'btn-primary',
          icon: 'check',
          onClick: () => Modal.close()
        }]
      });
      return;
    }
    if (window.Modal && typeof Modal.alert === 'function') {
      Modal.alert({ title: name, message: `${status}\n${result}\n\n${fix}` });
    }
  }

  /* ── Helpers ── */
  function setText(id, val) { const el = document.getElementById(id); if (el) el.textContent = val; }
  function esc(s) { if (!s) return ''; const d = document.createElement('div'); d.textContent = s; return d.innerHTML; }
  function formatTime(t) {
    if (!t) return '—';
    try { return new Date(t).toLocaleString(); } catch { return t; }
  }
  function formatDetails(action, details, ip) {
    if (window.Utils && typeof window.Utils.formatAuditDetails === 'function') {
      const formatted = window.Utils.formatAuditDetails(action, details, { ip: ip || '' });
      if (formatted) return formatted;
    }
    if (!details) return ip || '—';
    if (typeof details !== 'object') return details;
    return Object.entries(details).map(([key, value]) => `${key}=${value}`).join(', ');
  }
  function actionClass(a) {
    if (!a) return 'info';
    if (/fail|ban|block|denied|revoke/i.test(a)) return 'danger';
    if (/success|login_success|created/i.test(a)) return 'success';
    if (/warn|degrade|timeout/i.test(a)) return 'warn';
    return 'info';
  }

  /* ── Init ── */
  function init() {
    const params = new URLSearchParams(window.location.search);
    const tab = params.get('tab');
    if (tab && ['overview', 'events', 'sessions'].includes(tab)) {
      activeTab = tab;
    }
    document.querySelectorAll('#secaudit-tabs .ui-tab').forEach(t => {
      const active = t.dataset.tab === activeTab;
      t.classList.toggle('is-active', active);
      t.setAttribute('aria-selected', active ? 'true' : 'false');
    });
    showTabPanels(activeTab);

    if (activeTab === 'overview') loadOverview();
    else if (activeTab === 'events') loadEvents().then(() => {
      if (window.location.hash === '#audit-log') scrollToAuditLog();
    });
    else if (activeTab === 'sessions') loadSessions();
  }

  window.SecurityAudit = { init, switchTab, loadEvents, filterEvents, goPage, loadSessions, openCheckDetail };
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init);
  else init();
})();
