import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import {
    initErrorReporting,
    reportJSError,
    resetErrorReportingState,
} from './errorReporting';

describe('errorReporting', () => {
    beforeEach(() => {
        resetErrorReportingState();
        vi.restoreAllMocks();
        vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(null, { status: 204 })));
    });

    afterEach(() => {
        resetErrorReportingState();
        vi.unstubAllGlobals();
    });

    it('sends a synthetic x-js-error report via fetch with keepalive', () => {
        const sent = reportJSError(
            {
                source: 'react-error-boundary',
                name: 'TypeError',
                message: 'Cannot read properties of undefined',
                stack: 'TypeError: Cannot read properties of undefined\n    at Dashboard',
                componentStack: '\n    at Dashboard\n    at App',
            },
            { enabled: true }
        );

        expect(sent).toBe(true);
        expect(fetch).toHaveBeenCalledTimes(1);
        const [url, init] = (fetch as ReturnType<typeof vi.fn>).mock.calls[0];
        expect(url).toBe('/api/report/browser');
        expect(init.method).toBe('POST');
        expect(init.keepalive).toBe(true);
        expect(init.credentials).toBe('same-origin');

        const parsed = JSON.parse(init.body);
        expect(parsed).toHaveLength(1);
        expect(parsed[0].type).toBe('x-js-error');
        expect(parsed[0].body).toMatchObject({
            source: 'react-error-boundary',
            name: 'TypeError',
            message: 'Cannot read properties of undefined',
            componentStack: '\n    at Dashboard\n    at App',
        });
    });

    it('does not report when disabled (e.g. non-production builds)', () => {
        const sent = reportJSError(
            {
                source: 'onerror',
                message: 'Boom',
            },
            { enabled: false }
        );

        expect(sent).toBe(false);
        expect(fetch).not.toHaveBeenCalled();
    });

    it('deduplicates identical errors and caps reports per session', () => {
        expect(
            reportJSError(
                { source: 'onerror', name: 'Error', message: 'Duplicate error', lineNumber: 10 },
                { enabled: true }
            )
        ).toBe(true);
        expect(
            reportJSError(
                { source: 'onerror', name: 'Error', message: 'Duplicate error', lineNumber: 10 },
                { enabled: true }
            )
        ).toBe(false);
        expect(fetch).toHaveBeenCalledTimes(1);

        // Cap at 10 total per session
        for (let i = 0; i < 15; i++) {
            reportJSError(
                { source: 'onerror', name: 'Error', message: `Unique error ${i}` },
                { enabled: true }
            );
        }
        expect(fetch).toHaveBeenCalledTimes(10);
    });

    it('ignores noisy, empty, extension, and cross-origin errors', () => {
        expect(reportJSError({ source: 'onerror', message: '' }, { enabled: true })).toBe(false);
        expect(reportJSError({ source: 'onerror', message: 'Script error.' }, { enabled: true })).toBe(false);
        expect(
            reportJSError(
                { source: 'onerror', message: 'ResizeObserver loop completed with undelivered notifications.' },
                { enabled: true }
            )
        ).toBe(false);
        expect(
            reportJSError(
                { source: 'onerror', message: 'Ext err', filename: 'chrome-extension://abc/content.js' },
                { enabled: true }
            )
        ).toBe(false);
        expect(
            reportJSError(
                { source: 'onerror', message: 'Third party', filename: 'https://cdn.other.example/widget.js' },
                { enabled: true }
            )
        ).toBe(false);
        expect(
            reportJSError(
                {
                    source: 'unhandledrejection',
                    name: 'Error',
                    message: 'Wallet injection failed',
                    stack: 'Error: Wallet injection failed\n    at inpage (chrome-extension://nkbihfbeogaeaoehlefnkodbefgpgknn/inpage.js:1:234)',
                },
                { enabled: true }
            )
        ).toBe(false);
        expect(
            reportJSError(
                {
                    source: 'unhandledrejection',
                    name: 'Error',
                    message: 'Masked Safari extension error',
                    stack: 'global code@webkit-masked-url://hidden/:1:1',
                },
                { enabled: true }
            )
        ).toBe(false);
        expect(
            reportJSError(
                {
                    source: 'unhandledrejection',
                    name: 'TypeError',
                    message: 'Third-party widget crash',
                    stack: 'TypeError: Third-party widget crash\n    at init (https://cdn.other.example/widget.js:10:5)',
                },
                { enabled: true }
            )
        ).toBe(false);
        expect(
            reportJSError(
                {
                    source: 'unhandledrejection',
                    name: 'AbortError',
                    message: 'The user aborted a request.',
                },
                { enabled: true }
            )
        ).toBe(false);
        expect(
            reportJSError(
                {
                    source: 'unhandledrejection',
                    name: 'TypeError',
                    message: 'Failed to fetch',
                },
                { enabled: true }
            )
        ).toBe(false);
        expect(
            reportJSError(
                {
                    source: 'unhandledrejection',
                    name: 'TypeError',
                    message: 'Load failed',
                },
                { enabled: true }
            )
        ).toBe(false);
        expect(
            reportJSError(
                {
                    source: 'unhandledrejection',
                    name: 'TypeError',
                    message: 'NetworkError when attempting to fetch resource.',
                },
                { enabled: true }
            )
        ).toBe(false);
        expect(
            reportJSError(
                {
                    source: 'unhandledrejection',
                    name: 'TypeError',
                    message: 'Failed to fetch dynamically imported module: https://raterudder.com/assets/Dashboard-old.js',
                },
                { enabled: true }
            )
        ).toBe(false);
        expect(
            reportJSError(
                {
                    source: 'onerror',
                    name: 'ChunkLoadError',
                    message: 'Loading chunk 123 failed',
                },
                { enabled: true }
            )
        ).toBe(false);
        expect(fetch).not.toHaveBeenCalled();
    });

    it('still reports same-origin TypeError crashes and apiCore HTTP errors like Failed to fetch settings', () => {
        expect(
            reportJSError(
                {
                    source: 'unhandledrejection',
                    name: 'Error',
                    message: 'Failed to fetch settings',
                    stack: `Error: Failed to fetch settings\n    at fetchSettings (${window.location.origin}/assets/index.js:46:15)`,
                },
                { enabled: true }
            )
        ).toBe(true);
        expect(
            reportJSError(
                {
                    source: 'unhandledrejection',
                    name: 'TypeError',
                    message: 'Cannot read properties of undefined (reading soc)',
                    stack: `TypeError: Cannot read properties of undefined\n    at render (${window.location.origin}/assets/Dashboard.js:12:4)\n    at external (https://cdn.other.example/helper.js:1:2)`,
                },
                { enabled: true }
            )
        ).toBe(true);
        expect(fetch).toHaveBeenCalledTimes(2);
    });

    it('captures global window error and unhandledrejection events', () => {
        const cleanup = initErrorReporting({ enabled: true });

        const err = new ReferenceError('foo is not defined');
        const errorEvent = new ErrorEvent('error', {
            message: err.message,
            error: err,
            filename: `${window.location.origin}/assets/index.js`,
            lineno: 12,
            colno: 34,
        });
        window.dispatchEvent(errorEvent);

        const rejectionEvent = new Event('unhandledrejection') as PromiseRejectionEvent;
        Object.defineProperty(rejectionEvent, 'reason', {
            value: new TypeError('Failed to parse settings'),
        });
        window.dispatchEvent(rejectionEvent);

        expect(fetch).toHaveBeenCalledTimes(2);

        const firstPayload = JSON.parse((fetch as ReturnType<typeof vi.fn>).mock.calls[0][1].body);
        expect(firstPayload[0].body).toMatchObject({
            source: 'onerror',
            name: 'ReferenceError',
            message: 'foo is not defined',
            lineNumber: 12,
            columnNumber: 34,
        });

        const secondPayload = JSON.parse((fetch as ReturnType<typeof vi.fn>).mock.calls[1][1].body);
        expect(secondPayload[0].body).toMatchObject({
            source: 'unhandledrejection',
            name: 'TypeError',
            message: 'Failed to parse settings',
        });

        cleanup();
    });

    it('swallows fetch failures without throwing', () => {
        vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new Error('network down')));

        expect(() =>
            reportJSError({ source: 'onerror', message: 'Crash while offline' }, { enabled: true })
        ).not.toThrow();
    });
});
