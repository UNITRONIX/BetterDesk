'use strict';

const { AsyncLocalStorage } = require('node:async_hooks');

const storage = new AsyncLocalStorage();

function runWithRequest(req, next) {
    return storage.run({ req }, next);
}

function currentRequest() {
    const store = storage.getStore();
    return store ? store.req : null;
}

module.exports = { runWithRequest, currentRequest };
