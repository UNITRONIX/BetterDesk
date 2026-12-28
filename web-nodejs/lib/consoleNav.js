/**
 * BetterDesk Console — unified navigation model.
 *
 * One list feeds the desktop sidebar, breadcrumbs, mobile drawer, global search
 * and the Go console mirror (`nav.go`). Pages keep their existing routes and
 * RBAC/panel-access checks so grouping never widens access.
 *
 * `section` is the panel access key (routes + middleware/panelAccess.js).
 * `perm` is the legacy RBAC permission (middleware/auth.js).
 * `when` adds an extra check (role-based routes).
 * `core` marks the always-visible links; the rest live under the section's
 * "More" row. `sidebarHidden` keeps a hub tab reachable (search + tabs) without
 * a duplicate sidebar link.
 * `keywords` are extra search words (English plus legacy page names).
 */

'use strict';

const ADMIN_ROLES = new Set(['super_admin', 'admin', 'global_admin', 'server_admin']);
const always = () => true;
const adminRole = ({ role }) => ADMIN_ROLES.has(role);

const SECTIONS = [
    {
        id: 'operations',
        label: 'nav.section_operations',
        icon: 'devices',
        pages: [
            { page: 'dashboard', section: 'dashboard', href: '/', label: 'nav.dashboard', icon: 'dashboard', core: true, keywords: 'home dashboard start overview pulpit startowa' },
            { page: 'devices', section: 'devices', href: '/devices', label: 'nav.devices', icon: 'devices', core: true, keywords: 'computers peers machines connect list folders groups tags labels katalog foldery grupy tagi urzadzenia urządzenia' },
            { page: 'registrations', section: 'registrations', href: '/registrations', label: 'nav.registrations', icon: 'how_to_reg', core: true, badgeId: 'reg-sidebar-badge', keywords: 'enrollment approve new device registration pending rejestracja zatwierdzanie oczekujace' },
            { page: 'inventory', section: 'devices', perm: 'device.view', href: '/inventory', label: 'nav.inventory', icon: 'inventory_2', sidebarHidden: true, keywords: 'hardware software assets inwentarz' },
            { page: 'remote', section: 'remote', href: '/remote', label: 'nav.remote', icon: 'connected_tv', core: true, external: true, keywords: 'web client browser remote control desktop zdalny pulpit' },
            {
                page: 'account-passwords', section: 'devices', perm: 'device.connect', href: '/account/passwords',
                label: 'nav.saved_passwords', icon: 'password', sidebarHidden: true,
                keywords: 'passwords vault credentials saved device secret hasla hasła menedzer menedżer',
            },
            {
                page: 'helpdesk', section: 'tickets', href: '/helpdesk', label: 'nav.support', icon: 'support_agent', core: true,
                alsoActiveFor: ['tickets', 'help-requests'],
                altSections: ['help-requests'],
                keywords: 'helpdesk overview dashboard sla tickets support centrum pomocy wsparcie zgloszenia',
            },
            {
                page: 'tickets', section: 'tickets', href: '/tickets', label: 'nav.tickets', icon: 'confirmation_number', sidebarHidden: true,
                altSections: ['help-requests'],
                keywords: 'tickets issues helpdesk cases zgloszenia zgłoszenia help requests assist prosby prośby pomoc',
            },
            {
                page: 'help-requests', section: 'help-requests', href: '/tickets?tab=help-requests',
                label: 'nav.help_requests', icon: 'support_agent', navHidden: true,
                keywords: 'help support requests assist pomoc prosby prośby',
            },
            { page: 'cdap', section: 'cdap', href: '/cdap', label: 'nav.cdap', icon: 'developer_board', keywords: 'cdap iot scada sensors gateway devices' },
        ],
    },
    {
        id: 'people',
        label: 'nav.section_people_access',
        icon: 'group',
        pages: [
            { page: 'users', section: 'users', href: '/users', label: 'nav.users', icon: 'group', core: true, keywords: 'users accounts people operators uzytkownicy użytkowników konta ludzie' },
            { page: 'organizations', section: 'organizations', href: '/organizations', label: 'nav.organizations', icon: 'corporate_fare', core: true, keywords: 'organizations tenants customers companies organizacje tenanci' },
            { page: 'permissions', section: 'permissions', href: '/permissions', label: 'nav.permissions', icon: 'admin_panel_settings', keywords: 'permissions roles rights access uprawnienia role' },
            { page: 'policies', section: 'settings', href: '/policies', label: 'nav.policies', icon: 'policy', keywords: 'policies rules guardrails polityki' },
            {
                page: 'strategies', section: 'strategies', href: '/strategies', label: 'devices.strategies_title',
                icon: 'policy', keywords: 'strategies access control rustdesk pro security policy user group device group strategie dostep dostęp',
            },
            { page: 'tokens', section: 'settings', href: '/tokens', label: 'nav.tokens', icon: 'token', keywords: 'tokens enrollment mode api access tokeny' },
        ],
    },
    {
        id: 'deploy',
        label: 'nav.section_deploy',
        icon: 'rocket_launch',
        pages: [
            { page: 'setup', section: 'settings', perm: 'server.config', href: '/setup', label: 'nav.setup', icon: 'rocket_launch', core: true, keywords: 'setup wizard deploy quick start kreator wdrozenia wdrożenie start' },
            {
                page: 'client-builds', section: 'devices', perm: 'device.view', href: '/client-builds', label: 'nav.generator_agents', icon: 'smart_toy', core: true,
                alsoActiveFor: ['pairing', 'client-branding', 'keys', 'agents', 'generator', 'quick-support'],
                keywords: 'generator agents agent generator client builds installers packages msi deb rpm download publish update tokens epoch generator agentow agentów klient instalatory budowanie',
            },
            { page: 'pairing', section: 'registrations', href: '/pairing', label: 'nav.pair_agent', icon: 'pin', id: 'nav-activate-agent', sidebarHidden: true, keywords: 'pair agent pairing code activate enrollment kod parowanie aktywacja' },
            { page: 'client-branding', section: 'settings', href: '/client-branding', label: 'nav.client_branding', icon: 'branding_watermark', sidebarHidden: true, keywords: 'client branding white label branding klienta' },
            { page: 'keys', section: 'settings', href: '/keys', label: 'nav.keys', icon: 'vpn_key', sidebarHidden: true, keywords: 'keys public key qr client setup rustdesk config klucze' },
            { page: 'quick-support', section: 'agents', href: '/quick-support', label: 'nav.quick_support', icon: 'support_agent', keywords: 'quick support agents quick support agenci wsparcie pomoc builder paczki' },
            { page: 'generator', section: 'devices', href: '/client-builds', label: 'nav.generator_agents', icon: 'smart_toy', navHidden: true },
            { page: 'agents', section: 'agents', href: '/client-builds', label: 'nav.generator_agents', icon: 'smart_toy', navHidden: true },
        ],
    },
    {
        id: 'monitor',
        label: 'nav.section_monitor',
        icon: 'monitoring',
        pages: [
            { page: 'reports', section: 'reports', href: '/reports', label: 'nav.reports', icon: 'assessment', core: true, keywords: 'reports export trends charts raporty' },
            { page: 'security-audit', section: 'security-audit', href: '/security-audit', label: 'nav.security_audit', icon: 'security', core: true, keywords: 'audit log security events who banned dziennik bezpieczenstwo bezpieczeństwo' },
            { page: 'automation', section: 'automation', href: '/automation', label: 'nav.automation', icon: 'smart_toy', core: true, keywords: 'automation alerts rules commands automatyzacja' },
            { page: 'activity', section: 'activity', href: '/activity', label: 'activity.title', icon: 'timeline', keywords: 'activity app usage monitoring aktywnosc aktywność' },
            { page: 'network', section: 'network', href: '/network', label: 'nav.network', icon: 'lan', keywords: 'ping monitor latency targets checks siec sieć' },
            { page: 'dataguard', section: 'dataguard', href: '/dataguard', label: 'nav.dataguard', icon: 'shield', keywords: 'dataguard dlp data loss prevention' },
            { page: 'server-attestation', section: 'server-attestation', href: '/server-attestation', label: 'nav.server_attestation', icon: 'verified', keywords: 'server attestation benchmark performance badge' },
            {
                page: 'commercialization:sessions', section: 'commercialization', href: '/commercialization?tab=sessions',
                label: 'commercialization.tabs.sessions', icon: 'schedule', navHidden: true,
                keywords: 'sessions billing minutes work reports sesje rozliczenia',
            },
        ],
    },
    {
        id: 'system',
        label: 'nav.system',
        icon: 'settings',
        pages: [
            { page: 'settings', section: 'settings', href: '/settings', label: 'nav.settings', icon: 'settings', core: true, keywords: 'settings general relay address public endpoints connection strategy meshcentral ustawienia ogolne ogólne' },
            {
                page: 'server-management', section: 'server-management', href: '/server-management',
                label: 'nav.server_management', icon: 'dns', core: true,
                keywords: 'server status health cpu memory disk uptime terminal files services systemd serwer',
            },
            { page: 'languages', section: 'languages', href: '/languages', label: 'nav.languages', icon: 'translate', keywords: 'languages translations i18n locale jezyk język tlumaczenia tłumaczenia' },
            {
                page: 'commercialization', section: 'commercialization', href: '/commercialization?tab=packages',
                label: 'nav.commercialization', icon: 'inventory_2',
                keywords: 'commercialization packages contracts billing pricing komercjalizacja',
            },
        ],
    },
    {
        id: 'lab',
        label: 'nav.lab',
        icon: 'science',
        pages: [
            // The /lab hub stays reachable from Settings and direct links; the
            // sidebar section itself lists every lab tool (no duplicate Lab row).
            { page: 'lab', section: 'dashboard', href: '/lab', label: 'nav.lab', icon: 'science', sidebarHidden: true, keywords: 'lab laboratory experiments laboratorium eksperymenty' },
            { page: 'cdap-studio', section: 'cdap', href: '/cdap-studio', label: 'nav.sdk_studio', icon: 'account_tree', when: adminRole, keywords: 'sdk studio flows widgets developer' },
            { page: 'chat', section: 'chat', href: '/chat', label: 'nav.chat', icon: 'chat', keywords: 'chat messages conversation czat wiadomosci wiadomości' },
            { page: 'fleet', section: 'fleet', href: '/fleet', label: 'nav.fleet', icon: 'hub', keywords: 'fleet bulk tasks workflows compliance flota' },
            { page: 'scaling', section: 'scaling', href: '/scaling', label: 'nav.scaling', icon: 'cell_tower', keywords: 'scaling relays nodes capacity' },
            { page: 'cross-platform', section: 'cross-platform', href: '/cross-platform', label: 'nav.cross_platform', icon: 'devices_other', keywords: 'cross-platform matrix features os' },
            { page: 'toolkit', section: 'toolkit', href: '/toolkit', label: 'nav.toolkit', icon: 'handyman', keywords: 'toolkit ping dns port ssl diagnostics narzedzia narzędzia' },
            { page: 'attestation', section: 'server-attestation', href: '/attestation', label: 'nav.attestation', icon: 'fingerprint', keywords: 'attestation fingerprint device identity' },
            { page: 'resource-control', section: 'resource-control', href: '/resource-control', label: 'nav.resource_control', icon: 'tune', keywords: 'resource control limits usb drives disks zasoby' },
        ],
    },
];

/** Page key used for the active state (settings/server tab aware). */
function pageKey(currentPage, currentTab) {
    if (currentPage === 'settings') return 'settings:' + (currentTab || 'general');
    if (currentPage === 'server-management') return 'server-management:' + (currentTab || 'overview');
    if (currentPage === 'commercialization') {
        const tab = currentTab || 'packages';
        return 'commercialization:' + (tab === 'sessions' || tab === 'reports' ? 'sessions' : 'packages');
    }
    return currentPage || '';
}

/** Resolve one page entry into the shape views and the search index read. */
function resolvePage(p, translate, key) {
    const active = p.page === key || (p.alsoActiveFor || []).includes(key)
        || (key.startsWith(p.page + ':'));
    return {
        page: p.page,
        section: p.section,
        href: p.href,
        label: translate(p.label),
        icon: p.icon,
        group: p.group ? translate(p.group) : '',
        groupKey: p.group || '',
        external: !!p.external,
        beta: !!p.beta,
        core: !!p.core,
        sidebarHidden: !!p.sidebarHidden,
        keywords: p.keywords || '',
        badgeId: p.badgeId || '',
        id: p.id || '',
        active,
    };
}

/** True when the request may open this page (primary or alternate section). */
function pageAllowed(p, allow) {
    if (allow(p)) return true;
    return (p.altSections || []).some((section) => allow({ section }));
}

function pageVisible(p, ctx, allow, canDo) {
    return !p.navHidden
        && (!p.when || p.when(ctx))
        && (!p.perm || canDo(p.perm))
        && pageAllowed(p, allow);
}

/**
 * Build the visible navigation for one request.
 */
function buildNav({ t, allows, can, role, currentPage, currentTab, activateAgentNav }) {
    const translate = typeof t === 'function' ? t : (key) => key;
    const allow = typeof allows === 'function' ? allows : () => true;
    const canDo = typeof can === 'function' ? can : () => true;
    const ctx = { role: role || '', can: canDo };
    const key = pageKey(currentPage, currentTab, activateAgentNav);

    let activeSection = null;
    let activePage = null;

    const sections = SECTIONS.map((section) => {
        const pages = section.pages
            .filter((p) => pageVisible(p, ctx, allow, canDo))
            .map((p) => {
                const item = resolvePage(p, translate, key);
                // The visible hub entry wins over the hidden tab that shares its
                // route context (e.g. /helpdesk over /tickets, /client-builds
                // over /pairing) so aria-current and the sidebar highlight agree.
                if (item.active && (!activePage || (item.core && !activePage.core))) {
                    activePage = item;
                }
                return item;
            });
        const out = {
            id: section.id,
            icon: section.icon,
            label: translate(section.label),
            pages,
            active: pages.some((p) => p.active),
        };
        if (out.active) activeSection = out;
        return out;
    }).filter((s) => s.pages.length > 0);

    return { sections, activeSection, activePage };
}

/**
 * Flat search index for the global search dialog.
 */
function buildSearchPages({ t, allows, can, role }) {
    const translate = typeof t === 'function' ? t : (key) => key;
    const allow = typeof allows === 'function' ? allows : () => true;
    const canDo = typeof can === 'function' ? can : () => true;
    const ctx = { role: role || '', can: canDo };

    const out = [];
    SECTIONS.forEach((section) => {
        section.pages
            .filter((p) => pageVisible(p, ctx, allow, canDo))
            .forEach((p) => {
                out.push({
                    text: translate(p.label),
                    section: translate(section.label),
                    group: p.group ? translate(p.group) : '',
                    keywords: p.keywords || '',
                    icon: p.icon,
                    href: p.href,
                    external: !!p.external,
                });
            });
    });
    return out;
}

module.exports = { SECTIONS, buildNav, buildSearchPages, pageKey };
