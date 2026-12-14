/* BetterDesk Go console — Help panel.
 *
 * The panel markup existed but only listed two links. This fills it from the
 * supporter catalogue (GET /api/panel/supporters, the same file the Node console
 * serves) and wires the open/close behaviour the Node help-panel.js provides.
 *
 * All names come from the catalogue and are inserted with textContent.
 */
(function () {
    'use strict';

    var panel = null;
    var overlay = null;
    var closeBtn = null;
    var isOpen = false;
    var wired = false;
    var focusOrigin = null;

    function msg (key, fallback) {
        if (typeof window._ === 'function') {
            var translated = window._(key);
            if (translated && translated !== key) return translated;
        }
        return fallback;
    }

    function el (tag, className, text) {
        var node = document.createElement(tag);
        if (className) node.className = className;
        if (text != null) node.textContent = text;
        return node;
    }

    function isDocked () {
        return !!(document.body && document.body.classList.contains('ux35-page')
            && window.matchMedia && window.matchMedia('(min-width: 1100px)').matches);
    }

    function setOpen (next) {
        if (!panel) return;
        if (next && !isOpen) focusOrigin = document.activeElement;
        isOpen = !!next;
        panel.classList.toggle('is-open', isOpen);
        panel.setAttribute('aria-hidden', isOpen ? 'false' : 'true');
        document.body.classList.toggle('ux35-help-open', isOpen);

        if (overlay) {
            var useOverlay = isOpen && !isDocked();
            overlay.hidden = !useOverlay;
            overlay.classList.toggle('is-visible', useOverlay);
        }
        if (isOpen && closeBtn) {
            try { closeBtn.focus({ preventScroll: true }); } catch (e) { /* ignore */ }
        } else if (!isOpen && focusOrigin && document.contains(focusOrigin)) {
            try { focusOrigin.focus({ preventScroll: true }); } catch (e) { /* ignore */ }
            focusOrigin = null;
        }
    }

    function toggle () {
        if (!panel) init();
        setOpen(!isOpen);
    }

    function supporterCard (entry, roleKey, roleFallback) {
        var card = el('li', 'bd-help-card');
        var name = entry.url ? el('a', 'bd-help-name', entry.name) : el('span', 'bd-help-name', entry.name);
        if (entry.url) {
            name.href = entry.url;
            name.target = '_blank';
            name.rel = 'noopener noreferrer';
        }
        card.appendChild(name);
        if (entry.github) {
            var handle = el('a', 'bd-help-handle', '@' + entry.github);
            handle.href = entry.githubUrl || ('https://github.com/' + entry.github);
            handle.target = '_blank';
            handle.rel = 'noopener noreferrer';
            card.appendChild(handle);
        }
        var role = el('span', 'bd-help-role', msg(roleKey, roleFallback));
        card.appendChild(role);
        if (entry.blurb) card.appendChild(el('p', 'bd-help-blurb', entry.blurb));
        return card;
    }

    function render (catalogue) {
        var body = panel.querySelector('.bd-help-panel-body');
        if (!body) return;
        body.innerHTML = '';

        body.appendChild(el('p', 'bd-help-panel-thanks',
            msg('help.panel.thanks', 'BetterDesk is free and open source thanks to people and organizations who believe in self-hostable remote management. Thank you.')));

        var honorary = (catalogue && catalogue.honorary) || [];
        if (honorary.length) {
            var honorarySection = el('section', 'bd-help-section');
            honorarySection.appendChild(el('h3', 'bd-help-section-title', msg('help.panel.honorary', 'Honorary supporters')));
            var honoraryList = el('ul', 'bd-help-list');
            honorary.forEach(function (entry) { honoraryList.appendChild(supporterCard(entry, 'help.panel.honorary', 'Honorary')); });
            honorarySection.appendChild(honoraryList);
            body.appendChild(honorarySection);
        }

        var bronze = (catalogue && catalogue.bronze) || [];
        if (bronze.length) {
            var bronzeSection = el('section', 'bd-help-section');
            bronzeSection.appendChild(el('h3', 'bd-help-section-title', msg('help.panel.bronze', 'Corporate backers')));
            var bronzeList = el('ul', 'bd-help-list');
            bronze.forEach(function (entry) { bronzeList.appendChild(supporterCard(entry, 'help.panel.bronze', 'Backer')); });
            bronzeSection.appendChild(bronzeList);
            body.appendChild(bronzeSection);
        }

        var individuals = (catalogue && catalogue.individuals) || [];
        if (individuals.length) {
            var backersSection = el('section', 'bd-help-section');
            backersSection.appendChild(el('h3', 'bd-help-section-title', msg('help.panel.backers', 'Individual backers')));
            var backersList = el('ul', 'bd-help-list');
            individuals.forEach(function (entry) { backersList.appendChild(supporterCard(entry, 'help.panel.backers', 'Backer')); });
            backersSection.appendChild(backersList);
            body.appendChild(backersSection);
        }

        var links = (catalogue && catalogue.links) || {};
        var linksSection = el('section', 'bd-help-section');
        linksSection.appendChild(el('h3', 'bd-help-section-title', msg('help.panel.links', 'Support the project')));
        var linkList = el('ul', 'bd-help-list');
        [
            [links.sponsors, msg('help.panel.link_sponsors', 'Become a sponsor')],
            [links.buyMeACoffee, msg('help.panel.link_bmc', 'Buy me a coffee')],
            [links.repo, msg('help.panel.link_repo', 'GitHub repository')],
            [links.issues, msg('help.panel.link_issues', 'Report an issue')],
            [links.sponsorsMd, msg('help.panel.link_sponsors_md', 'SPONSORS.md')]
        ].forEach(function (pair) {
            if (!pair[0]) return;
            var item = el('li', 'bd-help-card');
            var anchor = el('a', 'bd-help-name', pair[1]);
            anchor.href = pair[0];
            anchor.target = '_blank';
            anchor.rel = 'noopener noreferrer';
            item.appendChild(anchor);
            linkList.appendChild(item);
        });
        linksSection.appendChild(linkList);
        body.appendChild(linksSection);
    }

    function load () {
        return fetch('/api/panel/supporters', {
            credentials: 'same-origin',
            headers: { 'Accept': 'application/json' }
        }).then(function (response) {
            return response.ok ? response.json() : null;
        }).then(function (catalogue) {
            if (catalogue) render(catalogue);
        }).catch(function () { /* the static links stay when the API is down */ });
    }

    function wireTriggers () {
        ['ux35-help-btn', 'sidebar-help-btn', 'topbar-help-btn', 'topnav-help'].forEach(function (id) {
            var trigger = document.getElementById(id);
            if (!trigger || trigger.dataset.helpPanelWired === '1') return;
            trigger.dataset.helpPanelWired = '1';
            trigger.addEventListener('click', function (event) {
                event.preventDefault();
                toggle();
            });
        });
    }

    function init () {
        panel = document.getElementById('bd-help-panel');
        overlay = document.getElementById('bd-help-overlay');
        closeBtn = document.getElementById('bd-help-panel-close');
        if (!panel) return;

        if (!wired) {
            wired = true;
            if (closeBtn) closeBtn.addEventListener('click', function () { setOpen(false); });
            if (overlay) overlay.addEventListener('click', function () { setOpen(false); });
            document.addEventListener('keydown', function (event) {
                if (event.key === 'Escape' && isOpen) {
                    event.preventDefault();
                    setOpen(false);
                }
            });
        }
        wireTriggers();
        load();
    }

    window.HelpPanel = {
        open: function () { if (!panel) init(); setOpen(true); },
        close: function () { setOpen(false); },
        toggle: toggle
    };

    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', init);
    } else {
        init();
    }
})();
