import { BatteryMode, ActionReason, SolarMode } from '../api';
import type { PlanPeriod, PriceHistoryRes, EnergyHistoryRes } from '../api';
import {
    formatTime,
    formatSOCRange,
    formatPrice,
    getHourInTimeZone,
    getWallClockPartsInTimeZone,
    extractOffsetMinutes,
    getSummaryBeatHeadline,
    type SummaryPhaseCategory,
    type DaySummaryBeat,
} from './dashboardUtils';

import { ALL_ZONES, type ZoneConfig } from './planZones';

export { ALL_ZONES, type ZoneConfig };

export function isSolarPoweredFlatPeriod(p: PlanPeriod): boolean {
    if (p.batteryMode !== BatteryMode.Load || p.reason === ActionReason.BatteryAtReserve) {
        return false;
    }
    if (p.endSoc > p.startSoc + 0.1 || p.endSoc < p.startSoc - 0.1) {
        return false;
    }
    if (p.solarMode === SolarMode.Export || p.reason === ActionReason.DirectExport) {
        return false;
    }
    const reserveFloor = (p.reserveSOC !== undefined && p.reserveSOC > 0 ? p.reserveSOC : 20) + 1;
    if (p.startSoc <= reserveFloor && p.endSoc <= reserveFloor) {
        return false;
    }
    const solarKWH = p.solarKWH ?? 0;
    const loadKWH = p.loadKWH ?? 0;
    return (p.startSoc >= 98 && p.endSoc >= 98) || (solarKWH > 0 && solarKWH >= loadKWH);
}

const MIN_SOLAR_CHARGE_RUN_SOC_GAIN = 2;

export function classifyPlanPeriod(p: PlanPeriod): ZoneConfig {
    // 1. Forced grid charge
    if (p.batteryMode === BatteryMode.ChargeAny) {
        return ALL_ZONES.find((z) => z.key === 'gridCharge')!;
    }
    // 2. Forced grid export
    if (p.batteryMode === BatteryMode.Export) {
        return ALL_ZONES.find((z) => z.key === 'gridExport')!;
    }
    // 3. Solar charging: SOC is rising
    if (p.endSoc > p.startSoc + 0.1) {
        return ALL_ZONES.find((z) => z.key === 'solarCharge')!;
    }
    // 4. Solar export: solar exporting while battery covers load (direct export)
    const isSolarExport =
        (p.solarMode === SolarMode.Export || p.reason === ActionReason.DirectExport) &&
        p.batteryMode === BatteryMode.Load;
    if (isSolarExport) {
        return ALL_ZONES.find((z) => z.key === 'solarExport')!;
    }
    // 5. Discharging to power home or running on solar while battery is full/steady in Load mode.
    //    Standby periods with falling SOC (e.g., cold-morning battery heater warmup or self-discharge)
    //    are passive effects rather than discharging to power the home, so they remain Standby.
    if (
        (p.batteryMode === BatteryMode.Load && p.endSoc < p.startSoc - 0.1) ||
        isSolarPoweredFlatPeriod(p)
    ) {
        return ALL_ZONES.find((z) => z.key === 'poweringHome')!;
    }
    // 6. Standby (includes holding at reserve, flat SOC, or passive standby/heater drain)
    return ALL_ZONES.find((z) => z.key === 'standby')!;
}

/**
 * Classifies a sequence of plan periods and demotes negligible solar-charge runs
 * (contiguous solarCharge stretches gaining less than MIN_SOLAR_CHARGE_RUN_SOC_GAIN%)
 * back to their underlying action mode (Standby, or Powering Home when in Load mode)
 * so tiny solar trickles do not create spurious blips on the chart or summary beats.
 */
export function classifyPlanPeriods(periods: PlanPeriod[]): ZoneConfig[] {
    const zones = periods.map((p) => classifyPlanPeriod(p));
    const standbyZone = ALL_ZONES.find((z) => z.key === 'standby')!;
    const poweringHomeZone = ALL_ZONES.find((z) => z.key === 'poweringHome')!;

    let i = 0;
    while (i < zones.length) {
        if (zones[i].key !== 'solarCharge') {
            i++;
            continue;
        }
        let j = i;
        while (j + 1 < zones.length && zones[j + 1].key === 'solarCharge') {
            j++;
        }
        const totalGain = periods[j].endSoc - periods[i].startSoc;
        if (totalGain < MIN_SOLAR_CHARGE_RUN_SOC_GAIN) {
            for (let k = i; k <= j; k++) {
                const p = periods[k];
                const isLoadActive =
                    p.batteryMode === BatteryMode.Load &&
                    p.reason !== ActionReason.BatteryAtReserve;
                zones[k] = isLoadActive ? poweringHomeZone : standbyZone;
            }
        }
        i = j + 1;
    }

    return zones;
}

export function truncateIsoHour(isoStr: string): string {
    if (!isoStr) return isoStr;
    const hourPattern = /:\d{2}:\d{2}(\.\d+)?([+-]\d{2}:?\d{2}|Z)$/;
    if (hourPattern.test(isoStr)) {
        return isoStr.replace(hourPattern, ':00:00$2');
    }
    const d = new Date(isoStr);
    if (isNaN(d.getTime())) return isoStr;
    const hourMs = Math.floor(d.getTime() / 3600000) * 3600000;
    return new Date(hourMs).toISOString();
}

export function reconstructFuturePricesFromPlan(periods: PlanPeriod[]): PriceHistoryRes[] {
    if (!periods || periods.length === 0) return [];
    const priceEpsilon = 1e-3;
    const res: PriceHistoryRes[] = [];

    const appendEntry = (tsIso: string, importDollars: number, exportDollars: number) => {
        if (res.length > 0) {
            const last = res[res.length - 1];
            const lastHourMs = Math.floor(new Date(last.tsHourStart).getTime() / 3600000) * 3600000;
            const curHourMs = Math.floor(new Date(tsIso).getTime() / 3600000) * 3600000;
            if (
                lastHourMs === curHourMs &&
                Math.abs(last.dollarsPerKWH - importDollars) < priceEpsilon &&
                Math.abs((last.exportDollarsPerKWH ?? 0) - exportDollars) < priceEpsilon
            ) {
                return;
            }
        }
        res.push({
            tsHourStart: tsIso,
            dollarsPerKWH: importDollars,
            gridUseDollarsPerKWH: 0,
            exportDollarsPerKWH: exportDollars,
        });
    };

    for (let i = 0; i < periods.length; i++) {
        const p = periods[i];
        let startIso = p.tsStart;
        const startDate = new Date(p.tsStart);
        if (i === 0 && !isNaN(startDate.getTime())) {
            const min = startDate.getUTCMinutes();
            if (min % 15 !== 0 || min % 20 === 0) {
                startIso = truncateIsoHour(p.tsStart);
            }
        }
        const importDollars = p.importDollars ?? 0;
        const exportDollars = p.exportDollars ?? 0;
        appendEntry(startIso, importDollars, exportDollars);

        const hourMs = Math.floor(startDate.getTime() / 3600000) * 3600000;
        const nextHourMs = hourMs + 3600000;
        const endMs = new Date(p.tsEnd).getTime();
        if (!isNaN(endMs) && endMs > nextHourMs) {
            appendEntry(new Date(nextHourMs).toISOString(), importDollars, exportDollars);
        }
    }
    return res;
}

export interface PlanSolarLoadPoint {
    ts: string;
    tsMs: number;
    hour: number;
    predictedSolarKWH: number;
    avgHomeLoadKWH: number;
    isHistory: boolean;
}

export function buildPlanSolarLoadSeries(
    periods: PlanPeriod[],
    energyHistory: EnergyHistoryRes[] = [],
    includeHistory: boolean = false,
    timeZone?: string
): PlanSolarLoadPoint[] {
    if (!periods || periods.length === 0) return [];
    const refTs = periods[0]?.tsStart;

    interface HourBucket {
        hourMs: number;
        ts: string;
        durationHours: number;
        solarKWH: number;
        loadKWH: number;
    }

    const buckets: HourBucket[] = [];
    for (const p of periods) {
        const startMs = Date.parse(p.tsStart);
        if (!Number.isFinite(startMs)) continue;
        const hourMs = Math.floor(startMs / 3600000) * 3600000;
        let bucket = buckets[buckets.length - 1];
        if (!bucket || bucket.hourMs !== hourMs) {
            bucket = {
                hourMs,
                ts: truncateIsoHour(p.tsStart),
                durationHours: 0,
                solarKWH: 0,
                loadKWH: 0,
            };
            buckets.push(bucket);
        }
        const endMs = Date.parse(p.tsEnd);
        const dur = p.durationHours > 0 ? p.durationHours : (Number.isFinite(endMs) ? (endMs - startMs) / 3600000 : 0);
        bucket.durationHours += dur;
        bucket.solarKWH += p.solarKWH || 0;
        bucket.loadKWH += p.loadKWH || 0;
    }

    const firstHourMs = buckets[0]?.hourMs ?? Infinity;
    const series: PlanSolarLoadPoint[] = [];

    if (includeHistory && energyHistory && energyHistory.length > 0) {
        for (const h of energyHistory) {
            const hMs = Date.parse(h.tsHourStart);
            if (Number.isFinite(hMs) && hMs < firstHourMs) {
                series.push({
                    ts: h.tsHourStart,
                    tsMs: hMs,
                    hour: getHourInTimeZone(h.tsHourStart, refTs, timeZone),
                    predictedSolarKWH: h.solarKWH || 0,
                    avgHomeLoadKWH: Math.floor((h.homeLoadKWH || 0) * 10) / 10,
                    isHistory: true,
                });
            }
        }
    }

    for (const b of buckets) {
        const solarRate = b.durationHours > 0 ? b.solarKWH / b.durationHours : b.solarKWH;
        const loadRate = b.durationHours > 0 ? b.loadKWH / b.durationHours : b.loadKWH;
        series.push({
            ts: b.ts,
            tsMs: b.hourMs,
            hour: getHourInTimeZone(b.ts, refTs, timeZone),
            predictedSolarKWH: solarRate,
            avgHomeLoadKWH: Math.floor(loadRate * 10) / 10,
            isHistory: false,
        });
    }

    const lastPeriod = periods[periods.length - 1];
    if (lastPeriod && series.length > 0) {
        const lastPt = series[series.length - 1];
        const endMs = Date.parse(lastPeriod.tsEnd);
        if (Number.isFinite(endMs) && endMs > lastPt.tsMs) {
            series.push({
                ts: lastPeriod.tsEnd,
                tsMs: endMs,
                hour: getHourInTimeZone(lastPeriod.tsEnd, refTs, timeZone),
                predictedSolarKWH: lastPt.predictedSolarKWH,
                avgHomeLoadKWH: lastPt.avgHomeLoadKWH,
                isHistory: false,
            });
        }
    }

    return series;
}

export interface PlanPricePoint {
    ts: string;
    tsMs: number;
    hour: number;
    gridChargeDollarsPerKWH: number;
    gridExportDollarsPerKWH: number;
    isHistory: boolean;
}

export function buildPlanPriceSeries(
    periods: PlanPeriod[],
    futurePrices?: PriceHistoryRes[],
    priceHistory: PriceHistoryRes[] = [],
    includeHistory: boolean = false,
    timeZone?: string
): PlanPricePoint[] {
    if (!periods || periods.length === 0) return [];
    const refTs = periods[0]?.tsStart;

    const resolvedFuture =
        futurePrices && futurePrices.length > 0
            ? futurePrices
            : reconstructFuturePricesFromPlan(periods);

    const firstFutureMs =
        resolvedFuture.length > 0
            ? new Date(resolvedFuture[0].tsHourStart).getTime()
            : new Date(periods[0].tsStart).getTime();

    const series: PlanPricePoint[] = [];

    if (includeHistory && priceHistory && priceHistory.length > 0) {
        for (const p of priceHistory) {
            const pMs = Date.parse(p.tsHourStart);
            if (Number.isFinite(pMs) && pMs < firstFutureMs) {
                series.push({
                    ts: p.tsHourStart,
                    tsMs: pMs,
                    hour: getHourInTimeZone(p.tsHourStart, refTs, timeZone),
                    gridChargeDollarsPerKWH: p.dollarsPerKWH + (p.gridUseDollarsPerKWH || 0),
                    gridExportDollarsPerKWH: p.exportDollarsPerKWH ?? p.dollarsPerKWH ?? 0,
                    isHistory: true,
                });
            }
        }
    }

    for (const p of resolvedFuture) {
        const pMs = Date.parse(p.tsHourStart);
        if (!Number.isFinite(pMs)) continue;
        series.push({
            ts: p.tsHourStart,
            tsMs: pMs,
            hour: getHourInTimeZone(p.tsHourStart, refTs, timeZone),
            gridChargeDollarsPerKWH: p.dollarsPerKWH + (p.gridUseDollarsPerKWH || 0),
            gridExportDollarsPerKWH: p.exportDollarsPerKWH ?? 0,
            isHistory: false,
        });
    }

    const lastPeriod = periods[periods.length - 1];
    if (lastPeriod && series.length > 0) {
        const lastPt = series[series.length - 1];
        const endMs = Date.parse(lastPeriod.tsEnd);
        if (Number.isFinite(endMs) && endMs > lastPt.tsMs) {
            series.push({
                ts: lastPeriod.tsEnd,
                tsMs: endMs,
                hour: getHourInTimeZone(lastPeriod.tsEnd, refTs, timeZone),
                gridChargeDollarsPerKWH: lastPt.gridChargeDollarsPerKWH,
                gridExportDollarsPerKWH: lastPt.gridExportDollarsPerKWH,
                isHistory: false,
            });
        }
    }

    return series;
}

export interface PlanSummaryStats {
    totalSolarKWH: number;
    totalLoadKWH: number;
    minImportDollars: number;
    minImportTs: string;
    maxImportDollars: number;
    maxImportTs: string;
    maxExportDollars: number;
    maxExportTs: string;
}

export function computePlanSummaryStats(
    periods: PlanPeriod[],
    futurePrices?: PriceHistoryRes[]
): PlanSummaryStats {
    let totalSolarKWH = 0;
    let totalLoadKWH = 0;

    for (const p of periods || []) {
        totalSolarKWH += p.solarKWH || 0;
        totalLoadKWH += p.loadKWH || 0;
    }

    const resolvedPrices =
        futurePrices && futurePrices.length > 0
            ? futurePrices
            : reconstructFuturePricesFromPlan(periods || []);

    let minImportDollars = Infinity;
    let minImportTs = '';
    let maxImportDollars = -Infinity;
    let maxImportTs = '';
    let maxExportDollars = -Infinity;
    let maxExportTs = '';

    for (const p of resolvedPrices) {
        const imp = p.dollarsPerKWH + (p.gridUseDollarsPerKWH || 0);
        const exp = p.exportDollarsPerKWH ?? 0;
        if (imp < minImportDollars) {
            minImportDollars = imp;
            minImportTs = p.tsHourStart;
        }
        if (imp > maxImportDollars) {
            maxImportDollars = imp;
            maxImportTs = p.tsHourStart;
        }
        if (exp > maxExportDollars) {
            maxExportDollars = exp;
            maxExportTs = p.tsHourStart;
        }
    }

    if (minImportDollars === Infinity) minImportDollars = 0;
    if (maxImportDollars === -Infinity) maxImportDollars = 0;
    if (maxExportDollars === -Infinity) maxExportDollars = 0;

    return {
        totalSolarKWH,
        totalLoadKWH,
        minImportDollars,
        minImportTs,
        maxImportDollars,
        maxImportTs,
        maxExportDollars,
        maxExportTs,
    };
}

function zoneKeyToSummaryCategory(zoneKey: string): SummaryPhaseCategory {
    switch (zoneKey) {
        case 'gridCharge':
            return 'charge';
        case 'gridExport':
            return 'export';
        case 'solarCharge':
            return 'solarCharge';
        case 'solarExport':
            return 'solarExport';
        case 'poweringHome':
            return 'load';
        case 'standby':
        default:
            return 'standby';
    }
}

export function buildPlanSummaryBeats(
    periods: PlanPeriod[],
    currencySymbol: string = '$',
    timeZone?: string
): DaySummaryBeat[] {
    if (!periods || periods.length === 0) {
        return [];
    }

    const refTs = periods[0].tsStart;

    interface RawPlanPhase {
        category: SummaryPhaseCategory;
        solarPoweredFlat: boolean;
        tsStart: string;
        tsEnd: string;
        durationHours: number;
        durationMinutes: number;
        count: number;
        startSoc: number;
        endSoc: number;
        importCostWeighted: number;
        exportCreditWeighted: number;
        representativeReason: ActionReason;
        batteryMode: BatteryMode;
        solarMode: SolarMode;
    }

    const isSamePlanPhase = (a: RawPlanPhase, b: RawPlanPhase) =>
        a.category === b.category && a.solarPoweredFlat === b.solarPoweredFlat;

    const mergeInto = (target: RawPlanPhase, next: RawPlanPhase) => {
        target.tsEnd = next.tsEnd;
        target.durationHours += next.durationHours;
        target.durationMinutes += next.durationMinutes;
        target.count += next.count;
        target.endSoc = next.endSoc;
        target.importCostWeighted += next.importCostWeighted;
        target.exportCreditWeighted += next.exportCreditWeighted;
        if (next.representativeReason === ActionReason.DischargeAtPeak) {
            target.representativeReason = ActionReason.DischargeAtPeak;
        }
    };

    const mergeAdjacentSameCategory = (phases: RawPlanPhase[]): RawPlanPhase[] => {
        const result: RawPlanPhase[] = [];
        for (const p of phases) {
            const prev = result[result.length - 1];
            if (prev && isSamePlanPhase(prev, p)) {
                mergeInto(prev, p);
            } else {
                result.push({ ...p });
            }
        }
        return result;
    };

    const periodZones = classifyPlanPeriods(periods);
    const rawPhases: RawPlanPhase[] = periods.map((p, idx) => {
        const z = periodZones[idx];
        const category = zoneKeyToSummaryCategory(z.key);
        const solarPoweredFlat =
            isSolarPoweredFlatPeriod(p) ||
            (z.key === 'poweringHome' && p.endSoc >= p.startSoc - 0.1);
        const durHours =
            p.durationHours > 0
                ? p.durationHours
                : Math.max(0, (new Date(p.tsEnd).getTime() - new Date(p.tsStart).getTime()) / 3600000);
        return {
            category,
            solarPoweredFlat,
            tsStart: p.tsStart,
            tsEnd: p.tsEnd,
            durationHours: durHours,
            durationMinutes: durHours * 60,
            count: 1,
            startSoc: p.startSoc,
            endSoc: p.endSoc,
            importCostWeighted: (p.importDollars ?? 0) * durHours,
            exportCreditWeighted: (p.exportDollars ?? 0) * durHours,
            representativeReason: p.reason,
            batteryMode: p.batteryMode,
            solarMode: p.solarMode,
        };
    });

    // 1. Coalesce adjacent same-category phases
    const coalescedPhases = mergeAdjacentSameCategory(rawPhases);

    // 2. Combine similar non-standby phases separated by short standby (<= 60 min)
    const afterStandbyBridge: RawPlanPhase[] = [];
    for (const p of coalescedPhases) {
        const prev = afterStandbyBridge[afterStandbyBridge.length - 1];
        const prevPrev = afterStandbyBridge[afterStandbyBridge.length - 2];
        if (prev && isSamePlanPhase(prev, p)) {
            mergeInto(prev, p);
        } else if (
            p.category !== 'standby' &&
            prev &&
            prev.category === 'standby' &&
            prev.durationMinutes <= 60 &&
            prevPrev &&
            isSamePlanPhase(prevPrev, p)
        ) {
            afterStandbyBridge.pop();
            mergeInto(prevPrev, p);
        } else {
            afterStandbyBridge.push({ ...p });
        }
    }

    // 3. Combine similar non-standby phases separated by a single brief (< 30 min) period
    const afterSinglePeriodBridge: RawPlanPhase[] = [];
    for (const p of afterStandbyBridge) {
        const prev = afterSinglePeriodBridge[afterSinglePeriodBridge.length - 1];
        const prevPrev = afterSinglePeriodBridge[afterSinglePeriodBridge.length - 2];
        const isSinglePeriodSeparator = prev && (prev.count === 1 || prev.durationMinutes < 30);
        if (prev && isSamePlanPhase(prev, p)) {
            mergeInto(prev, p);
        } else if (
            p.category !== 'standby' &&
            isSinglePeriodSeparator &&
            prevPrev &&
            isSamePlanPhase(prevPrev, p)
        ) {
            afterSinglePeriodBridge.pop();
            mergeInto(prevPrev, p);
        } else {
            afterSinglePeriodBridge.push({ ...p });
        }
    }

    // 4. Hide standby unless the entire horizon is standby
    const hasNonStandby = afterSinglePeriodBridge.some((p) => p.category !== 'standby');
    const nonStandbyFiltered = hasNonStandby
        ? afterSinglePeriodBridge.filter((p) => p.category !== 'standby')
        : afterSinglePeriodBridge;

    // 5. Filter out < 30 minute minor blips unless none remain
    let significantPhases = nonStandbyFiltered.filter((p) => p.durationMinutes >= 29.5);
    if (significantPhases.length === 0) {
        significantPhases = nonStandbyFiltered.length > 0 ? [nonStandbyFiltered[0]] : [rawPhases[0]];
    }

    return significantPhases.map((p) => {
        const startFormatted = formatTime(p.tsStart, refTs, timeZone);
        const endFormatted = formatTime(p.tsEnd, refTs, timeZone);
        const timeLabel =
            startFormatted && endFormatted && startFormatted !== endFormatted
                ? `${startFormatted} – ${endFormatted}`
                : startFormatted;

        const isExport = p.category === 'export' || p.category === 'solarExport';
        const avgPrice =
            p.durationHours > 0
                ? (isExport ? p.exportCreditWeighted : p.importCostWeighted) / p.durationHours
                : 0;

        return {
            category: p.category,
            headline: getSummaryBeatHeadline(
                p.category,
                {
                    reason: p.representativeReason,
                    batteryMode: p.batteryMode,
                    solarMode: p.solarMode,
                },
                true,
                p.solarPoweredFlat
            ),
            timeLabel,
            socText: formatSOCRange(p.startSoc, p.endSoc),
            priceText: formatPrice(avgPrice, currencySymbol),
        };
    });
}

interface TickTimestampIndex {
    valueToIndex: Map<unknown, number>;
    msToIndex: Map<number, number>;
    epochMs: number[];
    isSorted: boolean;
}

export interface TooltipTick {
    value?: unknown;
}

export interface SyncState {
    activeLabel?: unknown;
    activeTooltipIndex?: number | string | null;
}

function parseTimestampMs(val: unknown): number {
    if (typeof val === 'number') return val;
    if (typeof val === 'string') {
        const trimmed = val.trim();
        if (trimmed !== '' && /^-?\d+(\.\d+)?$/.test(trimmed)) {
            return Number(trimmed);
        }
        return Date.parse(trimmed);
    }
    return NaN;
}

const tickTimestampIndexCache = new WeakMap<readonly TooltipTick[], TickTimestampIndex>();

function getTickTimestampIndex(tooltipTicks: readonly TooltipTick[]): TickTimestampIndex {
    let cached = tickTimestampIndexCache.get(tooltipTicks);
    if (!cached) {
        const valueToIndex = new Map<unknown, number>();
        const msToIndex = new Map<number, number>();
        const len = tooltipTicks.length;
        const epochMs = new Array<number>(len);
        let isSorted = true;
        let prevMs = -Infinity;

        for (let i = 0; i < len; i++) {
            const val = tooltipTicks[i]?.value;
            if ((typeof val !== 'number' || !Number.isNaN(val)) && !valueToIndex.has(val)) {
                valueToIndex.set(val, i);
            }
            const ms = parseTimestampMs(val);
            epochMs[i] = ms;
            if (Number.isFinite(ms) && !msToIndex.has(ms)) {
                msToIndex.set(ms, i);
            }
            if (!Number.isFinite(ms) || ms < prevMs) {
                isSorted = false;
            } else {
                prevMs = ms;
            }
        }

        cached = { valueToIndex, msToIndex, epochMs, isSorted };
        tickTimestampIndexCache.set(tooltipTicks, cached);
    }
    return cached;
}

export function computeForecastTimeDomain(
    seriesList: readonly (readonly { tsMs?: number }[])[]
): [number, number] | undefined {
    let minMs = Infinity;
    let maxMs = -Infinity;

    for (const series of seriesList) {
        for (const pt of series) {
            if (typeof pt.tsMs === 'number' && Number.isFinite(pt.tsMs)) {
                if (pt.tsMs < minMs) minMs = pt.tsMs;
                if (pt.tsMs > maxMs) maxMs = pt.tsMs;
            }
        }
    }

    if (!Number.isFinite(minMs) || !Number.isFinite(maxMs)) {
        return undefined;
    }
    if (minMs === maxMs) {
        return [minMs, maxMs + 3600000];
    }
    return [minMs, maxMs];
}

function getLocalHourMinute(
    epochMs: number,
    timeZone?: string,
    fallbackOffsetMinutes?: number | null
): { hour: number; minute: number } {
    const d = new Date(epochMs);
    if (timeZone) {
        const parts = getWallClockPartsInTimeZone(d, timeZone);
        if (parts) {
            return { hour: parts.hour, minute: parts.minute };
        }
    }
    if (fallbackOffsetMinutes !== null && fallbackOffsetMinutes !== undefined) {
        const shifted = new Date(epochMs + fallbackOffsetMinutes * 60000);
        return { hour: shifted.getUTCHours(), minute: shifted.getUTCMinutes() };
    }
    return { hour: d.getHours(), minute: d.getMinutes() };
}

export function buildForecastTimeTicks(
    minMs: number,
    maxMs: number,
    isMobile: boolean,
    referenceTs?: string,
    timeZone?: string
): number[] {
    if (!Number.isFinite(minMs) || !Number.isFinite(maxMs) || maxMs <= minMs) {
        return [];
    }

    const quarterHourMs = 15 * 60 * 1000;
    const hourMs = 3600000;
    const spanHours = (maxMs - minMs) / hourMs;
    let stepHours: number;
    if (spanHours <= 6) {
        stepHours = 1;
    } else if (spanHours <= 12) {
        stepHours = isMobile ? 3 : 2;
    } else {
        stepHours = isMobile
            ? (spanHours > 30 ? 8 : 6)
            : (spanHours > 30 ? 4 : 2);
    }

    // Prefer IANA timeZone (DST-aware) over a fixed referenceTs offset.
    const fallbackOffset = timeZone ? null : extractOffsetMinutes(referenceTs);
    const firstStep = Math.ceil(minMs / quarterHourMs) * quarterHourMs;
    const ticks: number[] = [];
    let lastTickHour: number | null = null;
    let lastTickMs = -Infinity;

    for (let t = firstStep; t <= maxMs; t += quarterHourMs) {
        const { hour, minute } = getLocalHourMinute(t, timeZone, fallbackOffset);
        if (minute !== 0 || hour % stepHours !== 0) continue;
        // Avoid duplicate labels when DST fall-back repeats the same wall-clock hour.
        if (lastTickHour === hour && t - lastTickMs <= hourMs) continue;
        ticks.push(t);
        lastTickHour = hour;
        lastTickMs = t;
    }

    return ticks;
}

export function syncByTimestamp(tooltipTicks: readonly TooltipTick[], syncState: SyncState | null | undefined): number {
    if (!tooltipTicks || tooltipTicks.length === 0) return -1;
    const activeLabel = syncState?.activeLabel;
    if (activeLabel !== undefined && activeLabel !== null) {
        const index = getTickTimestampIndex(tooltipTicks);
        if (typeof activeLabel !== 'number' || !Number.isNaN(activeLabel)) {
            const exactIdx = index.valueToIndex.get(activeLabel);
            if (exactIdx !== undefined) return exactIdx;
        }
        const targetMs = parseTimestampMs(activeLabel);
        if (Number.isFinite(targetMs)) {
            const exactMsIdx = index.msToIndex.get(targetMs);
            if (exactMsIdx !== undefined) return exactMsIdx;
            const { epochMs, isSorted } = index;
            if (isSorted) {
                let lo = 0;
                let hi = epochMs.length - 1;
                let bestIdx = 0;
                while (lo <= hi) {
                    const mid = (lo + hi) >>> 1;
                    if (epochMs[mid] <= targetMs) {
                        bestIdx = mid;
                        lo = mid + 1;
                    } else {
                        hi = mid - 1;
                    }
                }
                return bestIdx;
            }
            let bestIdx = 0;
            for (let i = 0; i < epochMs.length; i++) {
                const tickMs = epochMs[i];
                if (Number.isFinite(tickMs) && tickMs <= targetMs) {
                    bestIdx = i;
                }
            }
            return bestIdx;
        }
    }
    const idx = syncState?.activeTooltipIndex;
    if (typeof idx === 'number') return idx;
    if (typeof idx === 'string' && idx !== '' && !isNaN(Number(idx))) return Number(idx);
    return -1;
}

