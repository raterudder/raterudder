export type JSErrorSource = 'onerror' | 'unhandledrejection' | 'react-error-boundary';

export interface JSErrorReportBody {
    message: string;
    name?: string;
    stack?: string;
    source: JSErrorSource;
    filename?: string;
    lineNumber?: number;
    columnNumber?: number;
    componentStack?: string;
}

interface BrowserReportPayload {
    type: 'x-js-error';
    age: number;
    url: string;
    user_agent: string;
    body: JSErrorReportBody;
}

export interface ReportJSErrorOptions {
    enabled?: boolean;
}

const MAX_REPORTS_PER_SESSION = 10;
const MAX_FIELD_LENGTH = 512;
const MAX_MESSAGE_LENGTH = 1024;
const MAX_STACK_LENGTH = 8192;

const EXTENSION_SCHEMES = [
    'chrome-extension:',
    'moz-extension:',
    'safari-extension:',
    'safari-web-extension:',
    'ms-browser-extension:',
    'opera-extension:',
    'webkit-masked-url:',
];

const EXACT_NETWORK_DROP_MESSAGES = new Set([
    'failed to fetch',
    'load failed',
    'networkerror',
    'networkerror when attempting to fetch resource.',
    'networkerror when attempting to fetch resource',
    'network request failed',
]);

let reportedCount = 0;
const reportedKeys = new Set<string>();
let cleanupGlobalListeners: (() => void) | null = null;

function isProductionBuild(): boolean {
    return Boolean(import.meta.env?.PROD);
}

function truncate(value: string | undefined, maxLen: number): string | undefined {
    if (!value) return undefined;
    return value.length > maxLen ? value.slice(0, maxLen) : value;
}

export function isChunkLoadError(error: unknown): boolean {
    if (!error) return false;
    let message: string;
    let name = '';
    if (error instanceof Error) {
        message = error.message || '';
        name = error.name || '';
    } else if (typeof error === 'object') {
        const maybeErr = error as { name?: unknown; message?: unknown };
        name = typeof maybeErr.name === 'string' ? maybeErr.name : '';
        message = typeof maybeErr.message === 'string' ? maybeErr.message : '';
    } else {
        message = String(error);
    }
    return (
        name === 'ChunkLoadError' ||
        /Failed to fetch dynamically imported module/i.test(message) ||
        /Importing a module script failed/i.test(message) ||
        /error loading dynamically imported module/i.test(message) ||
        /Unable to preload CSS/i.test(message) ||
        /Loading chunk [\w-]+ failed/i.test(message)
    );
}

function isBenignNetworkOrAbortError(name: string | undefined, message: string): boolean {
    const lowerName = (name || '').trim().toLowerCase();
    const lowerMessage = message.trim().toLowerCase();
    if (
        lowerName === 'aborterror' ||
        lowerMessage === 'aborterror' ||
        lowerMessage.startsWith('aborterror:')
    ) {
        return true;
    }
    if (lowerName === 'networkerror') {
        return true;
    }
    const normalizedMsg = lowerMessage.replace(/^typeerror:\s*/, '');
    return EXACT_NETWORK_DROP_MESSAGES.has(normalizedMsg);
}

function isBrowserExtensionURL(url: string | undefined): boolean {
    if (!url) return false;
    const lower = url.trim().toLowerCase();
    return EXTENSION_SCHEMES.some((scheme) => lower.startsWith(scheme));
}

function hasBrowserExtensionInStack(stack: string | undefined): boolean {
    if (!stack) return false;
    const lower = stack.toLowerCase();
    return EXTENSION_SCHEMES.some((scheme) => lower.includes(scheme));
}

function isCrossOriginFilename(filename: string | undefined): boolean {
    if (!filename || typeof window === 'undefined' || !window.location?.host) {
        return false;
    }
    const trimmed = filename.trim();
    if (!trimmed || trimmed.startsWith('/')) {
        return false;
    }
    try {
        const parsed = new URL(trimmed, window.location.href);
        if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
            return false;
        }
        return parsed.host.toLowerCase() !== window.location.host.toLowerCase();
    } catch {
        return false;
    }
}

function isCrossOriginOnlyStack(stack: string | undefined): boolean {
    if (!stack || typeof window === 'undefined' || !window.location?.host) {
        return false;
    }
    const matches = stack.match(/https?:\/\/[^\s)'"`<>]+/gi);
    if (!matches || matches.length === 0) {
        return false;
    }
    let sawHTTPURL = false;
    const currentHost = window.location.host.toLowerCase();
    for (const rawMatch of matches) {
        const cleaned = rawMatch.replace(/(?::\d+){1,2}$/, '').replace(/[.,;]+$/, '');
        try {
            const parsed = new URL(cleaned);
            if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
                continue;
            }
            sawHTTPURL = true;
            if (parsed.host.toLowerCase() === currentHost) {
                return false;
            }
        } catch {
            // ignore unparseable URL fragments
        }
    }
    return sawHTTPURL;
}

function shouldIgnoreError(body: JSErrorReportBody): boolean {
    const message = (body.message || '').trim();
    const stack = (body.stack || '').trim();
    if (!message && !stack) {
        return true;
    }
    const lowerMessage = message.toLowerCase();
    if (lowerMessage === 'script error.' || lowerMessage === 'script error') {
        return true;
    }
    // Per the W3C ResizeObserver spec, browsers fire a benign window error event
    // (e.g. "ResizeObserver loop completed with undelivered notifications.") when
    // a ResizeObserver callback triggers another layout change within the same
    // animation frame; the browser simply defers it to the next frame. This is
    // common and harmless with responsive charts/popovers and browser extensions.
    if (lowerMessage.startsWith('resizeobserver loop')) {
        return true;
    }
    if (isChunkLoadError(body)) {
        return true;
    }
    if (isBenignNetworkOrAbortError(body.name, message)) {
        return true;
    }
    if (
        isBrowserExtensionURL(body.filename) ||
        isCrossOriginFilename(body.filename) ||
        hasBrowserExtensionInStack(stack) ||
        isCrossOriginOnlyStack(stack)
    ) {
        return true;
    }
    return false;
}

function normalizeReason(reason: unknown): { name?: string; message: string; stack?: string } {
    if (reason instanceof Error) {
        return {
            name: reason.name || 'Error',
            message: reason.message || String(reason),
            stack: reason.stack,
        };
    }
    if (typeof reason === 'string') {
        return { message: reason };
    }
    if (reason && typeof reason === 'object') {
        const maybeErr = reason as { name?: unknown; message?: unknown; stack?: unknown };
        if (typeof maybeErr.message === 'string') {
            return {
                name: typeof maybeErr.name === 'string' ? maybeErr.name : undefined,
                message: maybeErr.message,
                stack: typeof maybeErr.stack === 'string' ? maybeErr.stack : undefined,
            };
        }
        try {
            return { message: JSON.stringify(reason) };
        } catch {
            return { message: String(reason) };
        }
    }
    return { message: reason == null ? '' : String(reason) };
}

/**
 * Sends a synthetic `x-js-error` report to `/api/report/browser` using the same
 * W3C Reporting API envelope as the service worker's `x-notification-error`.
 */
export function reportJSError(
    body: JSErrorReportBody,
    options?: ReportJSErrorOptions
): boolean {
    const enabled = options?.enabled ?? isProductionBuild();
    if (!enabled || typeof fetch !== 'function') {
        return false;
    }
    if (reportedCount >= MAX_REPORTS_PER_SESSION) {
        return false;
    }
    if (shouldIgnoreError(body)) {
        return false;
    }

    const dedupeKey = [
        body.source,
        body.name || '',
        body.message || '',
        body.filename || '',
        body.lineNumber ?? '',
        body.columnNumber ?? '',
    ].join('|');

    if (reportedKeys.has(dedupeKey)) {
        return false;
    }

    reportedKeys.add(dedupeKey);
    reportedCount += 1;

    const sanitizedBody: JSErrorReportBody = {
        message: truncate(body.message, MAX_MESSAGE_LENGTH) || '',
        source: body.source,
    };
    const name = truncate(body.name, MAX_FIELD_LENGTH);
    if (name) sanitizedBody.name = name;
    const stack = truncate(body.stack, MAX_STACK_LENGTH);
    if (stack) sanitizedBody.stack = stack;
    const filename = truncate(body.filename, MAX_FIELD_LENGTH);
    if (filename) sanitizedBody.filename = filename;
    if (typeof body.lineNumber === 'number' && body.lineNumber > 0) {
        sanitizedBody.lineNumber = body.lineNumber;
    }
    if (typeof body.columnNumber === 'number' && body.columnNumber > 0) {
        sanitizedBody.columnNumber = body.columnNumber;
    }
    const componentStack = truncate(body.componentStack, MAX_STACK_LENGTH);
    if (componentStack) sanitizedBody.componentStack = componentStack;

    const payload: BrowserReportPayload[] = [
        {
            type: 'x-js-error',
            age: 0,
            url: typeof window !== 'undefined' && window.location?.href ? window.location.href : '/',
            user_agent: typeof navigator !== 'undefined' ? navigator.userAgent : '',
            body: sanitizedBody,
        },
    ];

    try {
        void fetch('/api/report/browser', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(payload),
            keepalive: true,
            credentials: 'same-origin',
        }).catch(() => {
            // Never throw from error reporting
        });
    } catch {
        // Never throw from error reporting
    }

    return true;
}

/**
 * Registers global `error` and `unhandledrejection` listeners to forward
 * uncaught web app exceptions to `/api/report/browser`.
 */
export function initErrorReporting(options?: ReportJSErrorOptions): () => void {
    if (typeof window === 'undefined') {
        return () => {};
    }
    if (cleanupGlobalListeners) {
        return cleanupGlobalListeners;
    }

    const handleWindowError = (event: ErrorEvent) => {
        const err = event.error;
        const normalized = err ? normalizeReason(err) : { message: event.message || '' };
        reportJSError(
            {
                source: 'onerror',
                name: normalized.name,
                message: normalized.message || event.message || '',
                stack: normalized.stack,
                filename: event.filename || undefined,
                lineNumber: event.lineno || undefined,
                columnNumber: event.colno || undefined,
            },
            options
        );
    };

    const handleUnhandledRejection = (event: PromiseRejectionEvent) => {
        const normalized = normalizeReason(event.reason);
        reportJSError(
            {
                source: 'unhandledrejection',
                name: normalized.name,
                message: normalized.message,
                stack: normalized.stack,
            },
            options
        );
    };

    window.addEventListener('error', handleWindowError);
    window.addEventListener('unhandledrejection', handleUnhandledRejection);

    const cleanup = () => {
        window.removeEventListener('error', handleWindowError);
        window.removeEventListener('unhandledrejection', handleUnhandledRejection);
        if (cleanupGlobalListeners === cleanup) {
            cleanupGlobalListeners = null;
        }
    };

    cleanupGlobalListeners = cleanup;
    return cleanup;
}

/**
 * Resets in-memory deduplication/rate-limit counters and listeners for tests.
 */
export function resetErrorReportingState(): void {
    reportedCount = 0;
    reportedKeys.clear();
    if (cleanupGlobalListeners) {
        cleanupGlobalListeners();
    }
}
