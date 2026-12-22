import { describe, it, expect, vi } from 'vitest';
import {
    getBatteryModeLabel,
    getBatteryPillLabel,
    getActionTitle,
    formatSOCRange,
    hasSolarActivity,
    buildDaySummary,
    formatPrice,
    formatCurrency,
    gridChargeCost,
    getReasonText,
    formatTime,
    extractOffsetMinutes,
    formatTimeInOffset,
    getActionTimestamp,
    isZeroTime,
    formatHour12,
    getCurrencySymbol,
    getPlanStatusSubvalue,
    getActionLoadSubType,
    getWallClockPartsInTimeZone,
    getDateInTimeZone,
    getSiteTodayDate,
    getHourInTimeZone,
    type ActionSummary
} from './dashboardUtils';
import { BatteryMode, SolarMode, ActionReason, type Action } from '../api';

describe('dashboardUtils', () => {
    describe('getCurrencySymbol', () => {
        it('returns £ for octopus', () => {
            expect(getCurrencySymbol('octopus')).toBe('£');
        });
        it('returns $ for comed, tesla, empty, or undefined', () => {
            expect(getCurrencySymbol('comed')).toBe('$');
            expect(getCurrencySymbol('')).toBe('$');
            expect(getCurrencySymbol(null)).toBe('$');
            expect(getCurrencySymbol(undefined)).toBe('$');
        });
    });

    describe('getBatteryModeLabel', () => {
        it('returns correct label for standby', () => {
            expect(getBatteryModeLabel(BatteryMode.Standby)).toBe('Hold Battery');
        });
        it('returns Unknown for invalid mode', () => {
            expect(getBatteryModeLabel(999)).toBe('Unknown');
        });
    });

    describe('formatPrice', () => {
        it('formats dollars to price string', () => {
            expect(formatPrice(0.1234)).toBe('$ 0.123/kWh');
        });
        it('formats with custom currency symbol', () => {
            expect(formatPrice(0.1234, '£')).toBe('£ 0.123/kWh');
        });
    });

    describe('formatCurrency', () => {
        it('formats positive amount', () => {
            expect(formatCurrency(10.5)).toBe('$ 10.50');
        });
        it('formats negative amount', () => {
            expect(formatCurrency(-5.25)).toBe('- $ 5.25');
        });
        it('formats with forceSign', () => {
            expect(formatCurrency(3.21, true)).toBe('+ $ 3.21');
        });
        it('formats with custom currency symbol', () => {
            expect(formatCurrency(10.5, false, '£')).toBe('£ 10.50');
            expect(formatCurrency(-5.25, false, '£')).toBe('- £ 5.25');
            expect(formatCurrency(3.21, true, '£')).toBe('+ £ 3.21');
        });
        it('does not format values that round to zero as negative', () => {
            expect(formatCurrency(-0.001)).toBe('$ 0.00');
            expect(formatCurrency(-0.004)).toBe('$ 0.00');
            expect(formatCurrency(-0.001, true)).toBe('+ $ 0.00');
            expect(formatCurrency(-0)).toBe('$ 0.00');
            expect(formatCurrency(-0.005)).toBe('- $ 0.01');
        });
    });

    describe('gridChargeCost', () => {
        it('sums base price and grid use adder', () => {
            expect(gridChargeCost({ dollarsPerKWH: 0.1, gridUseDollarsPerKWH: 0.05 })).toBeCloseTo(0.15);
        });
        it('handles missing grid use adder', () => {
            expect(gridChargeCost({ dollarsPerKWH: 0.2 })).toBeCloseTo(0.2);
        });
    });

    describe('getReasonText', () => {
        const baseAction: Action = {
            description: 'Fallback',
            timestamp: '',
            batteryMode: BatteryMode.Standby,
            solarMode: SolarMode.NoExport
        };

        it('returns description if no reason is present', () => {
            expect(getReasonText(baseAction)).toBe('Fallback');
        });

        it('handles SufficientBattery', () => {
             const action = { ...baseAction, reason: ActionReason.SufficientBattery };
             expect(getReasonText(action)).toContain('battery has enough stored energy');
        });

        it('handles SufficientBatteryTillCharge with prices and savings', () => {
            const action = {
                ...baseAction,
                reason: ActionReason.SufficientBatteryTillCharge,
                deficitAt: '2026-05-20T19:24:00-05:00',
                currentPrice: { dollarsPerKWH: 0.15, gridUseDollarsPerKWH: 0, tsStart: '', tsEnd: '' },
                futurePrice: { dollarsPerKWH: 0.05, gridUseDollarsPerKWH: 0, tsStart: '', tsEnd: '' }
            };
            const text = getReasonText(action);
            expect(text).toContain('If we rely on the battery, it would deplete');
            expect(text).toContain('cheaper charging window is coming up');
            expect(text).toContain('$ 0.050');
            expect(text).toContain('$ 0.150');
            expect(text).toContain('savings: $ 0.100/kWh.');
        });

        it('handles SufficientBatteryTillCharge with custom currency symbol', () => {
            const action = {
                ...baseAction,
                reason: ActionReason.SufficientBatteryTillCharge,
                deficitAt: '2026-05-20T19:24:00-05:00',
                currentPrice: { dollarsPerKWH: 0.15, gridUseDollarsPerKWH: 0, tsStart: '', tsEnd: '' },
                futurePrice: { dollarsPerKWH: 0.05, gridUseDollarsPerKWH: 0, tsStart: '', tsEnd: '' }
            };
            const text = getReasonText(action, '£');
            expect(text).toContain('£ 0.050');
            expect(text).toContain('£ 0.150');
            expect(text).toContain('savings: £ 0.100/kWh.');
        });

        it('handles SufficientBatteryTillCharge with identical prices or less than 1 cent margin', () => {
            const action1 = {
                ...baseAction,
                reason: ActionReason.SufficientBatteryTillCharge,
                deficitAt: '2026-05-20T19:24:00-05:00',
                currentPrice: { dollarsPerKWH: 0.055, gridUseDollarsPerKWH: 0, tsStart: '', tsEnd: '' },
                futurePrice: { dollarsPerKWH: 0.055, gridUseDollarsPerKWH: 0, tsStart: '', tsEnd: '' }
            };
            const text1 = getReasonText(action1);
            expect(text1).toContain('charging window with the same price is coming up');
            expect(text1).toContain('waiting to refill it during that window');
            expect(text1).not.toContain('savings:');

            const action2 = {
                ...baseAction,
                reason: ActionReason.SufficientBatteryTillCharge,
                deficitAt: '2026-05-20T19:24:00-05:00',
                currentPrice: { dollarsPerKWH: 0.060, gridUseDollarsPerKWH: 0, tsStart: '', tsEnd: '' },
                futurePrice: { dollarsPerKWH: 0.055, gridUseDollarsPerKWH: 0, tsStart: '', tsEnd: '' }
            };
            const text2 = getReasonText(action2);
            expect(text2).toContain('charging window with the same price is coming up');
            expect(text2).toContain('waiting to refill it during that window');
            expect(text2).not.toContain('savings:');
        });

        it('handles DeficitCharge with prices and savings', () => {
            const action = {
                ...baseAction,
                reason: ActionReason.DeficitCharge,
                currentPrice: { dollarsPerKWH: 0.1, gridUseDollarsPerKWH: 0, tsStart: '', tsEnd: '' },
                futurePrice: { dollarsPerKWH: 0.5, gridUseDollarsPerKWH: 0, tsStart: '', tsEnd: '' }
            };
            const text = getReasonText(action);
            expect(text).toContain('Charging now');
            expect(text).toContain('$ 0.100');
            expect(text).toContain('savings: $ 0.400/kWh.');
        });

        it('handles DeficitCharge with identical prices or less than 1 cent margin', () => {
            const action1 = {
                ...baseAction,
                reason: ActionReason.DeficitCharge,
                currentPrice: { dollarsPerKWH: 0.055, gridUseDollarsPerKWH: 0, tsStart: '', tsEnd: '' },
                futurePrice: { dollarsPerKWH: 0.055, gridUseDollarsPerKWH: 0, tsStart: '', tsEnd: '' }
            };
            const text1 = getReasonText(action1);
            expect(text1).toContain('same price as');
            expect(text1).not.toContain('cheaper than');
            expect(text1).not.toContain('savings:');

            const action2 = {
                ...baseAction,
                reason: ActionReason.DeficitCharge,
                currentPrice: { dollarsPerKWH: 0.055, gridUseDollarsPerKWH: 0, tsStart: '', tsEnd: '' },
                futurePrice: { dollarsPerKWH: 0.060, gridUseDollarsPerKWH: 0, tsStart: '', tsEnd: '' }
            };
            const text2 = getReasonText(action2);
            expect(text2).toContain('same price as');
            expect(text2).not.toContain('cheaper than');
            expect(text2).not.toContain('savings:');
        });

        it('handles PreventSolarCurtailment', () => {
            const action = { ...baseAction, reason: ActionReason.PreventSolarCurtailment };
            expect(getReasonText(action)).toContain('exceed battery capacity');
        });

        it('handles HoldSimilarPrice', () => {
            const action = {
                ...baseAction,
                reason: ActionReason.HoldSimilarPrice,
                currentPrice: { dollarsPerKWH: 0.21, gridUseDollarsPerKWH: 0, tsStart: '', tsEnd: '' }
            };
            const text = getReasonText(action);
            expect(text).toContain('Current electricity price ($ 0.210/kWh) is comparable to the expected export credit');
            expect(text).toContain('export surplus solar to the grid');
        });

        it('handles GridUnavailable', () => {
            const action = { ...baseAction, reason: ActionReason.GridUnavailable };
            expect(getReasonText(action)).toContain('Grid is currently unavailable');
        });

        it('handles VPPActive', () => {
            const action = { ...baseAction, reason: ActionReason.VPPActive };
            expect(getReasonText(action)).toContain('Virtual Power Plant (VPP) event is currently active');
        });

        it('handles VPPPrep', () => {
            const action = {
                ...baseAction,
                reason: ActionReason.VPPPrep,
                currentPrice: { dollarsPerKWH: 0.08, gridUseDollarsPerKWH: 0.02, tsStart: '', tsEnd: '' },
                futurePrice: { dollarsPerKWH: 0.25, gridUseDollarsPerKWH: 0.05, tsStart: '', tsEnd: '' }
            };
            const text = getReasonText(action);
            expect(text).toContain('Preparing for upcoming Virtual Power Plant (VPP) event.');
            expect(text).toContain('Charging the battery now at $ 0.100/kWh is cheaper than charging later before the event at $ 0.300/kWh');
        });

        it('handles DeficitSaveForPeak with valid deficitAt', () => {
            const action = {
                ...baseAction,
                reason: ActionReason.DeficitSaveForPeak,
                deficitAt: '2026-06-16T08:33:00Z',
                currentPrice: { dollarsPerKWH: 0.05, gridUseDollarsPerKWH: 0, tsStart: '', tsEnd: '' },
                futurePrice: { dollarsPerKWH: 0.10, gridUseDollarsPerKWH: 0, tsStart: '', tsEnd: '' }
            };
            const text = getReasonText(action);
            expect(text).toContain('If we rely on the battery, it would deplete around');
            expect(text).toContain('Since electricity prices now ($ 0.050/kWh) are cheap');
        });

        it('handles DeficitSaveForPeak falling back to hitBufferedDeficitAt when deficitAt is zero', () => {
            const action = {
                ...baseAction,
                reason: ActionReason.DeficitSaveForPeak,
                deficitAt: '0001-01-01T00:00:00Z',
                hitBufferedDeficitAt: '2026-06-16T08:33:00Z',
                currentPrice: { dollarsPerKWH: 0.05, gridUseDollarsPerKWH: 0, tsStart: '', tsEnd: '' },
                futurePrice: { dollarsPerKWH: 0.10, gridUseDollarsPerKWH: 0, tsStart: '', tsEnd: '' }
            };
            const text = getReasonText(action);
            expect(text).toContain('If we rely on the battery, it would deplete around');
            expect(text).toContain('Since electricity prices now ($ 0.050/kWh) are cheap');
        });

        it('handles DeficitSaveForPeak with no depletion message when all deficit times are zero', () => {
            const action = {
                ...baseAction,
                reason: ActionReason.DeficitSaveForPeak,
                deficitAt: '0001-01-01T00:00:00Z',
                hitThresholdDeficitAt: '0001-01-01T00:00:00Z',
                hitBufferedDeficitAt: '0001-01-01T00:00:00Z',
                currentPrice: { dollarsPerKWH: 0.05, gridUseDollarsPerKWH: 0, tsStart: '', tsEnd: '' },
                futurePrice: { dollarsPerKWH: 0.10, gridUseDollarsPerKWH: 0, tsStart: '', tsEnd: '' }
            };
            const text = getReasonText(action);
            expect(text).not.toContain('If we rely on the battery, it would deplete');
            expect(text).toContain('Since electricity prices now ($ 0.050/kWh) are cheap');
        });


        it('handles WaitingToCharge with significant savings', () => {
            const action = {
                ...baseAction,
                reason: ActionReason.WaitingToCharge,
                currentPrice: { dollarsPerKWH: 0.15, gridUseDollarsPerKWH: 0, tsStart: '', tsEnd: '' },
                futurePrice: { dollarsPerKWH: 0.05, gridUseDollarsPerKWH: 0, tsStart: '', tsEnd: '' }
            };
            const text = getReasonText(action);
            expect(text).toContain('A cheaper charging window is coming up');
            expect(text).toContain('savings: $ 0.100/kWh.');
        });

        it('handles WaitingToCharge with < $0.01 savings', () => {
            const action = {
                ...baseAction,
                reason: ActionReason.WaitingToCharge,
                currentPrice: { dollarsPerKWH: 0.092, gridUseDollarsPerKWH: 0, tsStart: '', tsEnd: '' },
                futurePrice: { dollarsPerKWH: 0.091, gridUseDollarsPerKWH: 0, tsStart: '', tsEnd: '' }
            };
            const text = getReasonText(action);
            expect(text).toContain('A charging window is coming up which is similar in price or cheaper than now');
            expect(text).not.toContain('savings:');
            expect(text).not.toContain('$ 0.091');
            expect(text).not.toContain('$ 0.092');
        });

        it('appends NoExport suffix for arbitrage', () => {
            const action = {
                ...baseAction,
                reason: ActionReason.ArbitrageChargeSave,
                solarMode: SolarMode.NoExport,
                currentPrice: { dollarsPerKWH: -0.05, gridUseDollarsPerKWH: 0, tsStart: '', tsEnd: '' }
            };
            expect(getReasonText(action)).toContain('Disabled solar export');
        });

        it('distinguishes between solar and battery export in ArbitrageChargeExport and ArbitrageHoldExport', () => {
            const basePeriod = {
                tsStart: '2026-05-20T10:00:00Z',
                tsEnd: '2026-05-20T11:00:00Z',
                durationHours: 1,
                importDollars: 0.20,
                exportDollars: 0.10,
                batteryMode: BatteryMode.ChargeAny,
                solarMode: SolarMode.NoExport,
                reason: ActionReason.ArbitrageChargeExport,
                startSoc: 50,
                endSoc: 60,
                gridImportKWH: 5,
                gridExportKWH: 0,
                costDollars: 1.0,
            };
            const basePlan = {
                tsCreated: '2026-05-20T10:00:00Z',
                horizonHours: 24,
                totalProjectedCost: 1.0,
                totalExportCredits: 0.5,
                netEconomicBenefit: 0.5,
            };

            const chargeSolarExportAction: Action = {
                ...baseAction,
                reason: ActionReason.ArbitrageChargeExport,
                batteryMode: BatteryMode.ChargeAny,
                currentPrice: { dollarsPerKWH: 0.208, gridUseDollarsPerKWH: 0, tsStart: '', tsEnd: '' },
                futurePrice: { dollarsPerKWH: 0.300, gridUseDollarsPerKWH: 0, tsStart: '', tsEnd: '' },
                plan: {
                    ...basePlan,
                    periods: [
                        { ...basePeriod, batteryMode: BatteryMode.ChargeAny },
                        { ...basePeriod, batteryMode: BatteryMode.Load, solarMode: SolarMode.Export },
                    ],
                },
            };
            expect(getReasonText(chargeSolarExportAction)).toContain(
                'Charging the battery cheaply now to cover home load during the peak, allowing us to export maximum solar to the grid at higher rates.'
            );

            const chargeBatteryExportAction: Action = {
                ...chargeSolarExportAction,
                plan: {
                    ...basePlan,
                    periods: [
                        { ...basePeriod, batteryMode: BatteryMode.ChargeAny },
                        { ...basePeriod, batteryMode: BatteryMode.ChargeAny },
                        { ...basePeriod, batteryMode: BatteryMode.Export, solarMode: SolarMode.Export },
                    ],
                },
            };
            expect(getReasonText(chargeBatteryExportAction)).toContain(
                'Charging the battery cheaply now so we can export stored energy to the grid at higher rates during the peak.'
            );

            // Battery export after a separate future charge episode should not count for the current episode
            const chargeLaterEpisodeExportAction: Action = {
                ...chargeSolarExportAction,
                plan: {
                    ...basePlan,
                    periods: [
                        { ...basePeriod, batteryMode: BatteryMode.ChargeAny },
                        { ...basePeriod, batteryMode: BatteryMode.Load, solarMode: SolarMode.Export },
                        { ...basePeriod, batteryMode: BatteryMode.ChargeAny },
                        { ...basePeriod, batteryMode: BatteryMode.Export },
                    ],
                },
            };
            expect(getReasonText(chargeLaterEpisodeExportAction)).toContain(
                'Charging the battery cheaply now to cover home load during the peak, allowing us to export maximum solar to the grid at higher rates.'
            );

            const holdSolarExportAction: Action = {
                ...baseAction,
                reason: ActionReason.ArbitrageHoldExport,
                batteryMode: BatteryMode.Standby,
                currentPrice: { dollarsPerKWH: 0.15, gridUseDollarsPerKWH: 0, tsStart: '', tsEnd: '' },
                futurePrice: { dollarsPerKWH: 0.35, gridUseDollarsPerKWH: 0, tsStart: '', tsEnd: '' },
                plan: {
                    ...basePlan,
                    periods: [
                        { ...basePeriod, batteryMode: BatteryMode.Standby },
                        { ...basePeriod, batteryMode: BatteryMode.Load, solarMode: SolarMode.Export },
                    ],
                },
            };
            expect(getReasonText(holdSolarExportAction)).toContain(
                'Keeping the battery in standby to preserve stored energy, allowing maximum solar export to the grid during the peak period.'
            );

            const holdBatteryExportAction: Action = {
                ...holdSolarExportAction,
                plan: {
                    ...basePlan,
                    periods: [
                        { ...basePeriod, batteryMode: BatteryMode.Standby },
                        { ...basePeriod, batteryMode: BatteryMode.Export },
                    ],
                },
            };
            expect(getReasonText(holdBatteryExportAction)).toContain(
                'Keeping the battery in standby to preserve stored energy so we can export it to the grid during the peak period.'
            );
        });

        it('explains EV charging standby correctly', () => {
            const action = {
                ...baseAction,
                reason: ActionReason.EVChargingStandby,
            };
            const text = getReasonText(action);
            expect(text).toContain('EV charging detected');
            expect(text).toContain('preserving battery reserves');
        });

        it('explains DirectExport correctly', () => {
            const actionSolar = {
                ...baseAction,
                batteryMode: BatteryMode.Load,
                solarMode: SolarMode.Export,
                reason: ActionReason.DirectExport,
                currentPrice: { dollarsPerKWH: 0.35, gridUseDollarsPerKWH: 0.05, tsStart: '', tsEnd: '' },
            };
            const textSolar = getReasonText(actionSolar);
            expect(textSolar).toContain('High solar export credit window active');
            expect(textSolar).toContain('Powering the home from the battery');
            expect(textSolar).toContain('$ 0.400/kWh');

            const actionStandby = {
                ...baseAction,
                batteryMode: BatteryMode.Standby,
                reason: ActionReason.DirectExport,
                currentPrice: { dollarsPerKWH: 0.35, gridUseDollarsPerKWH: 0.05, tsStart: '', tsEnd: '' },
            };
            const textStandby = getReasonText(actionStandby);
            expect(textStandby).toContain('High electricity price window active');
            expect(textStandby).toContain('Holding remaining battery energy in standby');
            expect(textStandby).toContain('defend against peak grid imports');

            const actionBatteryExport = {
                ...baseAction,
                batteryMode: BatteryMode.Export,
                solarMode: SolarMode.Export,
                reason: ActionReason.DirectExport,
                currentPrice: { dollarsPerKWH: 0.50, gridUseDollarsPerKWH: 0, tsStart: '', tsEnd: '' },
            };
            const textBatteryExport = getReasonText(actionBatteryExport);
            expect(textBatteryExport).toContain('Discharging battery and exporting solar to the grid');
        });

        it('handles BatteryAtReserve with and without abnormal usage', () => {
            const standardReserve = {
                ...baseAction,
                reason: ActionReason.BatteryAtReserve,
                batteryMode: BatteryMode.Load,
            };
            expect(getReasonText(standardReserve)).toContain('Using remaining energy because standby is not meaningful');

            const normalReserveWithUsage = {
                ...baseAction,
                reason: ActionReason.BatteryAtReserve,
                batteryMode: BatteryMode.Load,
                recentHomeUsageAbnormal: false,
                recentHomeUsageKWH: 2.5,
                q3HomeUsageKWH: 2.0,
            };
            expect(getReasonText(normalReserveWithUsage)).toContain('Using remaining energy because standby is not meaningful');

            const abnormalReserve = {
                ...baseAction,
                reason: ActionReason.BatteryAtReserve,
                batteryMode: BatteryMode.Load,
                recentHomeUsageAbnormal: true,
                recentHomeUsageKWH: 7.5,
                q3HomeUsageKWH: 2.7,
            };
            const abnormalText = getReasonText(abnormalReserve);
            expect(abnormalText).toContain('Recent home usage (7.5 kWh) was well above your normal usage (2.7 kWh)');
            expect(abnormalText).toContain('depleting the reserve buffer');
        });

        it('appends plan.note.description when present', () => {
            const actionWithNote = {
                ...baseAction,
                reason: ActionReason.BatteryAtReserve,
                batteryMode: BatteryMode.Load,
                plan: {
                    tsCreated: '2026-11-30T15:00:00Z',
                    horizonHours: 24,
                    note: {
                        kind: 'skippedPeakCharge' as const,
                        cause: 'wear' as const,
                        summary: "No 12 PM peak pre-charge — savings don't outweigh losses & wear",
                        description: "Grid pre-charge for the 12–8 PM peak isn't scheduled because estimated savings don't outweigh efficiency losses and battery wear under your Balanced profile.",
                    },
                },
            };
            expect(getReasonText(actionWithNote)).toContain("Grid pre-charge for the 12–8 PM peak isn't scheduled");

            const abnormalWithNote = {
                ...actionWithNote,
                recentHomeUsageAbnormal: true,
                recentHomeUsageKWH: 7.5,
                q3HomeUsageKWH: 2.7,
            };
            expect(getReasonText(abnormalWithNote)).not.toContain("Grid pre-charge for the 12–8 PM peak");
        });
    });

    describe('formatTime & offset helpers', () => {
        it('extracts offset minutes correctly', () => {
            expect(extractOffsetMinutes('2026-07-21T20:39:04-05:00')).toBe(-300);
            expect(extractOffsetMinutes('2026-07-21T20:39:04+02:00')).toBe(120);
            expect(extractOffsetMinutes('2026-07-21T20:39:04Z')).toBeNull();
            expect(extractOffsetMinutes('')).toBeNull();
        });

        it('formats ISO string with explicit offset minutes', () => {
            expect(formatTimeInOffset('2026-07-22T01:39:04Z', -300)).toBe('8:39 PM');
            expect(formatTimeInOffset('2026-07-22T14:30:00Z', 120)).toBe('4:30 PM');
            expect(formatTimeInOffset('2026-07-22T05:05:00Z', -300)).toBe('12:05 AM');
        });

        it('formatTime uses offset embedded in timestamp or reference timestamp', () => {
            expect(formatTime('2026-07-21T20:39:04-05:00')).toBe('8:39 PM');
            expect(formatTime('2026-07-22T01:39:04Z', '2026-07-21T20:39:04-05:00')).toBe('8:39 PM');
            expect(formatTime('')).toBe('');
        });

        it('formatTime and timezone helpers convert UTC timestamps using site IANA timeZone', () => {
            expect(formatTime('2026-11-09T16:23:00Z', undefined, 'America/Los_Angeles')).toBe('8:23 AM');
            expect(getHourInTimeZone('2026-11-09T16:23:00Z', undefined, 'America/Los_Angeles')).toBe(8);

            const laStart = getDateInTimeZone(2026, 10, 9, 0, 0, 0, 0, 'America/Los_Angeles');
            const laEnd = getDateInTimeZone(2026, 10, 9, 23, 59, 59, 999, 'America/Los_Angeles');
            expect(laStart.toISOString()).toBe('2026-11-09T08:00:00.000Z');
            expect(laEnd.toISOString()).toBe('2026-11-10T07:59:59.999Z');

            // 2026-11-10T02:30:00Z is still Nov 9 (6:30 PM PST) in America/Los_Angeles
            const siteToday = getSiteTodayDate('America/Los_Angeles', new Date('2026-11-10T02:30:00Z'));
            expect(siteToday.getFullYear()).toBe(2026);
            expect(siteToday.getMonth()).toBe(10);
            expect(siteToday.getDate()).toBe(9);
        });

        it('preserves spring-forward and fall-back DST offsets in getWallClockPartsInTimeZone and getDateInTimeZone', () => {
            // Spring forward in America/Los_Angeles on 2026-03-08 (2:00 AM PST -> 3:00 AM PDT)
            const beforeSpring = getDateInTimeZone(2026, 2, 8, 1, 30, 0, 0, 'America/Los_Angeles');
            const afterSpring = getDateInTimeZone(2026, 2, 8, 3, 30, 0, 0, 'America/Los_Angeles');
            expect(beforeSpring.toISOString()).toBe('2026-03-08T09:30:00.000Z');
            expect(afterSpring.toISOString()).toBe('2026-03-08T10:30:00.000Z');
            expect(getWallClockPartsInTimeZone(beforeSpring, 'America/Los_Angeles')).toEqual({
                year: 2026,
                month: 3,
                day: 8,
                hour: 1,
                minute: 30,
                second: 0,
            });
            expect(getWallClockPartsInTimeZone(afterSpring, 'America/Los_Angeles')).toEqual({
                year: 2026,
                month: 3,
                day: 8,
                hour: 3,
                minute: 30,
                second: 0,
            });

            // Fall back in America/Los_Angeles on 2026-11-01 (2:00 AM PDT -> 1:00 AM PST)
            const beforeFall = getDateInTimeZone(2026, 10, 1, 0, 30, 0, 0, 'America/Los_Angeles');
            const afterFall = getDateInTimeZone(2026, 10, 1, 2, 30, 0, 0, 'America/Los_Angeles');
            expect(beforeFall.toISOString()).toBe('2026-11-01T07:30:00.000Z');
            expect(afterFall.toISOString()).toBe('2026-11-01T10:30:00.000Z');
        });

        it('returns null for empty or invalid timezones and Invalid Date without throwing', () => {
            const validDate = new Date('2026-07-22T12:00:00Z');
            expect(getWallClockPartsInTimeZone(validDate, '')).toBeNull();
            expect(getWallClockPartsInTimeZone(validDate, undefined)).toBeNull();
            expect(getWallClockPartsInTimeZone(validDate, 'Invalid/Not_A_Zone')).toBeNull();
            expect(getWallClockPartsInTimeZone(new Date('invalid'), 'America/Los_Angeles')).toBeNull();

            const fallbackDate = getDateInTimeZone(2026, 6, 22, 12, 0, 0, 0, 'Invalid/Not_A_Zone');
            expect(fallbackDate.getTime()).toBe(new Date(2026, 6, 22, 12, 0, 0, 0).getTime());
        });

        it('reuses cached Intl.DateTimeFormat per valid IANA timezone and evicts oldest beyond 64 entries', () => {
            const dtfSpy = vi.spyOn(Intl, 'DateTimeFormat');
            try {
                const sampleDate = new Date('2026-07-22T12:00:00Z');
                expect(getWallClockPartsInTimeZone(sampleDate, 'Pacific/Auckland')).not.toBeNull();
                expect(getWallClockPartsInTimeZone(new Date('2026-01-15T12:00:00Z'), 'Pacific/Auckland')).not.toBeNull();
                expect(getHourInTimeZone('2026-07-22T12:00:00Z', undefined, 'Pacific/Auckland')).toBe(0);
                expect(dtfSpy).toHaveBeenCalledTimes(1);

                // Invalid timezone throws inside Intl.DateTimeFormat and must not be cached
                expect(getWallClockPartsInTimeZone(sampleDate, 'Bad/Zone_1')).toBeNull();
                expect(getWallClockPartsInTimeZone(sampleDate, 'Pacific/Auckland')).not.toBeNull();
                expect(dtfSpy).toHaveBeenCalledTimes(2);

                // Verify bounded 64-entry FIFO eviction
                dtfSpy.mockClear();
                const allZones = Intl.supportedValuesOf('timeZone').filter(
                    (z) => z !== 'Pacific/Auckland' && z !== 'America/Los_Angeles'
                );
                const firstInserted = allZones[0];
                const secondInserted = allZones[1];
                for (let i = 0; i < 64; i++) {
                    expect(getWallClockPartsInTimeZone(sampleDate, allZones[i])).not.toBeNull();
                }
                expect(dtfSpy).toHaveBeenCalledTimes(64);

                // Second inserted entry is still in cache
                dtfSpy.mockClear();
                expect(getWallClockPartsInTimeZone(sampleDate, secondInserted)).not.toBeNull();
                expect(dtfSpy).toHaveBeenCalledTimes(0);

                // Inserting a 65th distinct entry evicts firstInserted (the oldest entry)
                expect(getWallClockPartsInTimeZone(sampleDate, allZones[64])).not.toBeNull();
                expect(dtfSpy).toHaveBeenCalledTimes(1);

                dtfSpy.mockClear();
                expect(getWallClockPartsInTimeZone(sampleDate, firstInserted)).not.toBeNull();
                expect(dtfSpy).toHaveBeenCalledTimes(1);
            } finally {
                dtfSpy.mockRestore();
            }
        });

        it('ignores zero systemTimestamp (0001-01-01) and falls back to systemStatus timestamp offset', () => {
            const action: Action = {
                timestamp: '2026-07-22T04:09:26.947167547Z',
                systemTimestamp: '0001-01-01T00:00:00Z',
                batteryMode: 1,
                solarMode: 2,
                description: 'test',
                systemStatus: {
                    timestamp: '2026-07-22T00:09:26.947167547-04:00'
                }
            };
            const refTs = (action.systemTimestamp && !isZeroTime(action.systemTimestamp)) ? action.systemTimestamp : action.systemStatus?.timestamp;
            const targetTs = getActionTimestamp(action);
            expect(targetTs).toBe('2026-07-22T04:09:26.947167547Z');
            expect(formatTime(targetTs, refTs)).toBe('12:09 AM');
        });
    });

    describe('formatHour12', () => {
        it('formats midnight and midday correctly', () => {
            expect(formatHour12(0)).toBe('12 AM');
            expect(formatHour12(12)).toBe('12 PM');
        });

        it('formats morning and evening hours in 12-hour time without leading zeros or :00 minutes', () => {
            expect(formatHour12(7)).toBe('7 AM');
            expect(formatHour12(13)).toBe('1 PM');
            expect(formatHour12(20)).toBe('8 PM');
            expect(formatHour12(23)).toBe('11 PM');
        });
    });

    describe('getPlanStatusSubvalue', () => {
        it('formats low rate price with currency symbol', () => {
            const action: Action = {
                description: 'test',
                timestamp: '2026-07-22T04:00:00Z',
                batteryMode: BatteryMode.ChargeAny,
                solarMode: SolarMode.NoExport,
                currentPrice: {
                    tsStart: '2026-07-22T04:00:00Z',
                    tsEnd: '2026-07-22T05:00:00Z',
                    dollarsPerKWH: 0.05,
                    gridUseDollarsPerKWH: 0
                },
                plan: {
                    tsCreated: '2026-07-22T04:00:00Z',
                    horizonHours: 2,
                    totalProjectedCost: 0,
                    totalExportCredits: 0,
                    netEconomicBenefit: 0,
                    periods: [
                        {
                            tsStart: '2026-07-22T04:00:00Z',
                            tsEnd: '2026-07-22T06:00:00Z',
                            durationHours: 2,
                            importDollars: 0.05,
                            batteryMode: BatteryMode.ChargeAny,
                            solarMode: SolarMode.NoExport,
                            reason: ActionReason.AlwaysChargeBelowThreshold,
                            startSoc: 50,
                            endSoc: 100,
                            gridImportKWH: 10,
                            gridExportKWH: 0,
                            costDollars: 0.5
                        }
                    ]
                }
            };
            expect(getPlanStatusSubvalue(action, undefined, '£')).toContain('• Low rate (£0.050/kWh)');
        });

        it('returns null when holding reserve in standby with no specific upcoming transition', () => {
            const action: Action = {
                description: 'test',
                timestamp: '2026-07-22T04:00:00Z',
                batteryMode: BatteryMode.Load,
                solarMode: SolarMode.Any,
                reason: ActionReason.BatteryAtReserve,
                plan: {
                    tsCreated: '2026-07-22T04:00:00Z',
                    horizonHours: 2,
                    totalProjectedCost: 0,
                    totalExportCredits: 0,
                    netEconomicBenefit: 0,
                    periods: [
                        {
                            tsStart: '2026-07-22T04:00:00Z',
                            tsEnd: '2026-07-22T06:00:00Z',
                            durationHours: 2,
                            importDollars: 0.08,
                            batteryMode: BatteryMode.Standby,
                            solarMode: SolarMode.Any,
                            reason: ActionReason.BatteryAtReserve,
                            startSoc: 20,
                            endSoc: 20,
                            gridImportKWH: 2,
                            gridExportKWH: 0,
                            costDollars: 0.16
                        }
                    ]
                }
            };
            expect(getPlanStatusSubvalue(action, undefined, '$')).toBeNull();
        });

        it('returns solar charging and holding on solar subvalues for Load mode', () => {
            const chargingAction: Action = {
                description: 'Charging from solar',
                timestamp: '2026-07-22T10:27:00-05:00',
                batteryMode: BatteryMode.Load,
                solarMode: SolarMode.Any,
                reason: ActionReason.SufficientBattery,
                systemStatus: { batterySOC: 78, solarKW: 6.2, homeKW: 1.1 },
                plan: {
                    tsCreated: '2026-07-22T10:27:00-05:00',
                    horizonHours: 24,
                    totalProjectedCost: 0,
                    totalExportCredits: 0.01,
                    netEconomicBenefit: 2.5,
                    periods: [
                        {
                            tsStart: '2026-07-22T10:27:00-05:00',
                            tsEnd: '2026-07-22T11:40:00-05:00',
                            durationHours: 1.2,
                            importDollars: 0.045,
                            batteryMode: BatteryMode.Load,
                            solarMode: SolarMode.Any,
                            reason: ActionReason.SufficientBattery,
                            startSoc: 78,
                            endSoc: 100,
                            solarKWH: 4.5,
                            loadKWH: 0.8,
                            gridImportKWH: 0,
                            gridExportKWH: 0,
                            costDollars: 0,
                        },
                        {
                            tsStart: '2026-07-22T11:40:00-05:00',
                            tsEnd: '2026-07-22T15:00:00-05:00',
                            durationHours: 3.33,
                            importDollars: 0.055,
                            batteryMode: BatteryMode.Load,
                            solarMode: SolarMode.Any,
                            reason: ActionReason.SufficientBattery,
                            startSoc: 100,
                            endSoc: 100,
                            solarKWH: 5.0,
                            loadKWH: 4.9,
                            gridImportKWH: 0,
                            gridExportKWH: 0.1,
                            costDollars: -0.01,
                        },
                    ],
                },
            };
            expect(getPlanStatusSubvalue(chargingAction, undefined, '$')).toBe('Charging to 100% until 11:40 AM');

            const fullSolarAction: Action = {
                ...chargingAction,
                timestamp: '2026-07-22T12:00:00-05:00',
                systemStatus: { batterySOC: 100, solarKW: 5.0, homeKW: 1.2 },
                plan: {
                    ...chargingAction.plan!,
                    tsCreated: '2026-07-22T12:00:00-05:00',
                    periods: [
                        {
                            tsStart: '2026-07-22T12:00:00-05:00',
                            tsEnd: '2026-07-22T15:00:00-05:00',
                            durationHours: 3,
                            importDollars: 0.055,
                            batteryMode: BatteryMode.Load,
                            solarMode: SolarMode.Any,
                            reason: ActionReason.SufficientBattery,
                            startSoc: 100,
                            endSoc: 100,
                            solarKWH: 5.0,
                            loadKWH: 4.9,
                            gridImportKWH: 0,
                            gridExportKWH: 0.1,
                            costDollars: -0.01,
                        },
                        {
                            tsStart: '2026-07-22T15:00:00-05:00',
                            tsEnd: '2026-07-22T20:00:00-05:00',
                            durationHours: 5,
                            importDollars: 0.09,
                            batteryMode: BatteryMode.Load,
                            solarMode: SolarMode.Any,
                            reason: ActionReason.SufficientBattery,
                            startSoc: 100,
                            endSoc: 60,
                            solarKWH: 0.5,
                            loadKWH: 6.0,
                            gridImportKWH: 0,
                            gridExportKWH: 0,
                            costDollars: 0,
                        },
                    ],
                },
            };
            expect(getPlanStatusSubvalue(fullSolarAction, undefined, '$')).toBe('Holding at 100% on solar until 3:00 PM');
        });

        it('uses solar export window end (stopping at sunset) for Direct Solar Export', () => {
            const directSolarAction: Action = {
                timestamp: '2026-12-21T12:01:00-05:00',
                batteryMode: BatteryMode.Load,
                solarMode: SolarMode.Export,
                reason: ActionReason.DirectExport,
                description: 'Direct Solar Export: battery covers load; solar exports.',
                systemStatus: {
                    timestamp: '2026-12-21T12:01:00-05:00',
                    batterySOC: 80,
                    batteryCapacityKWH: 25,
                    solarKW: 1.3,
                    homeKW: 0.4,
                    gridKW: -1.2,
                    batteryKW: 0.4,
                    batteryCharging: false,
                    gridUnavailable: false,
                },
                plan: {
                    tsCreated: '2026-12-21T12:01:00-05:00',
                    horizonHours: 24,
                    periods: [
                        {
                            tsStart: '2026-12-21T12:01:00-05:00',
                            tsEnd: '2026-12-21T13:00:00-05:00',
                            durationHours: 1,
                            importDollars: 0.3,
                            batteryMode: BatteryMode.Load,
                            solarMode: SolarMode.Export,
                            reason: ActionReason.DirectExport,
                            startSoc: 80,
                            endSoc: 78,
                            solarKWH: 1.0,
                            loadKWH: 0.5,
                            gridImportKWH: 0,
                            gridExportKWH: 1.0,
                            costDollars: -0.29,
                        },
                        {
                            tsStart: '2026-12-21T13:00:00-05:00',
                            tsEnd: '2026-12-21T16:00:00-05:00',
                            durationHours: 3,
                            importDollars: 0.3,
                            batteryMode: BatteryMode.Load,
                            solarMode: SolarMode.Export,
                            reason: ActionReason.DirectExport,
                            startSoc: 78,
                            endSoc: 69,
                            solarKWH: 0.8,
                            loadKWH: 2.0,
                            gridImportKWH: 0,
                            gridExportKWH: 0.8,
                            costDollars: -0.23,
                        },
                        {
                            tsStart: '2026-12-21T16:00:00-05:00',
                            tsEnd: '2026-12-21T19:40:00-05:00',
                            durationHours: 3.67,
                            importDollars: 0.3,
                            batteryMode: BatteryMode.Load,
                            solarMode: SolarMode.Export,
                            reason: ActionReason.SufficientBattery,
                            startSoc: 69,
                            endSoc: 54,
                            solarKWH: 0,
                            loadKWH: 3.5,
                            gridImportKWH: 0,
                            gridExportKWH: 0,
                            costDollars: 0,
                        },
                    ],
                },
            };
            expect(getPlanStatusSubvalue(directSolarAction, '2026-12-21T12:01:00-05:00', '$', 'America/New_York'))
                .toBe('Exporting to grid until 4:00 PM');
        });

        it('surfaces upcoming end-of-peak battery export while covering home load', () => {
            const loadBeforeExportAction: Action = {
                timestamp: '2026-12-21T13:23:00-05:00',
                batteryMode: BatteryMode.Load,
                solarMode: SolarMode.Any,
                reason: ActionReason.SufficientBattery,
                description: 'Solar covering household load; battery on standby.',
                systemStatus: {
                    timestamp: '2026-12-21T13:23:00-05:00',
                    batterySOC: 78,
                    batteryCapacityKWH: 25,
                    solarKW: 0.38,
                    homeKW: 0.32,
                    gridKW: 0,
                    batteryKW: 0,
                    batteryCharging: false,
                    gridUnavailable: false,
                },
                plan: {
                    tsCreated: '2026-12-21T13:23:00-05:00',
                    horizonHours: 24,
                    periods: [
                        {
                            tsStart: '2026-12-21T13:23:00-05:00',
                            tsEnd: '2026-12-21T19:40:00-05:00',
                            durationHours: 6.28,
                            importDollars: 0.3,
                            batteryMode: BatteryMode.Load,
                            solarMode: SolarMode.Any,
                            reason: ActionReason.SufficientBattery,
                            startSoc: 78,
                            endSoc: 59,
                            solarKWH: 0.8,
                            loadKWH: 5.0,
                            gridImportKWH: 0,
                            gridExportKWH: 0,
                            costDollars: 0,
                        },
                        {
                            tsStart: '2026-12-21T19:40:00-05:00',
                            tsEnd: '2026-12-21T20:00:00-05:00',
                            durationHours: 0.33,
                            importDollars: 0.3,
                            batteryMode: BatteryMode.Export,
                            solarMode: SolarMode.Any,
                            reason: ActionReason.DirectExport,
                            startSoc: 59,
                            endSoc: 50,
                            solarKWH: 0,
                            loadKWH: 0.3,
                            gridImportKWH: 0,
                            gridExportKWH: 2.2,
                            costDollars: -0.65,
                        },
                    ],
                },
            };
            expect(getPlanStatusSubvalue(loadBeforeExportAction, '2026-12-21T13:23:00-05:00', '$', 'America/New_York'))
                .toBe('Covering home load • Exporting surplus at 7:40 PM');

            // When deferredExport PlanNote is already present, avoid duplicating the 7:40 PM time in the subvalue
            const withDeferredNote: Action = {
                ...loadBeforeExportAction,
                plan: {
                    ...loadBeforeExportAction.plan!,
                    note: {
                        kind: 'skippedSolarExport',
                        cause: 'deferredExport',
                        summary: 'Solar powering home (saving export for 7:40 PM)',
                    },
                },
            };
            expect(getPlanStatusSubvalue(withDeferredNote, '2026-12-21T13:23:00-05:00', '$', 'America/New_York'))
                .toBe('Powering home on solar & battery');

            // Must NOT bleed across overnight off-peak / morning solar charge into tomorrow's export
            const crossDayAction: Action = {
                ...loadBeforeExportAction,
                timestamp: '2026-12-21T21:00:00-05:00',
                plan: {
                    tsCreated: '2026-12-21T21:00:00-05:00',
                    horizonHours: 24,
                    periods: [
                        {
                            tsStart: '2026-12-21T21:00:00-05:00',
                            tsEnd: '2026-12-22T09:00:00-05:00',
                            durationHours: 12,
                            importDollars: 0.2075,
                            batteryMode: BatteryMode.Load,
                            solarMode: SolarMode.Any,
                            reason: ActionReason.SufficientBattery,
                            startSoc: 70,
                            endSoc: 55,
                            solarKWH: 0,
                            loadKWH: 4.0,
                            gridImportKWH: 0,
                            gridExportKWH: 0,
                            costDollars: 0,
                        },
                        {
                            tsStart: '2026-12-22T09:00:00-05:00',
                            tsEnd: '2026-12-22T12:00:00-05:00',
                            durationHours: 3,
                            importDollars: 0.2075,
                            batteryMode: BatteryMode.Load,
                            solarMode: SolarMode.Any,
                            reason: ActionReason.SufficientBattery,
                            startSoc: 55,
                            endSoc: 80,
                            solarKWH: 8.0,
                            loadKWH: 1.5,
                            gridImportKWH: 0,
                            gridExportKWH: 0,
                            costDollars: 0,
                        },
                        {
                            tsStart: '2026-12-22T19:40:00-05:00',
                            tsEnd: '2026-12-22T20:00:00-05:00',
                            durationHours: 0.33,
                            importDollars: 0.2998,
                            batteryMode: BatteryMode.Export,
                            solarMode: SolarMode.Any,
                            reason: ActionReason.DirectExport,
                            startSoc: 60,
                            endSoc: 50,
                            solarKWH: 0,
                            loadKWH: 0.3,
                            gridImportKWH: 0,
                            gridExportKWH: 2.2,
                            costDollars: -0.65,
                        },
                    ],
                },
            };
            expect(getPlanStatusSubvalue(crossDayAction, '2026-12-21T21:00:00-05:00', '$', 'America/New_York'))
                .toBe('Powering home on solar & battery');
        });
    });

    describe('getBatteryPillLabel', () => {
        it('returns Power Home for Load mode instead of repeating solar text', () => {
            expect(getBatteryPillLabel(BatteryMode.Load)).toBe('Power Home');
            expect(getBatteryPillLabel(BatteryMode.Standby)).toBe('Hold Battery');
            expect(getBatteryPillLabel(BatteryMode.ChargeAny)).toBe('Charge From Solar+Grid');
            expect(getBatteryPillLabel(BatteryMode.Export)).toBe('Export to Grid');
        });
    });

    describe('getActionLoadSubType & getActionTitle', () => {
        it('returns distinct strategic titles based on reason and loadSubType', () => {
            const base: Action = {
                description: 'test',
                timestamp: '2026-07-22T04:00:00Z',
                batteryMode: BatteryMode.Load,
                solarMode: SolarMode.Any
            };
            expect(getActionTitle({ ...base, reason: ActionReason.SufficientBatteryTillCharge })).toBe('Using Battery Until Cheap Window');
            expect(getActionTitle({ ...base, reason: ActionReason.SufficientBattery })).toBe('Self-Powered');
            expect(getActionTitle({ ...base, reason: ActionReason.SufficientBattery }, false, 'solarCharge')).toBe('Charging from Solar');
            expect(getActionTitle({ ...base, reason: ActionReason.SufficientBattery }, false, 'solarFull')).toBe('Running on Solar');
            expect(getActionTitle({ ...base, reason: ActionReason.ArbitrageChargeExport, batteryMode: BatteryMode.ChargeAny })).toBe('Charging Before Peak');
            expect(getActionTitle({ ...base, reason: ActionReason.DeficitCharge, batteryMode: BatteryMode.ChargeAny })).toBe('Topping Up Battery');
            expect(getActionTitle({ ...base, reason: ActionReason.ArbitrageHold, batteryMode: BatteryMode.Standby })).toBe('Saving Battery for Peak');
            expect(getActionTitle({ ...base, reason: ActionReason.AlwaysChargeBelowThreshold, batteryMode: BatteryMode.ChargeAny })).toBe('Low-Rate Grid Charge');
            expect(getActionTitle({ ...base })).toBe('Solar first, then battery');
        });

        it('classifies Load actions into solarCharge, solarFull, and load subtypes', () => {
            const solarCharging: Action = {
                description: 'test',
                timestamp: '2026-07-22T10:00:00Z',
                batteryMode: BatteryMode.Load,
                solarMode: SolarMode.Any,
                reason: ActionReason.SufficientBattery,
                systemStatus: { batterySOC: 75, solarKW: 5.5, homeKW: 1.2 },
            };
            expect(getActionLoadSubType(solarCharging, 68)).toBe('solarCharge');
            expect(getReasonText(solarCharging, '$', 'solarCharge')).toBe(
                'Solar generation exceeds home load. Powering the home from solar and using excess solar to charge the battery.'
            );

            const solarFull: Action = {
                description: 'test',
                timestamp: '2026-07-22T12:00:00Z',
                batteryMode: BatteryMode.Load,
                solarMode: SolarMode.Any,
                reason: ActionReason.SufficientBattery,
                systemStatus: { batterySOC: 99.6, solarKW: 4.5, homeKW: 1.1 },
            };
            expect(getActionLoadSubType(solarFull, 99.6)).toBe('solarFull');
            expect(getReasonText(solarFull, '$', 'solarFull')).toBe(
                'The battery is full and solar generation exceeds home load. Running the home on solar while keeping the battery at 100% and exporting surplus solar to the grid.'
            );

            const batteryDischarging: Action = {
                description: 'test',
                timestamp: '2026-07-22T18:00:00Z',
                batteryMode: BatteryMode.Load,
                solarMode: SolarMode.Any,
                reason: ActionReason.SufficientBattery,
                systemStatus: { batterySOC: 82, solarKW: 0.1, homeKW: 2.5 },
            };
            expect(getActionLoadSubType(batteryDischarging, 86)).toBe('load');
        });
    });

    describe('formatSOCRange & hasSolarActivity', () => {
        it('formats start to end SOC when difference is at least 1%', () => {
            expect(formatSOCRange(48.2, 95.8)).toBe('48% → 96%');
            expect(formatSOCRange(89.1, 51.4)).toBe('89% → 51%');
        });

        it('formats single SOC value when start and end round to the same integer', () => {
            expect(formatSOCRange(99.6, 99.9)).toBe('100%');
            expect(formatSOCRange(50, 50.3)).toBe('50%');
        });

        it('detects solar activity only when solarKW > 0', () => {
            expect(hasSolarActivity({
                description: '',
                timestamp: '',
                batteryMode: 1,
                solarMode: 2,
                systemStatus: { solarKW: 0 }
            })).toBe(false);

            expect(hasSolarActivity({
                description: '',
                timestamp: '',
                batteryMode: 1,
                solarMode: 2,
                systemStatus: { solarKW: 2.4 }
            })).toBe(true);
        });
    });

    describe('buildDaySummary', () => {
        it('orders beats newest to oldest, filters <30m blips, and hides standby when active phases exist', () => {
            const latestLoad: ActionSummary = {
                isSummary: true,
                type: 'grouped',
                reason: ActionReason.SufficientBatteryTillCharge,
                startTime: '2026-07-22T15:00:00-05:00',
                endTime: '2026-07-22T16:30:00-05:00',
                latestAction: {
                    description: '',
                    timestamp: '2026-07-22T16:30:00-05:00',
                    batteryMode: BatteryMode.Load,
                    solarMode: SolarMode.Any,
                    reason: ActionReason.SufficientBatteryTillCharge
                },
                count: 4,
                alarms: new Set(),
                storms: new Set(),
                hasPrice: true,
                avgPrice: 0.105,
                min: 0.1,
                max: 0.11,
                hasSOC: true,
                avgSOC: 70,
                minSOC: 51,
                maxSOC: 89,
                startSOC: 89,
                endSOC: 51
            };

            const shortExportBlip: Action = {
                description: '',
                timestamp: '2026-07-22T14:40:00-05:00',
                batteryMode: BatteryMode.Export,
                solarMode: SolarMode.Export,
                reason: ActionReason.DirectExport,
                systemStatus: { batterySOC: 89 }
            };

            const standbySummary: ActionSummary = {
                isSummary: true,
                type: 'grouped',
                reason: ActionReason.ArbitrageHoldExport,
                startTime: '2026-07-22T12:00:00-05:00',
                endTime: '2026-07-22T14:20:00-05:00',
                latestAction: {
                    description: '',
                    timestamp: '2026-07-22T14:20:00-05:00',
                    batteryMode: BatteryMode.Standby,
                    solarMode: SolarMode.Any,
                    reason: ActionReason.ArbitrageHoldExport
                },
                count: 6,
                alarms: new Set(),
                storms: new Set(),
                hasPrice: true,
                avgPrice: 0.06,
                min: 0.06,
                max: 0.06,
                hasSOC: true,
                avgSOC: 98,
                minSOC: 98,
                maxSOC: 98,
                startSOC: 98,
                endSOC: 98
            };

            const morningCharge: ActionSummary = {
                isSummary: true,
                type: 'grouped',
                reason: ActionReason.ArbitrageChargeExport,
                startTime: '2026-07-22T04:00:00-05:00',
                endTime: '2026-07-22T11:30:00-05:00',
                latestAction: {
                    description: '',
                    timestamp: '2026-07-22T11:30:00-05:00',
                    batteryMode: BatteryMode.ChargeAny,
                    solarMode: SolarMode.Any,
                    reason: ActionReason.ArbitrageChargeExport
                },
                count: 15,
                alarms: new Set(),
                storms: new Set(),
                hasPrice: true,
                avgPrice: 0.055,
                min: 0.04,
                max: 0.07,
                hasSOC: true,
                avgSOC: 60,
                minSOC: 24,
                maxSOC: 98,
                startSOC: 24,
                endSOC: 98
            };

            const summary = buildDaySummary([latestLoad, shortExportBlip, standbySummary, morningCharge], '$');

            expect(summary.segments.some(s => s.category === 'standby')).toBe(true);

            expect(summary.beats).toHaveLength(2);
            expect(summary.beats[0].category).toBe('load');
            expect(summary.beats[0].headline).toBe('Running on solar & battery');
            expect(summary.beats[0].socText).toBe('89% → 51%');

            expect(summary.beats[1].category).toBe('charge');
            expect(summary.beats[1].headline).toBe('Charged before peak');
            expect(summary.beats[1].socText).toBe('24% → 98%');
        });

        it('shows standby beat when the entire day is standby', () => {
            const standbyAction: Action = {
                description: 'Holding',
                timestamp: '2026-07-22T10:00:00-05:00',
                batteryMode: BatteryMode.Standby,
                solarMode: SolarMode.Any,
                systemStatus: { batterySOC: 100 }
            };
            const summary = buildDaySummary([standbyAction], '$');
            expect(summary.beats).toHaveLength(1);
            expect(summary.beats[0].category).toBe('standby');
            expect(summary.beats[0].headline).toBe('Holding battery in standby');
            expect(summary.beats[0].socText).toBe('100%');
        });

        it('keeps EV charging standby in standby timeline category while denoting EV charging in summary beats', () => {
            const evChargingSummary: ActionSummary = {
                isSummary: true,
                type: 'grouped',
                reason: ActionReason.EVChargingStandby,
                startTime: '2026-11-26T00:07:00-06:00',
                endTime: '2026-11-26T02:47:00-06:00',
                latestAction: {
                    description: 'EV Charging Active. Standby to protect battery.',
                    timestamp: '2026-11-26T02:47:00-06:00',
                    batteryMode: BatteryMode.Standby,
                    solarMode: SolarMode.Any,
                    reason: ActionReason.EVChargingStandby,
                    systemStatus: { batterySOC: 61.9 }
                },
                count: 9,
                alarms: new Set(),
                storms: new Set(),
                hasPrice: true,
                avgPrice: 0.071,
                min: 0.067,
                max: 0.075,
                hasSOC: true,
                avgSOC: 62.1,
                minSOC: 61.9,
                maxSOC: 62.4,
                startSOC: 62.4,
                endSOC: 61.9
            };

            const currentOnly = buildDaySummary([evChargingSummary], '$');
            expect(currentOnly.legend).toEqual([{ category: 'standby', label: 'Standby' }]);
            expect(currentOnly.segments.every(s => s.category === 'standby')).toBe(true);
            expect(currentOnly.beats).toHaveLength(1);
            expect(currentOnly.beats[0].category).toBe('standby');
            expect(currentOnly.beats[0].headline).toBe('Holding battery for EV charging');

            const laterLoad: ActionSummary = {
                isSummary: true,
                type: 'grouped',
                reason: ActionReason.SufficientBattery,
                startTime: '2026-11-26T08:00:00-06:00',
                endTime: '2026-11-26T10:00:00-06:00',
                latestAction: {
                    description: '',
                    timestamp: '2026-11-26T10:00:00-06:00',
                    batteryMode: BatteryMode.Load,
                    solarMode: SolarMode.Any,
                    reason: ActionReason.SufficientBattery,
                    systemStatus: { batterySOC: 48.0 }
                },
                count: 6,
                alarms: new Set(),
                storms: new Set(),
                hasPrice: true,
                avgPrice: 0.12,
                min: 0.12,
                max: 0.12,
                hasSOC: true,
                avgSOC: 55.0,
                minSOC: 48.0,
                maxSOC: 61.9,
                startSOC: 61.9,
                endSOC: 48.0
            };

            const fullDay = buildDaySummary([laterLoad, evChargingSummary], '$');
            expect(fullDay.legend.map(l => l.category)).toEqual(['load', 'standby']);
            expect(fullDay.beats).toHaveLength(2);
            expect(fullDay.beats[0].headline).toBe('Running on solar & battery');
            expect(fullDay.beats[1].category).toBe('standby');
            expect(fullDay.beats[1].headline).toBe('Held battery for EV charging');
        });

        it('classifies standby SOC increase without solar as grid charge instead of solar charge', () => {
            const daytimeSolarCharge: ActionSummary = {
                isSummary: true,
                type: 'grouped',
                reason: ActionReason.WaitingToCharge,
                startTime: '2026-07-22T11:01:00-04:00',
                endTime: '2026-07-22T11:21:00-04:00',
                latestAction: {
                    description: '',
                    timestamp: '2026-07-22T11:21:00-04:00',
                    batteryMode: BatteryMode.Standby,
                    solarMode: SolarMode.Any,
                    reason: ActionReason.WaitingToCharge,
                    systemStatus: { solarKW: 1.5, batterySOC: 31.4 }
                },
                count: 2,
                alarms: new Set(),
                storms: new Set(),
                hasPrice: true,
                avgPrice: 0.074,
                min: 0.074,
                max: 0.074,
                hasSOC: true,
                avgSOC: 30.6,
                minSOC: 29.9,
                maxSOC: 31.4,
                startSOC: 29.9,
                endSOC: 31.4,
                hasSolar: true
            };

            const overnightReserveCharge: ActionSummary = {
                isSummary: true,
                type: 'grouped',
                reason: ActionReason.WaitingToCharge,
                startTime: '2026-07-22T01:01:00-04:00',
                endTime: '2026-07-22T01:41:00-04:00',
                latestAction: {
                    description: '',
                    timestamp: '2026-07-22T01:41:00-04:00',
                    batteryMode: BatteryMode.Standby,
                    solarMode: SolarMode.Any,
                    reason: ActionReason.WaitingToCharge,
                    systemStatus: { solarKW: 0, batterySOC: 49.9 }
                },
                count: 3,
                alarms: new Set(),
                storms: new Set(),
                hasPrice: true,
                avgPrice: 0.074,
                min: 0.074,
                max: 0.074,
                hasSOC: true,
                avgSOC: 41.9,
                minSOC: 29.8,
                maxSOC: 49.9,
                startSOC: 29.8,
                endSOC: 49.9,
                hasSolar: false
            };

            const summary = buildDaySummary([daytimeSolarCharge, overnightReserveCharge], '$');
            expect(summary.beats).toHaveLength(2);
            expect(summary.beats[0].category).toBe('solarCharge');
            expect(summary.beats[0].headline).toBe('Charging from solar');
            expect(summary.beats[1].category).toBe('charge');
            expect(summary.beats[1].headline).toBe('Charged battery');
        });

        it('combines similar actions separated by standby or by 1 other period', () => {
            const finalStandby: ActionSummary = {
                isSummary: true,
                type: 'grouped',
                reason: ActionReason.HoldSimilarPrice,
                startTime: '2026-10-19T22:03:00-04:00',
                endTime: '2026-10-19T22:43:00-04:00',
                latestAction: {
                    description: '',
                    timestamp: '2026-10-19T22:43:00-04:00',
                    batteryMode: BatteryMode.Standby,
                    solarMode: SolarMode.Any,
                    reason: ActionReason.HoldSimilarPrice,
                    systemStatus: { batterySOC: 79.7 }
                },
                count: 3,
                alarms: new Set(),
                storms: new Set(),
                hasPrice: true,
                avgPrice: 0.208,
                min: 0.208,
                max: 0.208,
                hasSOC: true,
                avgSOC: 79.8,
                minSOC: 79.7,
                maxSOC: 79.9,
                startSOC: 79.9,
                endSOC: 79.7
            };

            const singleCharge: Action = {
                description: '',
                timestamp: '2026-10-19T21:43:00-04:00',
                batteryMode: BatteryMode.ChargeAny,
                solarMode: SolarMode.Any,
                reason: ActionReason.ArbitrageChargeExport,
                currentPrice: { dollarsPerKWH: 0.208, gridUseDollarsPerKWH: 0, tsStart: '2026-10-19T21:00:00-04:00', tsEnd: '' },
                systemStatus: { batterySOC: 65.8 }
            };

            const singleStandby: Action = {
                description: '',
                timestamp: '2026-10-19T21:23:00-04:00',
                batteryMode: BatteryMode.Standby,
                solarMode: SolarMode.Any,
                reason: ActionReason.ArbitrageHoldExport,
                currentPrice: { dollarsPerKWH: 0.208, gridUseDollarsPerKWH: 0, tsStart: '2026-10-19T21:00:00-04:00', tsEnd: '' },
                systemStatus: { batterySOC: 65.1 }
            };

            const initialCharge: ActionSummary = {
                isSummary: true,
                type: 'grouped',
                reason: ActionReason.ArbitrageChargeExport,
                startTime: '2026-10-19T20:23:00-04:00',
                endTime: '2026-10-19T21:03:00-04:00',
                latestAction: {
                    description: '',
                    timestamp: '2026-10-19T21:03:00-04:00',
                    batteryMode: BatteryMode.ChargeAny,
                    solarMode: SolarMode.Any,
                    reason: ActionReason.ArbitrageChargeExport,
                    systemStatus: { batterySOC: 49.0 }
                },
                count: 3,
                alarms: new Set(),
                storms: new Set(),
                hasPrice: true,
                avgPrice: 0.208,
                min: 0.208,
                max: 0.208,
                hasSOC: true,
                avgSOC: 36.2,
                minSOC: 24.1,
                maxSOC: 49.0,
                startSOC: 24.1,
                endSOC: 49.0
            };

            const summary = buildDaySummary([finalStandby, singleCharge, singleStandby, initialCharge], '$');
            expect(summary.beats).toHaveLength(1);
            expect(summary.beats[0].category).toBe('charge');
            expect(summary.beats[0].headline).toBe('Charged before peak');
            expect(summary.beats[0].timeLabel).toBe('8:23 PM – 9:43 PM');
            expect(summary.beats[0].socText).toBe('24% → 80%');

            const singleLoadSeparator: Action = {
                description: '',
                timestamp: '2026-10-19T21:23:00-04:00',
                batteryMode: BatteryMode.Load,
                solarMode: SolarMode.Any,
                reason: ActionReason.SufficientBattery,
                currentPrice: { dollarsPerKWH: 0.208, gridUseDollarsPerKWH: 0, tsStart: '2026-10-19T21:00:00-04:00', tsEnd: '' },
                systemStatus: { batterySOC: 65.1 }
            };

            const summaryWithOtherPeriod = buildDaySummary(
                [finalStandby, singleCharge, singleLoadSeparator, initialCharge],
                '$'
            );
            expect(summaryWithOtherPeriod.beats).toHaveLength(1);
            expect(summaryWithOtherPeriod.beats[0].category).toBe('charge');
            expect(summaryWithOtherPeriod.beats[0].timeLabel).toBe('8:23 PM – 9:43 PM');
            expect(summaryWithOtherPeriod.beats[0].socText).toBe('24% → 80%');
        });

        it('emits distinct beats for solarCharge, solarFull (Running on solar), and battery discharge in Load mode', () => {
            const middayFullSolar: ActionSummary = {
                isSummary: true,
                type: 'grouped',
                reason: ActionReason.SufficientBattery,
                loadSubType: 'solarFull',
                startTime: '2026-10-19T11:40:00-05:00',
                endTime: '2026-10-19T14:40:00-05:00',
                latestAction: {
                    description: '',
                    timestamp: '2026-10-19T14:40:00-05:00',
                    batteryMode: BatteryMode.Load,
                    solarMode: SolarMode.Any,
                    reason: ActionReason.SufficientBattery,
                    systemStatus: { batterySOC: 100, solarKW: 5.2, homeKW: 1.4 }
                },
                count: 9,
                alarms: new Set(),
                storms: new Set(),
                hasPrice: true,
                avgPrice: 0.055,
                min: 0.05,
                max: 0.06,
                hasSOC: true,
                avgSOC: 100,
                minSOC: 100,
                maxSOC: 100,
                startSOC: 100,
                endSOC: 100,
                hasSolar: true
            };

            const morningSolarCharge: ActionSummary = {
                isSummary: true,
                type: 'grouped',
                reason: ActionReason.SufficientBattery,
                loadSubType: 'solarCharge',
                startTime: '2026-10-19T08:00:00-05:00',
                endTime: '2026-10-19T11:20:00-05:00',
                latestAction: {
                    description: '',
                    timestamp: '2026-10-19T11:20:00-05:00',
                    batteryMode: BatteryMode.Load,
                    solarMode: SolarMode.Any,
                    reason: ActionReason.SufficientBattery,
                    systemStatus: { batterySOC: 99, solarKW: 6.0, homeKW: 1.1 }
                },
                count: 10,
                alarms: new Set(),
                storms: new Set(),
                hasPrice: true,
                avgPrice: 0.045,
                min: 0.04,
                max: 0.05,
                hasSOC: true,
                avgSOC: 70,
                minSOC: 40,
                maxSOC: 99,
                startSOC: 40,
                endSOC: 99,
                hasSolar: true
            };

            const overnightLoad: ActionSummary = {
                isSummary: true,
                type: 'grouped',
                reason: ActionReason.SufficientBattery,
                loadSubType: 'load',
                startTime: '2026-10-19T00:00:00-05:00',
                endTime: '2026-10-19T07:40:00-05:00',
                latestAction: {
                    description: '',
                    timestamp: '2026-10-19T07:40:00-05:00',
                    batteryMode: BatteryMode.Load,
                    solarMode: SolarMode.Any,
                    reason: ActionReason.SufficientBattery,
                    systemStatus: { batterySOC: 40, solarKW: 0.1, homeKW: 1.5 }
                },
                count: 23,
                alarms: new Set(),
                storms: new Set(),
                hasPrice: true,
                avgPrice: 0.052,
                min: 0.04,
                max: 0.06,
                hasSOC: true,
                avgSOC: 50,
                minSOC: 40,
                maxSOC: 60,
                startSOC: 60,
                endSOC: 40,
                hasSolar: false
            };

            const summary = buildDaySummary([middayFullSolar, morningSolarCharge, overnightLoad], '$');
            expect(summary.beats).toHaveLength(3);
            expect(summary.beats[0].category).toBe('load');
            expect(summary.beats[0].headline).toBe('Running on solar');
            expect(summary.beats[0].socText).toBe('100%');

            expect(summary.beats[1].category).toBe('solarCharge');
            expect(summary.beats[1].headline).toBe('Charged from solar');
            expect(summary.beats[1].socText).toBe('40% → 100%');

            expect(summary.beats[2].category).toBe('load');
            expect(summary.beats[2].headline).toBe('Ran on solar & battery');
            expect(summary.beats[2].socText).toBe('60% → 40%');
        });

        it('clamps cross-midnight overnight phase to start at 0 minutes so daytime segments are not squashed to the right', () => {
            const eveningPeakLoad: ActionSummary = {
                isSummary: true,
                type: 'grouped',
                reason: ActionReason.DischargeAtPeak,
                loadSubType: 'load',
                startTime: '2026-11-09T16:21:00-08:00',
                endTime: '2026-11-09T19:41:00-08:00',
                latestAction: {
                    description: '',
                    timestamp: '2026-11-09T19:41:00-08:00',
                    batteryMode: BatteryMode.Load,
                    solarMode: SolarMode.Any,
                    reason: ActionReason.DischargeAtPeak,
                    systemStatus: { batterySOC: 50, solarKW: 0, homeKW: 1.5 }
                },
                count: 11,
                alarms: new Set(),
                storms: new Set(),
                hasPrice: true,
                avgPrice: 0.56,
                min: 0.56,
                max: 0.56,
                hasSOC: true,
                avgSOC: 63,
                minSOC: 50,
                maxSOC: 76,
                startSOC: 76,
                endSOC: 50,
                hasSolar: false
            };

            const afternoonTopUp: ActionSummary = {
                isSummary: true,
                type: 'grouped',
                reason: ActionReason.DeficitCharge,
                startTime: '2026-11-09T15:01:00-08:00',
                endTime: '2026-11-09T15:41:00-08:00',
                latestAction: {
                    description: '',
                    timestamp: '2026-11-09T15:41:00-08:00',
                    batteryMode: BatteryMode.ChargeAny,
                    solarMode: SolarMode.Any,
                    reason: ActionReason.DeficitCharge,
                    systemStatus: { batterySOC: 77, solarKW: 0.2, homeKW: 0.9 }
                },
                count: 3,
                alarms: new Set(),
                storms: new Set(),
                hasPrice: true,
                avgPrice: 0.24,
                min: 0.24,
                max: 0.24,
                hasSOC: true,
                avgSOC: 68,
                minSOC: 58,
                maxSOC: 77,
                startSOC: 58,
                endSOC: 77,
                hasSolar: true
            };

            const daytimeSolarCharge: ActionSummary = {
                isSummary: true,
                type: 'grouped',
                reason: ActionReason.SufficientBattery,
                loadSubType: 'solarCharge',
                startTime: '2026-11-09T09:01:00-08:00',
                endTime: '2026-11-09T14:43:00-08:00',
                latestAction: {
                    description: '',
                    timestamp: '2026-11-09T14:43:00-08:00',
                    batteryMode: BatteryMode.Load,
                    solarMode: SolarMode.Any,
                    reason: ActionReason.SufficientBattery,
                    systemStatus: { batterySOC: 58, solarKW: 1.5, homeKW: 0.8 }
                },
                count: 14,
                alarms: new Set(),
                storms: new Set(),
                hasPrice: true,
                avgPrice: 0.24,
                min: 0.24,
                max: 0.24,
                hasSOC: true,
                avgSOC: 52,
                minSOC: 45,
                maxSOC: 58,
                startSOC: 45,
                endSOC: 58,
                hasSolar: true
            };

            const morningLoad: ActionSummary = {
                isSummary: true,
                type: 'grouped',
                reason: ActionReason.SufficientBattery,
                loadSubType: 'load',
                startTime: '2026-11-09T08:23:00-08:00',
                endTime: '2026-11-09T08:43:00-08:00',
                latestAction: {
                    description: '',
                    timestamp: '2026-11-09T08:43:00-08:00',
                    batteryMode: BatteryMode.Load,
                    solarMode: SolarMode.Any,
                    reason: ActionReason.SufficientBattery,
                    systemStatus: { batterySOC: 45, solarKW: 0.8, homeKW: 1.0 }
                },
                count: 2,
                alarms: new Set(),
                storms: new Set(),
                hasPrice: true,
                avgPrice: 0.24,
                min: 0.24,
                max: 0.24,
                hasSOC: true,
                avgSOC: 45.5,
                minSOC: 45,
                maxSOC: 46,
                startSOC: 46,
                endSOC: 45,
                hasSolar: true
            };

            // Overnight standby that began at 10:01 PM the previous night and continued until 8:03 AM
            const crossMidnightStandby: ActionSummary = {
                isSummary: true,
                type: 'grouped',
                reason: ActionReason.DeficitSaveForPeak,
                startTime: '2026-11-08T22:01:00-08:00',
                endTime: '2026-11-09T08:03:00-08:00',
                latestAction: {
                    description: '',
                    timestamp: '2026-11-09T08:03:00-08:00',
                    batteryMode: BatteryMode.Standby,
                    solarMode: SolarMode.Any,
                    reason: ActionReason.DeficitSaveForPeak,
                    systemStatus: { batterySOC: 46, solarKW: 0.2, homeKW: 0.9 }
                },
                count: 30,
                alarms: new Set(),
                storms: new Set(),
                hasPrice: true,
                avgPrice: 0.24,
                min: 0.24,
                max: 0.24,
                hasSOC: true,
                avgSOC: 46,
                minSOC: 46,
                maxSOC: 46,
                startSOC: 46,
                endSOC: 46,
                hasSolar: false
            };

            const summary = buildDaySummary(
                [eveningPeakLoad, afternoonTopUp, daytimeSolarCharge, morningLoad, crossMidnightStandby],
                '$',
                'America/Los_Angeles'
            );

            // First segment (overnight standby) should start at 0% (midnight) and end around 8:23 AM (~34.9%)
            expect(summary.segments[0].category).toBe('standby');
            expect(summary.segments[0].leftPercent).toBe(0);
            expect(summary.segments[0].widthPercent).toBeGreaterThan(30);
            expect(summary.segments[0].widthPercent).toBeLessThan(40);

            // Daytime solar charge segment should start around 9:01 AM (~37.5%), not squashed past 90%
            const solarSeg = summary.segments.find(s => s.category === 'solarCharge');
            expect(solarSeg).toBeDefined();
            expect(solarSeg!.leftPercent).toBeGreaterThan(35);
            expect(solarSeg!.leftPercent).toBeLessThan(42);
            expect(solarSeg!.widthPercent).toBeGreaterThan(20);
        });

        it('snaps start and end to midnight when within 30 minutes of day boundaries', () => {
            const lateStandby: ActionSummary = {
                isSummary: true,
                type: 'grouped',
                reason: ActionReason.HoldSimilarPrice,
                startTime: '2026-11-27T18:00:00-06:00',
                endTime: '2026-11-27T23:45:00-06:00',
                latestAction: {
                    description: '',
                    timestamp: '2026-11-27T23:45:00-06:00',
                    batteryMode: BatteryMode.Standby,
                    solarMode: SolarMode.Any,
                    reason: ActionReason.HoldSimilarPrice,
                    systemStatus: { batterySOC: 50 }
                },
                count: 18,
                alarms: new Set(),
                storms: new Set(),
                hasPrice: true,
                avgPrice: 0.08,
                min: 0.08,
                max: 0.08,
                hasSOC: true,
                avgSOC: 50,
                minSOC: 50,
                maxSOC: 50,
                startSOC: 50,
                endSOC: 50
            };

            const earlyStandby: ActionSummary = {
                isSummary: true,
                type: 'grouped',
                reason: ActionReason.HoldSimilarPrice,
                startTime: '2026-11-27T00:12:00-06:00',
                endTime: '2026-11-27T17:40:00-06:00',
                latestAction: {
                    description: '',
                    timestamp: '2026-11-27T17:40:00-06:00',
                    batteryMode: BatteryMode.Standby,
                    solarMode: SolarMode.Any,
                    reason: ActionReason.HoldSimilarPrice,
                    systemStatus: { batterySOC: 50 }
                },
                count: 50,
                alarms: new Set(),
                storms: new Set(),
                hasPrice: true,
                avgPrice: 0.08,
                min: 0.08,
                max: 0.08,
                hasSOC: true,
                avgSOC: 50,
                minSOC: 50,
                maxSOC: 50,
                startSOC: 50,
                endSOC: 50
            };

            const snapped = buildDaySummary([lateStandby, earlyStandby], '$', 'America/Chicago');
            expect(snapped.segments).toHaveLength(1);
            expect(snapped.segments[0].leftPercent).toBe(0);
            expect(snapped.segments[0].leftPercent + snapped.segments[0].widthPercent).toBe(100);

            const outsideWindow: ActionSummary = {
                ...earlyStandby,
                startTime: '2026-11-27T00:35:00-06:00',
                endTime: '2026-11-27T23:25:00-06:00',
                latestAction: {
                    ...earlyStandby.latestAction,
                    timestamp: '2026-11-27T23:25:00-06:00'
                }
            };
            const unsnapped = buildDaySummary([outsideWindow], '$', 'America/Chicago');
            expect(unsnapped.segments).toHaveLength(1);
            expect(unsnapped.segments[0].leftPercent).toBeCloseTo((35 / 1440) * 100, 4);
            expect(unsnapped.segments[0].leftPercent + unsnapped.segments[0].widthPercent).toBeCloseTo(
                (1405 / 1440) * 100,
                4
            );
        });
    });
});
