import React, { useEffect, useState } from 'react';
import { Meter } from '@base-ui/react/meter';
import { type Action, BatteryMode, SolarMode, ActionReason } from '../api';
import { getBatteryModeLabel, isZeroTime, getPlanStatusSubvalue, getActionLoadSubType, formatTime } from '../utils/dashboardUtils';
import { HelpButton } from './HelpButton';

interface CurrentStatusProps {
    action: Action;
    currencySymbol?: string;
    timeZone?: string;
}

function getValidTimestamp(ts: string | undefined): string | undefined {
    if (!ts || isZeroTime(ts)) return undefined;
    return Number.isFinite(Date.parse(ts)) ? ts : undefined;
}

function formatUpdatedAgo(ts: string | undefined, nowMs: number): string | null {
    if (!ts || isZeroTime(ts)) return null;
    const tsMs = Date.parse(ts);
    if (!Number.isFinite(tsMs)) return null;
    const diffMin = Math.floor((nowMs - tsMs) / 60000);
    if (diffMin < 1) return 'Updated just now';
    if (diffMin < 60) return `Updated ${diffMin} min ago`;
    if (diffMin < 24 * 60) {
        const hours = Math.floor(diffMin / 60);
        return `Updated ${hours} hr${hours === 1 ? '' : 's'} ago`;
    }
    const days = Math.floor(diffMin / (24 * 60));
    return `Updated ${days} day${days === 1 ? '' : 's'} ago`;
}

function formatUpdatedTitle(ts: string, nowMs: number, timeZone?: string): string {
    const tsMs = Date.parse(ts);
    if (Number.isFinite(tsMs) && nowMs - tsMs >= 24 * 60 * 60 * 1000) {
        try {
            const formatted = new Date(tsMs).toLocaleString(undefined, {
                month: 'short',
                day: 'numeric',
                hour: 'numeric',
                minute: '2-digit',
                ...(timeZone ? { timeZone } : {}),
            });
            return `Last updated ${formatted}`;
        } catch {
            // Fall through to time-only format if timeZone is invalid
        }
    }
    return `Last updated at ${formatTime(ts, ts, timeZone)}`;
}

const CurrentStatus: React.FC<CurrentStatusProps> = ({ action, currencySymbol = '$', timeZone }) => {
    const updatedTs = getValidTimestamp(action.systemStatus?.timestamp) ?? getValidTimestamp(action.timestamp);
    const [nowMs, setNowMs] = useState(() => Date.now());

    useEffect(() => {
        const tick = () => setNowMs(Date.now());
        const id = window.setInterval(tick, 60_000);
        const handleVisibilityChange = () => {
            if (document.visibilityState === 'visible') {
                tick();
            }
        };
        document.addEventListener('visibilitychange', handleVisibilityChange);
        return () => {
            window.clearInterval(id);
            document.removeEventListener('visibilitychange', handleVisibilityChange);
        };
    }, []);

    const hasSOC = action.systemStatus?.batterySOC !== undefined && action.systemStatus?.batterySOC !== null;
    const soc = hasSOC ? action.systemStatus!.batterySOC! : 0;
    const isUninitializedPrice = Boolean(action.currentPrice?.tsStart?.startsWith('0001-01-01') || action.currentPrice?.tsEnd?.startsWith('0001-01-01'));
    const hasPrice = action.currentPrice !== undefined && !isUninitializedPrice;
    const price = hasPrice ? (action.currentPrice!.dollarsPerKWH + (action.currentPrice!.gridUseDollarsPerKWH || 0)) : 0;

    const updatedAgoText = formatUpdatedAgo(updatedTs, nowMs);
    const updatedTitle = updatedTs ? formatUpdatedTitle(updatedTs, nowMs, timeZone) : undefined;

    const renderUpdatedTimestamp = () => {
        if (!updatedAgoText || !updatedTs) return null;
        return (
            <time className="status-updated" dateTime={updatedTs} title={updatedTitle}>
                {updatedAgoText}
            </time>
        );
    };

    const renderBatteryMetric = () => (
        <div className="metric">
            <span className="metric-label">Battery</span>
            {hasSOC ? (
                <>
                    <span className="metric-value">{soc.toFixed(1)}%</span>
                    <Meter.Root className="battery-bar" value={soc} min={0} max={100} aria-label="Battery Percentage">
                        <Meter.Track className="battery-track">
                            <Meter.Indicator className="battery-fill" />
                        </Meter.Track>
                    </Meter.Root>
                </>
            ) : (
                <span className="metric-value">--</span>
            )}
        </div>
    );

    if (action.paused) {
        return (
            <div className="current-status-card paused">
                {renderUpdatedTimestamp()}
                <div className="status-main">
                    <div className="status-icon">
                        <span className="icon" aria-hidden="true">⏸️</span>
                    </div>
                    <div className="status-info">
                        <span className="status-label">System Paused</span>
                        <span className="status-value">Automation is currently paused</span>
                    </div>
                </div>
                <div className="status-metrics">
                    {renderBatteryMetric()}
                    {hasPrice && (
                        <div className="metric">
                            <span className="metric-label">Price</span>
                            <span className="metric-value">{currencySymbol} {price.toFixed(3)}<small>/kWh</small></span>
                        </div>
                    )}
                </div>
            </div>
        );
    }

    if (action.systemStatus?.gridUnavailable) {
        return (
            <div className="current-status-card grid-unavailable">
                {renderUpdatedTimestamp()}
                <div className="status-main">
                    <div className="status-icon">
                        <span className="icon" aria-hidden="true">⚠️</span>
                    </div>
                    <div className="status-info">
                        <span className="status-label">Grid Unavailable</span>
                        <span className="status-value">Grid is currently down</span>
                    </div>
                </div>
                <div className="status-metrics">
                    {renderBatteryMetric()}
                </div>
            </div>
        );
    }

    if (action.systemStatus?.vppActive) {
        const vppKW = action.systemStatus?.vppKW || 0;
        return (
            <div className="current-status-card vpp">
                {renderUpdatedTimestamp()}
                <div className="status-main">
                    <div className="status-icon">
                        <span className="icon" aria-hidden="true">🔌</span>
                    </div>
                    <div className="status-info">
                        <span className="status-label">VPP Event Active</span>
                        <span className="status-value">Grid Services active ({vppKW.toFixed(1)} kW)</span>
                    </div>
                </div>
                <div className="status-metrics">
                    {renderBatteryMetric()}
                    {hasPrice && (
                        <div className="metric">
                            <span className="metric-label">Price</span>
                            <span className="metric-value">{currencySymbol} {price.toFixed(3)}<small>/kWh</small></span>
                        </div>
                    )}
                </div>
            </div>
        );
    }

    const isBatteryAtReserve = action.reason === ActionReason.BatteryAtReserve;
    const isEVChargingStandby = action.reason === ActionReason.EVChargingStandby;
    const isDirectExportReason = action.reason === ActionReason.DirectExport;
    const isDirectBatteryExport = isDirectExportReason && action.batteryMode === BatteryMode.Export;
    const isDirectSolarExportStandby = isDirectExportReason && action.batteryMode === BatteryMode.Standby;
    const isDirectSolarExport = isDirectExportReason && !isDirectBatteryExport && !isDirectSolarExportStandby;

    const effectiveBatteryMode = action.targetBatteryMode
        ? action.targetBatteryMode
        : action.batteryMode;
    const mode = effectiveBatteryMode;
    const loadSubType = getActionLoadSubType(action);
    const isSolarCharging = mode === BatteryMode.Load && loadSubType === 'solarCharge';
    const isSolarFull = mode === BatteryMode.Load && loadSubType === 'solarFull';

    let state: 'charging' | 'discharging' | 'standby' = 'standby';
    if (isBatteryAtReserve || isEVChargingStandby || isDirectSolarExportStandby) {
        state = 'standby';
    } else if (isSolarCharging) {
        state = 'charging';
    } else if (mode === BatteryMode.Load || mode === BatteryMode.Export) {
        state = 'discharging';
    } else if (mode === BatteryMode.ChargeAny) {
        state = 'charging';
    }

    const capacityAt = action.capacityAt ? new Date(action.capacityAt) : null;
    const deficitAt = action.deficitAt ? new Date(action.deficitAt) : null;

    const isValidDate = (d: Date | null) => {
        return d && !isNaN(d.getTime()) && d.getFullYear() > 1970;
    };

    const formatDuration = (ms: number): string => {
        const minutes = Math.round(ms / 60000);
        if (minutes < 1) {
            return 'less than a minute';
        }
        if (minutes < 60) {
            return `${minutes} minute${minutes === 1 ? '' : 's'}`;
        }
        const hours = Math.round(minutes / 60);
        return `${hours} hour${hours === 1 ? '' : 's'}`;
    };

    const now = new Date();
    const capacityMs = (capacityAt && isValidDate(capacityAt)) ? capacityAt.getTime() - now.getTime() : null;
    const deficitMs = (deficitAt && isValidDate(deficitAt)) ? deficitAt.getTime() - now.getTime() : null;

    let timeRemainingText = '';
    const capValid = capacityMs !== null && capacityMs > 0;
    const defValid = deficitMs !== null && deficitMs > 0;

    if (defValid) {
        timeRemainingText = `Battery empty in ${formatDuration(deficitMs)}`;
    } else if (capValid && !isDirectExportReason) {
        timeRemainingText = `Battery full in ${formatDuration(capacityMs)}`;
    }

    const refTs = (action.systemTimestamp && !isZeroTime(action.systemTimestamp)) ? action.systemTimestamp : action.systemStatus?.timestamp;
    const planSubvalue = getPlanStatusSubvalue(action, refTs, currencySymbol, timeZone);

    const isAbnormalUsage = isBatteryAtReserve &&
        Boolean(action.recentHomeUsageAbnormal) &&
        action.recentHomeUsageKWH != null &&
        action.q3HomeUsageKWH != null;

    let statusSubvalueText = timeRemainingText;
    if (isAbnormalUsage) {
        statusSubvalueText = `Recent usage well above normal (${action.recentHomeUsageKWH!.toFixed(1)} vs ${action.q3HomeUsageKWH!.toFixed(1)} kWh)`;
    } else if (isEVChargingStandby) {
        statusSubvalueText = 'Charging EV from grid to preserve battery';
    } else if (defValid && deficitMs <= 60 * 60 * 1000) {
        statusSubvalueText = timeRemainingText;
    } else if (planSubvalue) {
        statusSubvalueText = planSubvalue;
    }

    const statusLabel = isDirectBatteryExport
        ? (action.solarMode === SolarMode.Export ? 'Direct Battery & Solar Export' : 'Direct Battery Export')
        : isDirectSolarExport
        ? 'Direct Solar Export'
        : isDirectSolarExportStandby
        ? 'Peak Defense'
        : isEVChargingStandby
        ? 'EV Charging'
        : isBatteryAtReserve
        ? 'Battery At Reserve'
        : isSolarCharging
        ? 'Solar Charging'
        : state === 'discharging'
        ? 'Self-Powered'
        : `System ${state.charAt(0).toUpperCase() + state.slice(1)}`;

    const statusValue = isDirectBatteryExport
        ? (action.solarMode === SolarMode.Export ? 'Exporting Battery & Solar' : 'Exporting Battery to Grid')
        : isDirectSolarExport
        ? 'Exporting Solar • Home on Battery'
        : isDirectSolarExportStandby
        ? 'Holding Reserve • Home on Solar'
        : isEVChargingStandby
        ? 'Holding Battery for EV'
        : isBatteryAtReserve
        ? 'Holding Reserve'
        : isSolarCharging
        ? 'Charging from Solar'
        : isSolarFull
        ? 'Running on Solar • Battery Full'
        : state === 'discharging'
        ? 'Rely on Solar & Battery'
        : getBatteryModeLabel(mode);

    const planNote = !isAbnormalUsage && action.plan?.note?.summary ? action.plan.note : undefined;

    return (
        <div className={`current-status-card ${state}${isSolarCharging ? ' solar-charging' : ''}${isEVChargingStandby ? ' ev-charging' : ''}`}>
            {renderUpdatedTimestamp()}
            <div className="status-main">
                <div className="status-icon">
                    {isDirectBatteryExport ? (
                        <span className="icon" aria-hidden="true">⚡</span>
                    ) : isDirectSolarExport || isSolarCharging || isSolarFull ? (
                        <span className="icon" aria-hidden="true">☀️</span>
                    ) : isDirectSolarExportStandby ? (
                        <span className="icon" aria-hidden="true">🛡️</span>
                    ) : isEVChargingStandby ? (
                        <span className="icon" aria-hidden="true">🚗</span>
                    ) : isBatteryAtReserve ? (
                        <span className="icon" aria-hidden="true">🔋</span>
                    ) : (
                        <>
                            {state === 'charging' && <span className="icon" aria-hidden="true">⚡</span>}
                            {state === 'discharging' && <span className="icon" aria-hidden="true">🏠</span>}
                            {state === 'standby' && <span className="icon" aria-hidden="true">⏲️</span>}
                        </>
                    )}
                </div>
                <div className="status-info">
                    <span className="status-label">{statusLabel}</span>
                    <span className="status-value">{statusValue}</span>
                    {statusSubvalueText && (
                        <span className="status-subvalue">{statusSubvalueText}</span>
                    )}
                    {planNote && (
                        <span className="status-plan-note" data-testid="current-status-plan-note">
                            <span>{planNote.summary}</span>
                            {planNote.description && (
                                <HelpButton
                                    title="Plan Note"
                                    description={planNote.description}
                                    ariaLabel="Plan note details"
                                />
                            )}
                        </span>
                    )}
                </div>
            </div>
            <div className="status-metrics">
                {renderBatteryMetric()}
                {hasPrice && (
                    <div className="metric">
                        <span className="metric-label">Price</span>
                        <span className="metric-value">{currencySymbol} {price.toFixed(3)}<small>/kWh</small></span>
                    </div>
                )}
            </div>
        </div>
    );
};

export default CurrentStatus;
