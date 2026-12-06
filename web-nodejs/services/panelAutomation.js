'use strict';

const proxy = require('./panelOpsProxy');

function owner() {
    return proxy.ownerFor('automation');
}

function useGo() {
    return owner() === proxy.OWNER_GO;
}

async function call(methodName, method, path, req, ...args) {
    const result = await proxy.callGo(
        methodName,
        ...args,
        proxy.panelConfig(method, path, req),
    );
    return proxy.unwrap(result);
}

async function listRulesFromGo(filters, req) {
    const data = await call('listPanelAlertRules', 'GET', '/panel/automation/rules', req, filters || {});
    if (data === null) return null;
    if (!data || !Array.isArray(data.rules)) {
        const error = new Error('Go automation service returned an invalid rule list');
        error.status = 502;
        error.fromGo = true;
        throw error;
    }
    return data;
}

function getRuleFromGo(id, req) {
    return call('getPanelAlertRule', 'GET', `/panel/automation/rules/${encodeURIComponent(id)}`, req, id);
}

function createRuleInGo(payload, req) {
    return call('createPanelAlertRule', 'POST', '/panel/automation/rules', req, payload);
}

function updateRuleInGo(id, payload, req) {
    return call(
        'updatePanelAlertRule', 'PATCH', `/panel/automation/rules/${encodeURIComponent(id)}`, req, id, payload,
    );
}

function deleteRuleInGo(id, req) {
    return call('deletePanelAlertRule', 'DELETE', `/panel/automation/rules/${encodeURIComponent(id)}`, req, id);
}

async function listAlertsFromGo(filters, req) {
    const data = await call(
        'listPanelAlertHistory', 'GET', '/panel/automation/alerts', req, filters || {},
    );
    if (data === null) return null;
    if (!data || !Array.isArray(data.alerts)) {
        const error = new Error('Go automation service returned an invalid alert list');
        error.status = 502;
        error.fromGo = true;
        throw error;
    }
    return data;
}

function acknowledgeAlertInGo(id, req) {
    return call(
        'acknowledgePanelAlert', 'POST', `/panel/automation/alerts/${encodeURIComponent(id)}/ack`, req, id,
    );
}

async function listCommandsFromGo(filters, req) {
    const data = await call(
        'listPanelRemoteCommands', 'GET', '/panel/automation/commands', req, filters || {},
    );
    if (data === null) return null;
    if (!data || !Array.isArray(data.commands)) {
        const error = new Error('Go automation service returned an invalid command list');
        error.status = 502;
        error.fromGo = true;
        throw error;
    }
    return data;
}

function getCommandFromGo(id, req) {
    return call(
        'getPanelRemoteCommand', 'GET', `/panel/automation/commands/${encodeURIComponent(id)}`, req, id,
    );
}

module.exports = {
    owner,
    useGo,
    listRulesFromGo,
    getRuleFromGo,
    createRuleInGo,
    updateRuleInGo,
    deleteRuleInGo,
    listAlertsFromGo,
    acknowledgeAlertInGo,
    listCommandsFromGo,
    getCommandFromGo,
};
