export function areSettingsEqual(a: unknown, b: unknown): boolean {
    if (a === b) return true;

    // Both are undefined or null
    if ((a === undefined || a === null) && (b === undefined || b === null)) return true;

    // Handle boolean false vs undefined/null (for settings where omitting means false)
    if ((a === false || a === undefined || a === null) && (b === false || b === undefined || b === null)) {
        if (typeof a === 'boolean' || typeof b === 'boolean') {
            return true;
        }
    }

    // Handle empty string vs undefined/null
    if ((a === '' || a === undefined || a === null) && (b === '' || b === undefined || b === null)) {
        if (typeof a === 'string' || typeof b === 'string') {
            return true;
        }
    }

    // Handle empty array vs undefined/null
    const isArrayA = Array.isArray(a);
    const isArrayB = Array.isArray(b);
    if ((isArrayA && a.length === 0 && (b === undefined || b === null)) ||
        (isArrayB && b.length === 0 && (a === undefined || a === null))) {
        return true;
    }

    if (isArrayA !== isArrayB) return false;
    if (isArrayA && isArrayB) {
        if (a.length !== b.length) return false;
        for (let i = 0; i < a.length; i++) {
            if (!areSettingsEqual(a[i], b[i])) return false;
        }
        return true;
    }

    // Handle empty object vs undefined/null
    const isObjA = a !== null && typeof a === 'object';
    const isObjB = b !== null && typeof b === 'object';
    if ((isObjA && Object.keys(a).length === 0 && (b === undefined || b === null)) ||
        (isObjB && Object.keys(b).length === 0 && (a === undefined || a === null))) {
        return true;
    }

    if (!isObjA || !isObjB) {
        return false;
    }

    const objA = a as Record<string, unknown>;
    const objB = b as Record<string, unknown>;

    const keysA = Object.keys(objA).filter(k => objA[k] !== undefined && objA[k] !== null);
    const keysB = Object.keys(objB).filter(k => objB[k] !== undefined && objB[k] !== null);

    const allKeys = new Set([...keysA, ...keysB]);
    for (const key of allKeys) {
        if (!areSettingsEqual(objA[key], objB[key])) {
            return false;
        }
    }
    return true;
}
