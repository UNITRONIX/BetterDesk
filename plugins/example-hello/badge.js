/* Injected console-wide through inject.scripts. Leaves a marker on window so
   the demo script is observable without touching page state. */
(function () {
    'use strict';
    window.__exampleHelloConsoleInjected = true;
})();
