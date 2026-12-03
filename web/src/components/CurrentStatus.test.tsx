import { describe, it, expect, vi } from 'vitest';
import { render, screen } from '@testing-library/react';
import CurrentStatus from './CurrentStatus';
import { BatteryMode, SolarMode, ActionReason, type Action } from '../api';

describe('CurrentStatus', () => {
    const defaultAction: Action = {
        timestamp: new Date().toISOString(),
        batteryMode: BatteryMode.Standby,
        solarMode: SolarMode.NoExport,
        description: '',
        systemStatus: {
            batterySOC: 45.5,
            batteryKW: 0,
            solarKW: 0,
            gridKW: 0,
            homeKW: 0
        }
    };

    it('renders battery SOC and mode', () => {
        render(<CurrentStatus action={defaultAction} />);
        expect(screen.getByText('45.5%')).toBeInTheDocument();
        expect(screen.getByText('Hold Battery')).toBeInTheDocument();
    });

    it('uses targetBatteryMode if batteryMode is NoChange', () => {
        const action: Action = {
            ...defaultAction,
            batteryMode: BatteryMode.NoChange,
            targetBatteryMode: BatteryMode.Load
        };
        render(<CurrentStatus action={action} />);
        expect(screen.getByText('Self-Powered')).toBeInTheDocument();
        expect(screen.getByText('Rely on Solar & Battery')).toBeInTheDocument();
    });

    it('renders charging state when batteryMode is ChargeAny', () => {
        const action: Action = {
            ...defaultAction,
            batteryMode: BatteryMode.ChargeAny,
            systemStatus: {
                ...defaultAction.systemStatus!,
            }
        };
        render(<CurrentStatus action={action} />);
        expect(screen.getByText(/System Charging/i)).toBeInTheDocument();
    });

    it('does not render price when currentPrice is missing', () => {
        render(<CurrentStatus action={defaultAction} />);
        expect(screen.queryByText('Price')).not.toBeInTheDocument();
    });

    it('renders total price including gridUseDollarsPerKWH when currentPrice is present', () => {
        const action: Action = {
            ...defaultAction,
            currentPrice: {
                tsStart: '',
                tsEnd: '',
                dollarsPerKWH: 0.15,
                gridUseDollarsPerKWH: 0.05
            }
        };
        render(<CurrentStatus action={action} />);
        expect(screen.getByText('Price')).toBeInTheDocument();
        expect(screen.getByText('$ 0.200')).toBeInTheDocument();
    });

    it('renders total price with custom currency symbol when passed', () => {
        const action: Action = {
            ...defaultAction,
            currentPrice: {
                tsStart: '',
                tsEnd: '',
                dollarsPerKWH: 0.15,
                gridUseDollarsPerKWH: 0.05
            }
        };
        render(<CurrentStatus action={action} currencySymbol="£" />);
        expect(screen.getByText('Price')).toBeInTheDocument();
        expect(screen.getByText('£ 0.200')).toBeInTheDocument();
    });

    it('renders time until capacity when capacityAt is set in the future', () => {
        const mockNow = new Date('2026-06-15T12:00:00Z');
        vi.useFakeTimers();
        vi.setSystemTime(mockNow);

        const action: Action = {
            ...defaultAction,
            capacityAt: '2026-06-15T17:00:00Z',
        };
        render(<CurrentStatus action={action} />);
        expect(screen.getByText('Battery full in 5 hours')).toBeInTheDocument();

        vi.useRealTimers();
    });

    it('renders time until deficit when deficitAt is set in the future', () => {
        const mockNow = new Date('2026-06-15T12:00:00Z');
        vi.useFakeTimers();
        vi.setSystemTime(mockNow);

        const action: Action = {
            ...defaultAction,
            deficitAt: '2026-06-15T12:45:00Z',
        };
        render(<CurrentStatus action={action} />);
        expect(screen.getByText('Battery empty in 45 minutes')).toBeInTheDocument();

        vi.useRealTimers();
    });

    it('prefers deficitAt over capacityAt when both are in the future', () => {
        const mockNow = new Date('2026-06-15T12:00:00Z');
        vi.useFakeTimers();
        vi.setSystemTime(mockNow);

        const action: Action = {
            ...defaultAction,
            capacityAt: '2026-06-15T14:00:00Z',
            deficitAt: '2026-06-15T15:00:00Z',
        };
        render(<CurrentStatus action={action} />);
        expect(screen.getByText('Battery empty in 3 hours')).toBeInTheDocument();

        vi.useRealTimers();
    });

    it('renders battery at reserve status correctly', () => {
        const action: Action = {
            ...defaultAction,
            reason: ActionReason.BatteryAtReserve,
            batteryMode: BatteryMode.Load,
            systemStatus: {
                ...defaultAction.systemStatus!,
                batterySOC: 20.0
            }
        };
        render(<CurrentStatus action={action} />);
        expect(screen.getByText('Battery At Reserve')).toBeInTheDocument();
        expect(screen.getByText('Holding Reserve')).toBeInTheDocument();
        expect(screen.getByText('🔋')).toBeInTheDocument();
    });

    it('renders abnormal usage subvalue when battery is at reserve', () => {
        const action: Action = {
            ...defaultAction,
            reason: ActionReason.BatteryAtReserve,
            batteryMode: BatteryMode.Load,
            recentHomeUsageAbnormal: true,
            recentHomeUsageKWH: 7.5,
            q3HomeUsageKWH: 2.7,
            systemStatus: {
                ...defaultAction.systemStatus!,
                batterySOC: 20.0
            }
        };
        render(<CurrentStatus action={action} />);
        expect(screen.getByText('Battery At Reserve')).toBeInTheDocument();
        expect(screen.getByText('Holding Reserve')).toBeInTheDocument();
        expect(screen.getByText('Recent usage well above normal (7.5 vs 2.7 kWh)')).toBeInTheDocument();
    });

    it('does not render abnormal usage subvalue when recentHomeUsageAbnormal is false', () => {
        const action: Action = {
            ...defaultAction,
            reason: ActionReason.BatteryAtReserve,
            batteryMode: BatteryMode.Load,
            recentHomeUsageAbnormal: false,
            recentHomeUsageKWH: 2.5,
            q3HomeUsageKWH: 2.0,
            systemStatus: {
                ...defaultAction.systemStatus!,
                batterySOC: 20.0
            }
        };
        render(<CurrentStatus action={action} />);
        expect(screen.getByText('Battery At Reserve')).toBeInTheDocument();
        expect(screen.getByText('Holding Reserve')).toBeInTheDocument();
        expect(screen.queryByText(/Recent usage well above normal/)).not.toBeInTheDocument();
    });

    it('renders plan note summary and help button when action.plan.note is present', () => {
        const action: Action = {
            ...defaultAction,
            reason: ActionReason.BatteryAtReserve,
            batteryMode: BatteryMode.Load,
            plan: {
                tsCreated: '2026-11-30T15:00:00Z',
                horizonHours: 24,
                note: {
                    kind: 'skippedPeakCharge',
                    cause: 'wear',
                    summary: "No 12 PM peak pre-charge — savings don't outweigh losses & wear",
                    description: "Grid pre-charge for the 12–8 PM peak isn't scheduled because estimated savings don't outweigh efficiency losses and battery wear under your Balanced profile.",
                },
            },
            systemStatus: {
                ...defaultAction.systemStatus!,
                batterySOC: 35.0,
            },
        };
        render(<CurrentStatus action={action} />);
        expect(screen.getByTestId('current-status-plan-note')).toHaveTextContent(
            "No 12 PM peak pre-charge — savings don't outweigh losses & wear"
        );
        expect(screen.getByRole('button', { name: 'Plan note details' })).toBeInTheDocument();
    });

    it('suppresses plan note when abnormal usage is active', () => {
        const action: Action = {
            ...defaultAction,
            reason: ActionReason.BatteryAtReserve,
            batteryMode: BatteryMode.Load,
            recentHomeUsageAbnormal: true,
            recentHomeUsageKWH: 7.5,
            q3HomeUsageKWH: 2.7,
            plan: {
                tsCreated: '2026-11-30T15:00:00Z',
                horizonHours: 24,
                note: {
                    kind: 'skippedPeakCharge',
                    cause: 'wear',
                    summary: '12 PM peak pre-charge was skipped',
                },
            },
            systemStatus: {
                ...defaultAction.systemStatus!,
                batterySOC: 35.0,
            },
        };
        render(<CurrentStatus action={action} />);
        expect(screen.queryByTestId('current-status-plan-note')).not.toBeInTheDocument();
    });

    it('renders Direct Solar Export status correctly', () => {
        const action: Action = {
            ...defaultAction,
            reason: ActionReason.DirectExport,
            batteryMode: BatteryMode.Load,
            solarMode: SolarMode.Export,
            systemStatus: {
                ...defaultAction.systemStatus!,
                batterySOC: 60.0
            }
        };
        render(<CurrentStatus action={action} />);
        expect(screen.getByText('Direct Solar Export')).toBeInTheDocument();
        expect(screen.getByText('Exporting Solar • Home on Battery')).toBeInTheDocument();
        expect(screen.getByText('☀️')).toBeInTheDocument();
    });

    it('renders Peak Defense Standby status correctly', () => {
        const action: Action = {
            ...defaultAction,
            reason: ActionReason.DirectExport,
            batteryMode: BatteryMode.Standby,
            solarMode: SolarMode.Export,
            systemStatus: {
                ...defaultAction.systemStatus!,
                batterySOC: 25.0
            }
        };
        render(<CurrentStatus action={action} />);
        expect(screen.getByText('Peak Defense')).toBeInTheDocument();
        expect(screen.getByText('Holding Reserve • Home on Solar')).toBeInTheDocument();
        expect(screen.getByText('🛡️')).toBeInTheDocument();
    });

    it('does not render price when currentPrice has uninitialized 0001-01-01 timestamp', () => {
        const action: Action = {
            ...defaultAction,
            currentPrice: {
                tsStart: '0001-01-01T00:00:00Z',
                tsEnd: '0001-01-01T00:00:00Z',
                dollarsPerKWH: 0,
                gridUseDollarsPerKWH: 0
            }
        };
        render(<CurrentStatus action={action} />);
        expect(screen.queryByText('Price')).not.toBeInTheDocument();
    });

    it('renders -- when batterySOC is missing/undefined', () => {
        const action: Action = {
            ...defaultAction,
            systemStatus: {
                batteryKW: 0,
                solarKW: 0,
                gridKW: 0,
                homeKW: 0
            }
        };
        render(<CurrentStatus action={action} />);
        expect(screen.getByText('--')).toBeInTheDocument();
        expect(screen.queryByText('0.0%')).not.toBeInTheDocument();
    });

    it('suppresses Battery full text when action is DirectExport even with capacityAt set', () => {
        const mockNow = new Date('2026-06-15T12:00:00Z');
        vi.useFakeTimers();
        vi.setSystemTime(mockNow);

        const actionExport: Action = {
            ...defaultAction,
            reason: ActionReason.DirectExport,
            batteryMode: BatteryMode.Load,
            capacityAt: '2026-06-15T17:00:00Z',
        };
        const { rerender } = render(<CurrentStatus action={actionExport} />);
        expect(screen.queryByText(/Battery full in/)).not.toBeInTheDocument();

        const actionStandby: Action = {
            ...defaultAction,
            reason: ActionReason.DirectExport,
            batteryMode: BatteryMode.Standby,
            capacityAt: '2026-06-15T17:00:00Z',
        };
        rerender(<CurrentStatus action={actionStandby} />);
        expect(screen.queryByText(/Battery full in/)).not.toBeInTheDocument();

        vi.useRealTimers();
    });

    it('renders plan-aware subvalue when plan is in standby waiting for peak', () => {
        const action: Action = {
            ...defaultAction,
            batteryMode: BatteryMode.Standby,
            reason: ActionReason.DeficitSaveForPeak,
            plan: {
                tsCreated: '2026-06-15T12:00:00Z',
                horizonHours: 24,
                totalProjectedCost: 1.0,
                totalExportCredits: 0,
                netEconomicBenefit: 2.0,
                periods: [
                    {
                        tsStart: '2026-06-15T12:00:00Z',
                        tsEnd: '2026-06-15T16:00:00Z',
                        durationHours: 4,
                        batteryMode: BatteryMode.Standby,
                        solarMode: SolarMode.Any,
                        reason: ActionReason.DeficitSaveForPeak,
                        startSoc: 80,
                        endSoc: 80,
                        importDollars: 0.10,
                        gridImportKWH: 0,
                        gridExportKWH: 0,
                        costDollars: 0,
                    },
                    {
                        tsStart: '2026-06-15T16:00:00Z',
                        tsEnd: '2026-06-15T21:00:00Z',
                        durationHours: 5,
                        batteryMode: BatteryMode.Load,
                        solarMode: SolarMode.Any,
                        reason: ActionReason.DischargeAtPeak,
                        startSoc: 80,
                        endSoc: 20,
                        importDollars: 0.38,
                        gridImportKWH: 0,
                        gridExportKWH: 0,
                        costDollars: 0,
                    }
                ]
            }
        };
        render(<CurrentStatus action={action} />);
        expect(screen.getByText(/Saving reserve for/)).toBeInTheDocument();
        expect(screen.getByText(/peak rate/)).toBeInTheDocument();
    });

    it('renders plan-aware subvalue when plan is charging', () => {
        const action: Action = {
            ...defaultAction,
            batteryMode: BatteryMode.ChargeAny,
            currentPrice: { tsStart: '2026-06-15T01:00:00Z', tsEnd: '2026-06-15T04:00:00Z', dollarsPerKWH: 0.02, gridUseDollarsPerKWH: 0.01 },
            plan: {
                tsCreated: '2026-06-15T01:00:00Z',
                horizonHours: 24,
                totalProjectedCost: 1.0,
                totalExportCredits: 0,
                netEconomicBenefit: 2.0,
                periods: [
                    {
                        tsStart: '2026-06-15T01:00:00Z',
                        tsEnd: '2026-06-15T04:00:00Z',
                        durationHours: 3,
                        batteryMode: BatteryMode.ChargeAny,
                        solarMode: SolarMode.Any,
                        reason: ActionReason.DeficitCharge,
                        startSoc: 20,
                        endSoc: 100,
                        importDollars: 0.03,
                        gridImportKWH: 8,
                        gridExportKWH: 0,
                        costDollars: 0.24,
                    }
                ]
            }
        };
        render(<CurrentStatus action={action} />);
        expect(screen.getByText(/Charging to 100% until/)).toBeInTheDocument();
        expect(screen.getByText(/Low rate/)).toBeInTheDocument();
    });

    it('renders Solar Charging status when Load mode is charging from solar', () => {
        const action: Action = {
            ...defaultAction,
            batteryMode: BatteryMode.Load,
            reason: ActionReason.SufficientBattery,
            systemStatus: {
                ...defaultAction.systemStatus!,
                batterySOC: 78.0,
                solarKW: 6.2,
                homeKW: 1.1,
            },
            plan: {
                tsCreated: '2026-06-15T10:27:00-05:00',
                horizonHours: 24,
                totalProjectedCost: 0,
                totalExportCredits: 0.01,
                netEconomicBenefit: 2.0,
                periods: [
                    {
                        tsStart: '2026-06-15T10:27:00-05:00',
                        tsEnd: '2026-06-15T11:40:00-05:00',
                        durationHours: 1.2,
                        batteryMode: BatteryMode.Load,
                        solarMode: SolarMode.Any,
                        reason: ActionReason.SufficientBattery,
                        startSoc: 78,
                        endSoc: 100,
                        solarKWH: 4.5,
                        loadKWH: 0.8,
                        importDollars: 0.045,
                        gridImportKWH: 0,
                        gridExportKWH: 0,
                        costDollars: 0,
                    },
                ],
            },
        };
        const { container } = render(<CurrentStatus action={action} />);
        expect(screen.getByText('Solar Charging')).toBeInTheDocument();
        expect(screen.getByText('Charging from Solar')).toBeInTheDocument();
        expect(screen.getByText('Charging to 100% until 11:40 AM')).toBeInTheDocument();
        expect(container.querySelector('.current-status-card.solar-charging')).toBeInTheDocument();
    });

    it('renders Running on Solar • Battery Full when Load mode is at 100% SOC with excess solar', () => {
        const action: Action = {
            ...defaultAction,
            batteryMode: BatteryMode.Load,
            reason: ActionReason.SufficientBattery,
            systemStatus: {
                ...defaultAction.systemStatus!,
                batterySOC: 100.0,
                solarKW: 5.0,
                homeKW: 1.2,
            },
            plan: {
                tsCreated: '2026-06-15T12:00:00-05:00',
                horizonHours: 24,
                totalProjectedCost: 0,
                totalExportCredits: 0.01,
                netEconomicBenefit: 2.0,
                periods: [
                    {
                        tsStart: '2026-06-15T12:00:00-05:00',
                        tsEnd: '2026-06-15T15:00:00-05:00',
                        durationHours: 3.0,
                        batteryMode: BatteryMode.Load,
                        solarMode: SolarMode.Any,
                        reason: ActionReason.SufficientBattery,
                        startSoc: 100,
                        endSoc: 100,
                        solarKWH: 5.0,
                        loadKWH: 4.9,
                        importDollars: 0.055,
                        gridImportKWH: 0,
                        gridExportKWH: 0.1,
                        costDollars: -0.01,
                    },
                ],
            },
        };
        render(<CurrentStatus action={action} />);
        expect(screen.getByText('Self-Powered')).toBeInTheDocument();
        expect(screen.getByText('Running on Solar • Battery Full')).toBeInTheDocument();
        expect(screen.getByText('Holding at 100% on solar until 3:00 PM')).toBeInTheDocument();
    });

    it('renders EV Charging status instead of generic Hold Battery when reason is EVChargingStandby', () => {
        const action: Action = {
            ...defaultAction,
            batteryMode: BatteryMode.Standby,
            reason: ActionReason.EVChargingStandby,
            systemStatus: {
                ...defaultAction.systemStatus!,
                batterySOC: 61.9,
            },
            plan: {
                tsCreated: '2026-11-26T00:27:00-06:00',
                horizonHours: 24,
                totalProjectedCost: 1.0,
                totalExportCredits: 0,
                netEconomicBenefit: 2.0,
                periods: [
                    {
                        tsStart: '2026-11-26T00:27:00-06:00',
                        tsEnd: '2026-11-26T01:00:00-06:00',
                        durationHours: 0.55,
                        batteryMode: BatteryMode.Standby,
                        solarMode: SolarMode.Any,
                        reason: ActionReason.EVChargingStandby,
                        startSoc: 61.9,
                        endSoc: 61.9,
                        importDollars: 0.067,
                        gridImportKWH: 0,
                        gridExportKWH: 0,
                        costDollars: 0,
                    },
                    {
                        tsStart: '2026-11-26T13:00:00-06:00',
                        tsEnd: '2026-11-26T17:00:00-06:00',
                        durationHours: 4,
                        batteryMode: BatteryMode.Load,
                        solarMode: SolarMode.Any,
                        reason: ActionReason.DischargeAtPeak,
                        startSoc: 61.9,
                        endSoc: 25,
                        importDollars: 0.20,
                        gridImportKWH: 0,
                        gridExportKWH: 0,
                        costDollars: 0,
                    },
                ],
            },
        };
        const { container } = render(<CurrentStatus action={action} />);
        expect(screen.getByText('EV Charging')).toBeInTheDocument();
        expect(screen.getByText('Holding Battery for EV')).toBeInTheDocument();
        expect(screen.getByText('Charging EV from grid to preserve battery')).toBeInTheDocument();
        expect(screen.getByText('🚗')).toBeInTheDocument();
        expect(screen.queryByText('Hold Battery')).not.toBeInTheDocument();
        expect(screen.queryByText(/Saving reserve for/)).not.toBeInTheDocument();
        expect(container.querySelector('.current-status-card.standby.ev-charging')).toBeInTheDocument();
    });

    it('renders relative last-updated timestamp in the top-right corner from systemStatus or action timestamp', () => {
        const mockNow = new Date('2026-06-15T12:12:00Z');
        vi.useFakeTimers();
        vi.setSystemTime(mockNow);

        try {
            const action: Action = {
                ...defaultAction,
                timestamp: '2026-06-15T12:05:00Z',
                systemStatus: {
                    ...defaultAction.systemStatus!,
                    timestamp: '2026-06-15T12:04:00Z',
                },
            };

            const { rerender } = render(<CurrentStatus action={action} timeZone="UTC" />);
            const timeEl = screen.getByText('Updated 8 min ago');
            expect(timeEl.tagName).toBe('TIME');
            expect(timeEl).toHaveAttribute('datetime', '2026-06-15T12:04:00Z');
            expect(timeEl).toHaveAttribute('title', expect.stringContaining('Last updated at'));

            // Falls back to action.timestamp when systemStatus.timestamp is absent
            rerender(
                <CurrentStatus
                    action={{
                        ...defaultAction,
                        timestamp: '2026-06-15T12:11:40Z',
                    }}
                    timeZone="UTC"
                />
            );
            expect(screen.getByText('Updated just now')).toBeInTheDocument();

            // Renders singular hour when 60-119 minutes old
            rerender(
                <CurrentStatus
                    action={{
                        ...defaultAction,
                        timestamp: '2026-06-15T11:00:00Z',
                    }}
                    timeZone="UTC"
                />
            );
            expect(screen.getByText('Updated 1 hr ago')).toBeInTheDocument();

            // Renders hours when >= 120 minutes old
            rerender(
                <CurrentStatus
                    action={{
                        ...defaultAction,
                        timestamp: '2026-06-15T10:00:00Z',
                    }}
                    timeZone="UTC"
                />
            );
            expect(screen.getByText('Updated 2 hrs ago')).toBeInTheDocument();

            // Renders multi-day with date included in hover title
            rerender(
                <CurrentStatus
                    action={{
                        ...defaultAction,
                        timestamp: '2026-06-13T10:00:00Z',
                    }}
                    timeZone="UTC"
                />
            );
            const daysEl = screen.getByText('Updated 2 days ago');
            expect(daysEl).toHaveAttribute('title', expect.stringContaining('Jun'));

            // Clock skew (future timestamp) renders "Updated just now"
            rerender(
                <CurrentStatus
                    action={{
                        ...defaultAction,
                        timestamp: '2026-06-15T12:15:00Z',
                    }}
                    timeZone="UTC"
                />
            );
            expect(screen.getByText('Updated just now')).toBeInTheDocument();

            // Unparseable systemStatus.timestamp falls back to action.timestamp
            rerender(
                <CurrentStatus
                    action={{
                        ...defaultAction,
                        timestamp: '2026-06-15T12:07:00Z',
                        systemStatus: {
                            ...defaultAction.systemStatus!,
                            timestamp: 'not-a-timestamp',
                        },
                    }}
                    timeZone="UTC"
                />
            );
            expect(screen.getByText('Updated 5 min ago')).toBeInTheDocument();

            // Zero / missing timestamps omit the <time> element
            rerender(
                <CurrentStatus
                    action={{
                        ...defaultAction,
                        timestamp: '0001-01-01T00:00:00Z',
                    }}
                    timeZone="UTC"
                />
            );
            expect(screen.queryByText(/Updated/)).not.toBeInTheDocument();

            // Renders in paused state as well
            rerender(
                <CurrentStatus
                    action={{
                        ...defaultAction,
                        paused: true,
                        timestamp: '2026-06-15T12:02:00Z',
                    }}
                    timeZone="UTC"
                />
            );
            expect(screen.getByText('Updated 10 min ago')).toBeInTheDocument();
        } finally {
            vi.useRealTimers();
        }
    });
});
