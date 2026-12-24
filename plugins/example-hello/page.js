(function () {
    'use strict';

    function setFact(name, value) {
        var node = document.querySelector('#example-hello-page [data-fact="' + name + '"]');
        if (node) {
            node.textContent = value;
        }
    }

    function refreshServer() {
        return fetch('/api/health', { headers: { Accept: 'application/json' } })
            .then(function (resp) {
                if (!resp.ok) {
                    throw new Error('HTTP ' + resp.status);
                }
                return resp.json();
            })
            .then(function (data) {
                var status = data.status || 'ok';
                setFact('server', data.version ? status + ' (' + data.version + ')' : status);
            })
            .catch(function (err) {
                setFact('server', 'unavailable: ' + err.message);
            });
    }

    function refreshService() {
        return fetch('/api/plugins/example-hello/ping', { headers: { Accept: 'application/json' } })
            .then(function (resp) {
                if (!resp.ok) {
                    throw new Error('HTTP ' + resp.status);
                }
                return resp.json();
            })
            .then(function (data) {
                var who = data.via ? ' via ' + data.via : '';
                setFact('service', data.message + ' (' + data.plugin + '@' + data.version + who + ')');
            })
            .catch(function (err) {
                setFact('service', 'unavailable: ' + err.message);
            });
    }

    function refresh() {
        Promise.all([refreshServer(), refreshService()]).then(function () {
            setFact('refreshed', new Date().toLocaleTimeString());
        });
    }

    function init() {
        var plugin = window.BetterDeskPlugin || {};
        if (plugin.id) {
            setFact('plugin', plugin.id);
        }
        if (plugin.version) {
            setFact('version', plugin.version);
        }
        var button = document.getElementById('example-hello-refresh');
        if (button) {
            button.addEventListener('click', refresh);
        }
        refresh();
    }

    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', init);
    } else {
        init();
    }
})();
