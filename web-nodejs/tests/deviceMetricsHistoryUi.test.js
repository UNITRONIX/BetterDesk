'use strict';

/**
 * The Metrics tab must render the stored heartbeat history instead of only the
 * latest sample. These checks read the shipped source directly: the renderer is
 * a browser script without a module boundary, and a silent regression here
 * means operators lose the trend view without any error.
 */

const fs = require('fs');
const path = require('path');

const SOURCE = fs.readFileSync(
    path.join(__dirname, '..', 'public', 'js', 'deviceDetail.js'),
    'utf8'
);

describe('device metric history chart', () => {
    test('the metrics pane renders the history section', () => {
        expect(SOURCE).toMatch(/function _metricsPane\(\)[\s\S]*?_metricsSummarySection\(\)[\s\S]*?_metricsHistorySection\(\)/);
    });

    test('the history section reads the metrics_history payload', () => {
        expect(SOURCE).toMatch(/device\?\.metrics_history/);
    });

    test('CPU, memory and disk series are all plotted', () => {
        const section = SOURCE.slice(SOURCE.indexOf('function _metricsHistorySection'));
        expect(section).toContain("key: 'cpu'");
        expect(section).toContain("key: 'memory'");
        expect(section).toContain("key: 'disk'");
    });

    test('a device without samples gets an explanatory empty state', () => {
        const start = SOURCE.indexOf('function _metricsHistorySection');
        const nextFn = SOURCE.indexOf('\n    function ', start + 1);
        const section = SOURCE.slice(start, nextFn > start ? nextFn : undefined);
        expect(section).toContain('metrics_history_empty');
        expect(section).toContain('section_metrics_history');
    });

    test('non-numeric samples are dropped instead of rendering NaN bars', () => {
        const section = SOURCE.slice(SOURCE.indexOf('function _metricsHistorySection'));
        expect(section).toMatch(/Number\.isFinite/);
    });
});
