import React, { useEffect, useState, useCallback, useRef } from 'react';
import { Dialog } from '@base-ui/react/dialog';
import { Field } from '@base-ui/react/field';
import { Switch } from '@base-ui/react/switch';
import { Select } from '@base-ui/react/select';
import {
    MAX_PUSH_SUBSCRIPTIONS,
    fetchNotificationSubscriptions,
    fetchSettings,
    updateNotificationSettings,
    fetchVAPIDPublicKey,
    subscribePushNotification,
    unsubscribePushNotification,
    type Settings,
    type UserSite,
    type UserNotificationSettings,
    type PushSubscription,
    type MorningSummaryFlavor,
    type EveningSummaryFlavor,
    type AnomalyAlertSensitivity,
    type AlertSensitivity
} from '../api';
import { HelpButton } from './HelpButton';
import {
    isIOSDevice,
    hasNotificationSupport,
    isPushSupportedInBrowser,
    isAndroidBrowserTab,
    isStandalone,
    isAndroidDevice,
    getDeferredInstallPrompt,
    promptInstallApp,
    subscribeInstallPrompt
} from '../utils/pwaUtils';
import { formatHour12 } from '../utils/dashboardUtils';
import './NotificationModal.css';

interface NotificationModalProps {
    open: boolean;
    onClose: () => void;
    siteID?: string;
    siteName?: string;
    sites?: UserSite[];
    settings?: Settings | null;
    currentUserID?: string;
    onSaved?: () => void;
}

const flavorPreviews: Record<MorningSummaryFlavor, { name: string; desc: string; title: string; body: string }> = {
    metrics_heavy: {
        name: 'Metrics Heavy',
        desc: 'Comprehensive data with SOC kWh, solar percentage comparison, and full-charge ETA.',
        title: '🔋 74% SOC (10.1 kWh) • ☀️ 38.4 kWh Solar',
        body: 'Forecast: +15% vs yesterday. Full charge expected by 1:15 PM.'
    },
    home_planner: {
        name: 'Home Planner',
        desc: 'Clear solar outlook and battery expectations for the day.',
        title: '☀️ Great Solar Day Ahead',
        body: 'Battery at 74%. Full battery expected by 1:15 PM.'
    },
    executive: {
        name: 'Executive Summary',
        desc: 'High-level snapshot highlighting solar generation and battery status.',
        title: '☀️ 38.0 kWh Solar Expected • 🔋 74% SOC',
        body: 'Great solar today; battery will fully top off by 1:15 PM.'
    },
    pilot: {
        name: 'Autonomous Pilot',
        desc: 'Automation-focused outlook showing forecasted solar, battery refill timing, and daytime self-consumption plan.',
        title: '🤖 RateRudder: Morning Outlook',
        body: 'Battery at 74%. Forecast shows 38.0 kWh solar refilling battery by 1:15 PM. Optimizing daytime self-consumption.'
    }
};

const eveningFlavorPreviews: Record<EveningSummaryFlavor, { name: string; desc: string; title: string; body: string }> = {
    metrics_heavy: {
        name: 'Metrics Heavy',
        desc: 'End-of-day totals for solar generation, home usage, grid export/import, and overnight battery projection.',
        title: '🌙 38.4 kWh Solar • 🔋 85% SOC (11.6 kWh)',
        body: 'Today: 38.4 kWh solar, 22.1 kWh home (12.0 kWh exported). Battery: 11.6 kWh powers home through sunrise.'
    },
    home_planner: {
        name: 'Home Planner',
        desc: 'Actionable evening status on how long the battery will last overnight.',
        title: '🌙 Evening Energy Wrap-up',
        body: 'Battery at 85% (11.6 kWh). Projected to supply home until ~1:15 AM.'
    },
    executive: {
        name: 'Executive Summary',
        desc: 'Concise daily recap highlighting solar harvest and overnight battery status.',
        title: '🌙 38.4 kWh Solar Today • 🔋 85% SOC',
        body: 'Solar generated 38.4 kWh today with 12.0 kWh exported to the grid. Battery entering night at 85%.'
    },
    pilot: {
        name: 'Autonomous Pilot',
        desc: 'Automation-focused wrap-up summarizing solar managed today and overnight battery duration or scheduled grid charging.',
        title: '🤖 RateRudder: Evening Wrap-up',
        body: 'Automated battery managed 38.4 kWh solar today. Stored 11.6 kWh projected to power home through sunrise.'
    }
};

const priceSpikeLabels: Record<string, string> = {
    '': 'Disabled',
    disabled: 'Disabled',
    low: 'Low Sensitivity',
    medium: 'Medium Sensitivity',
    high: 'High Sensitivity'
};

const solarUnderproductionLabels: Record<string, string> = {
    '': 'Disabled',
    disabled: 'Disabled',
    low: 'Low Sensitivity',
    medium: 'Medium Sensitivity',
    high: 'High Sensitivity'
};

const highHomeLoadLabels: Record<string, string> = {
    '': 'Disabled',
    disabled: 'Disabled',
    low: 'Low Sensitivity',
    medium: 'Medium Sensitivity',
    high: 'High Sensitivity'
};

const alertSensitivityLabels: Record<AlertSensitivity, string> = {
    disabled: 'Disabled',
    low: 'Low Sensitivity',
    medium: 'Medium Sensitivity',
    high: 'High Sensitivity'
};

const normalizePerAlertSensitivity = (val?: AnomalyAlertSensitivity): AnomalyAlertSensitivity =>
    (!val || val === 'disabled') ? '' : val;

interface NotificationSampleProps {
    headerLabel?: string;
    title: string;
    body: string;
}

const NotificationSample: React.FC<NotificationSampleProps> = ({ headerLabel = 'Sample Notification', title, body }) => (
    <div className="notification-preview-box" style={{ marginTop: '0.75rem', marginBottom: '0.5rem' }}>
        <div className="notification-preview-header">
            <span>{headerLabel}</span>
        </div>
        <div className="notification-preview-card">
            <div className="notification-preview-icon">
                <img src="/logo_192.png" alt="RateRudder" />
            </div>
            <div className="notification-preview-text">
                <div className="notification-preview-title">{title}</div>
                <div className="notification-preview-body">{body}</div>
            </div>
        </div>
    </div>
);

const getDeviceName = (ua?: string, appType?: string, isCurrentStandalone?: boolean): string => {
    if (!ua) return (appType === 'webapk' || appType === 'standalone' || isCurrentStandalone) ? 'RateRudder App' : 'Web Browser';
    const isApp = Boolean(
        appType === 'webapk' ||
        appType === 'standalone' ||
        isCurrentStandalone ||
        ua.includes('WebAPK') ||
        ua.includes('Standalone')
    );
    if (ua.includes('iPhone')) return isApp ? 'RateRudder App (iPhone)' : 'Safari on iPhone';
    if (ua.includes('iPad')) return isApp ? 'RateRudder App (iPad)' : 'Safari on iPad';
    if (ua.includes('Android')) {
        if (isApp) return 'RateRudder App (Android)';
        if (ua.includes('Chrome')) return 'Chrome on Android';
        if (ua.includes('Firefox')) return 'Firefox on Android';
        return 'Android Browser';
    }
    if (ua.includes('Macintosh')) {
        if (isApp) return 'RateRudder App (Mac)';
        if (ua.includes('Chrome')) return 'Chrome on Mac';
        if (ua.includes('Safari')) return 'Safari on Mac';
        if (ua.includes('Firefox')) return 'Firefox on Mac';
        return 'Mac Browser';
    }
    if (ua.includes('Windows')) {
        if (isApp) return 'RateRudder App (Windows)';
        if (ua.includes('Edg')) return 'Edge on Windows';
        if (ua.includes('Chrome')) return 'Chrome on Windows';
        if (ua.includes('Firefox')) return 'Firefox on Windows';
        return 'Windows Browser';
    }
    return isApp ? 'RateRudder App' : 'Web Browser';
};

const defaultSettingsValues: UserNotificationSettings = {
    allAlertSensitivity: 'medium',
    morningSummaryEnabled: false,
    morningSummaryHour: 7,
    morningSummaryFlavor: 'home_planner',
    eveningSummaryEnabled: false,
    eveningSummaryHour: 20,
    eveningSummaryFlavor: 'home_planner',
    gridOutageAlert: true,
    priceSpikeAlert: 'medium',
    solarUnderproductionAlert: 'medium',
    highHomeLoadAlert: 'medium',
    vppDispatchAlert: true,
    quietPeriods: []
};

const extractInitialNotificationSettings = (
    sourceSettings: Settings | null | undefined,
    currentUserID?: string
): UserNotificationSettings => {
    const uid = currentUserID || '';
    const server = uid
        ? sourceSettings?.notifications?.[uid]
        : ((sourceSettings?.notifications && Object.values(sourceSettings.notifications).length > 0)
            ? Object.values(sourceSettings.notifications)[0]
            : (sourceSettings as (Settings & { settings?: UserNotificationSettings }) | null | undefined)?.settings);
    const hasLegacyCustomAlerts = Boolean(server && (
        server.gridOutageAlert !== undefined ||
        server.priceSpikeAlert !== undefined ||
        server.solarUnderproductionAlert !== undefined ||
        server.highHomeLoadAlert !== undefined ||
        server.vppDispatchAlert !== undefined
    ));
    const allAlertSensitivity: AlertSensitivity | '' = server?.allAlertSensitivity !== undefined
        ? (server.allAlertSensitivity || '')
        : (hasLegacyCustomAlerts ? '' : (defaultSettingsValues.allAlertSensitivity ?? 'medium'));
    return server ? {
        allAlertSensitivity,
        morningSummaryEnabled: server.morningSummaryEnabled ?? defaultSettingsValues.morningSummaryEnabled,
        morningSummaryHour: (server.morningSummaryHour !== undefined && server.morningSummaryHour !== null && (server.morningSummaryHour !== 0 || server.morningSummaryEnabled))
            ? server.morningSummaryHour
            : defaultSettingsValues.morningSummaryHour,
        morningSummaryFlavor: server.morningSummaryFlavor || defaultSettingsValues.morningSummaryFlavor,
        eveningSummaryEnabled: server.eveningSummaryEnabled ?? defaultSettingsValues.eveningSummaryEnabled,
        eveningSummaryHour: (server.eveningSummaryHour !== undefined && server.eveningSummaryHour !== null && (server.eveningSummaryHour !== 0 || server.eveningSummaryEnabled))
            ? server.eveningSummaryHour
            : defaultSettingsValues.eveningSummaryHour,
        eveningSummaryFlavor: server.eveningSummaryFlavor || defaultSettingsValues.eveningSummaryFlavor,
        gridOutageAlert: server.gridOutageAlert ?? defaultSettingsValues.gridOutageAlert,
        priceSpikeAlert: normalizePerAlertSensitivity(server.priceSpikeAlert),
        solarUnderproductionAlert: normalizePerAlertSensitivity(server.solarUnderproductionAlert),
        highHomeLoadAlert: normalizePerAlertSensitivity(server.highHomeLoadAlert),
        vppDispatchAlert: server.vppDispatchAlert ?? defaultSettingsValues.vppDispatchAlert,
        quietPeriods: server.quietPeriods || [],
    } : defaultSettingsValues;
};

const normalizeSettingsForCompare = (s: UserNotificationSettings): UserNotificationSettings => ({
    allAlertSensitivity: s.allAlertSensitivity ?? '',
    morningSummaryEnabled: Boolean(s.morningSummaryEnabled),
    morningSummaryHour: s.morningSummaryHour ?? defaultSettingsValues.morningSummaryHour,
    morningSummaryFlavor: s.morningSummaryFlavor || defaultSettingsValues.morningSummaryFlavor,
    eveningSummaryEnabled: Boolean(s.eveningSummaryEnabled),
    eveningSummaryHour: s.eveningSummaryHour ?? defaultSettingsValues.eveningSummaryHour,
    eveningSummaryFlavor: s.eveningSummaryFlavor || defaultSettingsValues.eveningSummaryFlavor,
    gridOutageAlert: Boolean(s.gridOutageAlert),
    priceSpikeAlert: normalizePerAlertSensitivity(s.priceSpikeAlert),
    solarUnderproductionAlert: normalizePerAlertSensitivity(s.solarUnderproductionAlert),
    highHomeLoadAlert: normalizePerAlertSensitivity(s.highHomeLoadAlert),
    vppDispatchAlert: Boolean(s.vppDispatchAlert),
    quietPeriods: s.quietPeriods || [],
});

const areNotificationSettingsEqual = (a: UserNotificationSettings, b: UserNotificationSettings): boolean =>
    JSON.stringify(normalizeSettingsForCompare(a)) === JSON.stringify(normalizeSettingsForCompare(b));

const resolveInitialSiteID = (propSiteID?: string, propSites?: UserSite[]): string => {
    if (propSiteID && propSiteID !== 'ALL') {
        return propSiteID;
    }
    if (propSiteID === 'ALL' && propSites && propSites.length > 0) {
        return propSites[0].id;
    }
    return propSiteID || '';
};

export const NotificationModal: React.FC<NotificationModalProps> = ({
    open,
    onClose,
    siteID,
    siteName,
    sites,
    settings,
    currentUserID,
    onSaved
}) => {
    const [activeSiteID, setActiveSiteID] = useState<string>(() => resolveInitialSiteID(siteID, sites));
    const [savedSettings, setSavedSettings] = useState<UserNotificationSettings>(defaultSettingsValues);
    const [draftSettings, setDraftSettings] = useState<UserNotificationSettings>(defaultSettingsValues);
    const [subscriptions, setSubscriptions] = useState<PushSubscription[]>([]);
    const [vapidEnabled, setVapidEnabled] = useState(true);
    const [isSubscribedLocally, setIsSubscribedLocally] = useState(false);
    const [localEndpoint, setLocalEndpoint] = useState<string | null>(null);
    const [editMorning, setEditMorning] = useState(false);
    const [editEvening, setEditEvening] = useState(false);
    const [permission, setPermission] = useState<NotificationPermission>(() => {
        return typeof Notification !== 'undefined' ? Notification.permission : 'default';
    });
    const [loading, setLoading] = useState(Boolean(open && siteID));
    const [siteLoading, setSiteLoading] = useState(false);
    const [siteLoadError, setSiteLoadError] = useState(false);
    const [saving, setSaving] = useState(false);
    const [subscribing, setSubscribing] = useState(false);
    const [removingEndpoint, setRemovingEndpoint] = useState<string | null>(null);
    const [error, setError] = useState<string | null>(null);

    const siteRequestSeqRef = useRef(0);
    const activeSiteIDRef = useRef(activeSiteID);
    const loadedSiteIDRef = useRef(activeSiteID);
    const openRef = useRef(open);

    const isActiveAllSites = activeSiteID === 'ALL';
    const showInlineSiteSelector = Boolean(sites && (sites.length > 1 || (siteID === 'ALL' && sites.length > 0)));
    const isMultiSiteUser = Boolean(sites && sites.length > 1);
    const activeSiteObj = sites?.find(s => s.id === activeSiteID);
    const activeSiteName = activeSiteObj
        ? (activeSiteObj.name || activeSiteObj.id)
        : (activeSiteID === siteID ? (siteName || activeSiteID) : activeSiteID);
    const previewSitePrefix = isMultiSiteUser && activeSiteName ? `[${activeSiteName}] ` : '';

    const hasAnyDeviceConnected = isSubscribedLocally || subscriptions.length > 0;
    const atDeviceLimit = subscriptions.length >= MAX_PUSH_SUBSCRIPTIONS;
    const isRealtimeAlertsActive = draftSettings.allAlertSensitivity
        ? draftSettings.allAlertSensitivity !== 'disabled'
        : Boolean(
            draftSettings.gridOutageAlert ||
            draftSettings.priceSpikeAlert ||
            draftSettings.solarUnderproductionAlert ||
            draftSettings.highHomeLoadAlert ||
            draftSettings.vppDispatchAlert
        );
    const hasUnsavedChanges = !loading && !siteLoading && !siteLoadError && !isActiveAllSites && hasAnyDeviceConnected && !areNotificationSettingsEqual(draftSettings, savedSettings);
    const hasUnsavedChangesRef = useRef(hasUnsavedChanges);
    useEffect(() => {
        hasUnsavedChangesRef.current = hasUnsavedChanges;
    }, [hasUnsavedChanges]);

    useEffect(() => {
        activeSiteIDRef.current = activeSiteID;
    }, [activeSiteID]);

    useEffect(() => {
        openRef.current = open;
        if (!open) {
            siteRequestSeqRef.current += 1;
        }
    }, [open]);

    useEffect(() => {
        if (open && activeSiteID && !loading && !siteLoading && !siteLoadError) {
            loadedSiteIDRef.current = activeSiteID;
        }
    }, [open, activeSiteID, loading, siteLoading, siteLoadError]);

    const isIOS = isIOSDevice();
    const hasNotifications = hasNotificationSupport();
    const isPushSupported = isPushSupportedInBrowser();
    const isIOSWithoutNotifications = isIOS && isPushSupported && !hasNotifications;
    const isAndroidBrowser = isAndroidBrowserTab();
    const [canPromptInstall, setCanPromptInstall] = useState<boolean>(() => Boolean(getDeferredInstallPrompt()));

    useEffect(() => {
        return subscribeInstallPrompt((prompt) => {
            setCanPromptInstall(Boolean(prompt));
        });
    }, []);

    const handleInstallApp = async () => {
        await promptInstallApp();
    };

    const checkLocalSubscription = useCallback(async (knownSubscriptions?: PushSubscription[]) => {
        if (typeof window !== 'undefined' && 'serviceWorker' in navigator && 'PushManager' in window) {
            try {
                const reg = await navigator.serviceWorker.ready;
                const sub = await reg.pushManager.getSubscription();
                if (!sub) {
                    setIsSubscribedLocally(false);
                    setLocalEndpoint(null);
                    return;
                }
                // If knownSubscriptions was provided, verify this browser's subscription is registered
                if (knownSubscriptions) {
                    const isRegistered = knownSubscriptions.some(s => s.endpoint === sub.endpoint);
                    if (!isRegistered) {
                        try {
                            await sub.unsubscribe();
                        } catch {
                            // ignore cleanup failure
                        }
                        setIsSubscribedLocally(false);
                        setLocalEndpoint(null);
                        return;
                    }
                }
                setIsSubscribedLocally(true);
                setLocalEndpoint(sub.endpoint);
            } catch {
                setIsSubscribedLocally(false);
                setLocalEndpoint(null);
            }
        }
    }, []);

    const initialTargetSiteID = resolveInitialSiteID(siteID, sites);
    const [prevOpen, setPrevOpen] = useState(open);
    const [prevSiteID, setPrevSiteID] = useState(siteID);
    if (open !== prevOpen || siteID !== prevSiteID) {
        const wasOpen = prevOpen;
        setPrevOpen(open);
        setPrevSiteID(siteID);
        if (open && (!wasOpen || siteID !== prevSiteID)) {
            setActiveSiteID(initialTargetSiteID);
            setSiteLoading(false);
            setSiteLoadError(false);
            setEditMorning(false);
            setEditEvening(false);
            setError(null);
            setLoading(Boolean(siteID || initialTargetSiteID));
        }
    }

    const [prevSettings, setPrevSettings] = useState(settings);
    if (settings !== prevSettings) {
        setPrevSettings(settings);
        if (open && settings && !siteLoading && activeSiteID === siteID && activeSiteID !== 'ALL') {
            const nextInitial = extractInitialNotificationSettings(settings, currentUserID);
            const wasDirty = !loading && !siteLoading && !siteLoadError && hasAnyDeviceConnected && !areNotificationSettingsEqual(draftSettings, savedSettings);
            setSiteLoadError(false);
            setSavedSettings(nextInitial);
            if (!wasDirty) {
                setDraftSettings(nextInitial);
            }
        }
    }

    const settingsRef = useRef(settings);
    useEffect(() => {
        settingsRef.current = settings;
    }, [settings]);

    useEffect(() => {
        if (!open || !initialTargetSiteID) {
            return;
        }
        let active = true;
        activeSiteIDRef.current = initialTargetSiteID;
        loadedSiteIDRef.current = initialTargetSiteID;
        const reqSeq = ++siteRequestSeqRef.current;
        const load = async () => {
            try {
                const subRes = await fetchNotificationSubscriptions();
                if (!active) return;
                const serverSubs = subRes.subscriptions || [];
                setSubscriptions(serverSubs);
                setVapidEnabled(subRes.notificationsEnabled ?? true);

                if (reqSeq === siteRequestSeqRef.current) {
                    let resolvedSettings: Settings | null | undefined = initialTargetSiteID === siteID ? settingsRef.current : null;
                    let loadFailed = false;
                    if (initialTargetSiteID !== 'ALL' && !resolvedSettings && typeof fetchSettings === 'function') {
                        try {
                            const fetched = await fetchSettings(initialTargetSiteID);
                            if (fetched) {
                                resolvedSettings = fetched;
                            }
                        } catch (fetchErr) {
                            console.error('Failed to fetch site notification settings', fetchErr);
                            loadFailed = true;
                            if (active && reqSeq === siteRequestSeqRef.current) {
                                setSiteLoadError(true);
                                setError((fetchErr instanceof Error && fetchErr.message) || 'Failed to load site notification preferences');
                            }
                        }
                    }
                    if (active && reqSeq === siteRequestSeqRef.current) {
                        if (!loadFailed) {
                            loadedSiteIDRef.current = initialTargetSiteID;
                            setSiteLoadError(false);
                            const initial = extractInitialNotificationSettings(resolvedSettings, currentUserID);
                            setSavedSettings(initial);
                            setDraftSettings(initial);
                        } else {
                            setSavedSettings(defaultSettingsValues);
                            setDraftSettings(defaultSettingsValues);
                        }
                    }
                }

                if (!active) return;
                await checkLocalSubscription(serverSubs);
            } catch (err: unknown) {
                console.error('Failed to load notification settings', err);
            } finally {
                if (active) {
                    setLoading(false);
                }
            }
        };
        load();
        return () => {
            active = false;
        };
    }, [open, initialTargetSiteID, siteID, currentUserID, checkLocalSubscription]);

    const refreshSiteSettingsAfterDeviceChange = useCallback(async (targetSiteID: string) => {
        onSaved?.();
        if (!openRef.current || !targetSiteID || targetSiteID === 'ALL' || typeof fetchSettings !== 'function') {
            return;
        }
        const reqSeqAtStart = siteRequestSeqRef.current;
        try {
            const fetched = await fetchSettings(targetSiteID);
            if (!openRef.current || activeSiteIDRef.current !== targetSiteID || siteRequestSeqRef.current !== reqSeqAtStart) {
                return;
            }
            if (fetched) {
                const refreshed = extractInitialNotificationSettings(fetched, currentUserID);
                loadedSiteIDRef.current = targetSiteID;
                setSiteLoadError(false);
                setSavedSettings(refreshed);
                if (!hasUnsavedChangesRef.current) {
                    setDraftSettings(refreshed);
                }
            }
        } catch (err) {
            console.error('Failed to refresh site notification settings', err);
        }
    }, [currentUserID, onSaved]);

    const handleInlineSiteChange = async (nextSiteID: string) => {
        if (!nextSiteID || nextSiteID === activeSiteID) {
            return;
        }
        if (hasUnsavedChanges) {
            const confirmed = window.confirm('You have unsaved changes. Are you sure you want to discard them and switch sites?');
            if (!confirmed) {
                return;
            }
        }
        const previousSiteID = loadedSiteIDRef.current || activeSiteID;
        const previousSiteLoadError = siteLoadError;
        const reqSeq = ++siteRequestSeqRef.current;
        activeSiteIDRef.current = nextSiteID;
        setActiveSiteID(nextSiteID);
        setEditMorning(false);
        setEditEvening(false);
        setError(null);
        setSiteLoadError(false);
        setSiteLoading(true);
        try {
            let resolvedSettings: Settings | null | undefined = null;
            if (typeof fetchSettings === 'function') {
                const fetched = await fetchSettings(nextSiteID);
                if (reqSeq !== siteRequestSeqRef.current) {
                    return;
                }
                if (fetched) {
                    resolvedSettings = fetched;
                }
            }
            if (!resolvedSettings && nextSiteID === siteID) {
                resolvedSettings = settingsRef.current;
            }
            const nextInitial = extractInitialNotificationSettings(resolvedSettings, currentUserID);
            loadedSiteIDRef.current = nextSiteID;
            setSiteLoadError(false);
            setSavedSettings(nextInitial);
            setDraftSettings(nextInitial);
        } catch (err: unknown) {
            if (reqSeq !== siteRequestSeqRef.current) {
                return;
            }
            activeSiteIDRef.current = previousSiteID;
            setActiveSiteID(previousSiteID);
            setSiteLoadError(previousSiteLoadError);
            setDraftSettings(savedSettings);
            setError((err instanceof Error && err.message) || 'Failed to load site notification preferences');
        } finally {
            if (reqSeq === siteRequestSeqRef.current) {
                setSiteLoading(false);
            }
        }
    };

    const handleSubscribeThisDevice = async () => {
        if (!isPushSupported || !hasNotifications) {
            return;
        }
        if (atDeviceLimit) {
            setError(`Maximum of ${MAX_PUSH_SUBSCRIPTIONS} subscribed devices reached. Remove an existing device first.`);
            return;
        }

        setError(null);
        setSubscribing(true);

        try {
            let perm = Notification.permission;
            if (perm === 'denied') {
                setError('Notifications are blocked by your browser. Please enable notifications in your browser site settings.');
                setSubscribing(false);
                return;
            }

            if (perm !== 'granted') {
                perm = await Notification.requestPermission();
                setPermission(perm);
                if (perm !== 'granted') {
                    setError('Notification permission was not granted.');
                    setSubscribing(false);
                    return;
                }
            }

            const pubKeyBuffer = await fetchVAPIDPublicKey();
            const reg = await navigator.serviceWorker.ready;
            const existingSub = typeof reg.pushManager.getSubscription === 'function'
                ? await reg.pushManager.getSubscription()
                : null;
            const sub = existingSub || await reg.pushManager.subscribe({
                userVisibleOnly: true,
                applicationServerKey: pubKeyBuffer
            });
            const createdNewLocalSub = !existingSub;

            const subJSON = sub.toJSON();
            const isInstalledApp = isStandalone();
            const appType = isInstalledApp ? (isAndroidDevice() ? 'webapk' : 'standalone') : 'browser';
            try {
                await subscribePushNotification({
                    endpoint: sub.endpoint,
                    keys: {
                        p256dh: subJSON.keys?.p256dh || '',
                        auth: subJSON.keys?.auth || ''
                    },
                    userAgent: navigator.userAgent,
                    appType: appType,
                }, true);
            } catch (subscribeErr) {
                if (createdNewLocalSub && typeof sub.unsubscribe === 'function') {
                    try {
                        await sub.unsubscribe();
                    } catch {
                        // Ignore rollback error
                    }
                }
                setIsSubscribedLocally(false);
                setLocalEndpoint(null);
                throw subscribeErr;
            }

            setIsSubscribedLocally(true);
            setLocalEndpoint(sub.endpoint);
            const updated = await fetchNotificationSubscriptions();
            setSubscriptions(updated.subscriptions || []);
            await refreshSiteSettingsAfterDeviceChange(activeSiteIDRef.current);
        } catch (err: unknown) {
            setError((err instanceof Error && err.message) || 'Failed to update push subscription');
        } finally {
            setSubscribing(false);
        }
    };

    const handleUpdateDraft = (updates: Partial<UserNotificationSettings>) => {
        setDraftSettings(prev => ({ ...prev, ...updates }));
    };

    const quietPeriod = draftSettings.quietPeriods && draftSettings.quietPeriods.length > 0
        ? draftSettings.quietPeriods[0]
        : undefined;
    const quietHour = quietPeriod?.hours && quietPeriod.hours.length > 0
        ? quietPeriod.hours[0]
        : undefined;

    const isQuietPeriodEnabled = Boolean(quietPeriod);
    const quietStartHour = quietHour?.hourStart ?? 22;
    const quietEndHour = quietHour?.hourEnd ?? 7;
    const isQuietPeriodInvalid = isQuietPeriodEnabled && quietStartHour === quietEndHour;

    const handleToggleQuietPeriod = (enabled: boolean) => {
        if (enabled) {
            handleUpdateDraft({
                quietPeriods: [{
                    hours: [{ hourStart: 22, hourEnd: 7 }]
                }]
            });
        } else {
            handleUpdateDraft({ quietPeriods: [] });
        }
    };

    const handleQuietStartHourChange = (hour: number) => {
        handleUpdateDraft({
            quietPeriods: [{
                hours: [{ hourStart: hour, hourEnd: quietEndHour }]
            }]
        });
    };

    const handleQuietEndHourChange = (hour: number) => {
        handleUpdateDraft({
            quietPeriods: [{
                hours: [{ hourStart: quietStartHour, hourEnd: hour }]
            }]
        });
    };

    const handleSwitchToCustom = () => {
        const sens: AnomalyAlertSensitivity = draftSettings.allAlertSensitivity === 'disabled'
            ? ''
            : (draftSettings.allAlertSensitivity || 'medium');
        handleUpdateDraft({
            allAlertSensitivity: '',
            gridOutageAlert: draftSettings.gridOutageAlert ?? true,
            vppDispatchAlert: draftSettings.vppDispatchAlert ?? true,
            priceSpikeAlert: normalizePerAlertSensitivity(draftSettings.priceSpikeAlert) || sens,
            solarUnderproductionAlert: normalizePerAlertSensitivity(draftSettings.solarUnderproductionAlert) || sens,
            highHomeLoadAlert: normalizePerAlertSensitivity(draftSettings.highHomeLoadAlert) || sens,
        });
    };

    const handleSwitchToRecommended = () => {
        handleUpdateDraft({
            allAlertSensitivity: 'medium',
        });
    };

    const handleSavePreferences = async () => {
        if (!activeSiteID || isActiveAllSites || isQuietPeriodInvalid || siteLoadError || loading || siteLoading) {
            if (isActiveAllSites) {
                setError('Please select a specific site to save alert preferences.');
            }
            return;
        }
        setSaving(true);
        setError(null);

        const settingsToSave: UserNotificationSettings = {
            ...draftSettings,
            allAlertSensitivity: draftSettings.allAlertSensitivity ?? '',
            priceSpikeAlert: normalizePerAlertSensitivity(draftSettings.priceSpikeAlert),
            solarUnderproductionAlert: normalizePerAlertSensitivity(draftSettings.solarUnderproductionAlert),
            highHomeLoadAlert: normalizePerAlertSensitivity(draftSettings.highHomeLoadAlert),
            morningSummaryFlavor: draftSettings.morningSummaryFlavor || defaultSettingsValues.morningSummaryFlavor,
            morningSummaryHour: draftSettings.morningSummaryHour ?? defaultSettingsValues.morningSummaryHour,
            eveningSummaryFlavor: draftSettings.eveningSummaryFlavor || defaultSettingsValues.eveningSummaryFlavor,
            eveningSummaryHour: draftSettings.eveningSummaryHour ?? defaultSettingsValues.eveningSummaryHour,
            quietPeriods: draftSettings.quietPeriods || [],
        };

        try {
            await updateNotificationSettings(activeSiteID, settingsToSave);
            setSavedSettings(settingsToSave);
            setDraftSettings(settingsToSave);
            setEditMorning(false);
            setEditEvening(false);
            onSaved?.();
            onClose();
        } catch (err: unknown) {
            setError((err instanceof Error && err.message) || 'Failed to save notification preferences');
        } finally {
            setSaving(false);
        }
    };

    const handleDiscardChanges = () => {
        setDraftSettings(savedSettings);
        setEditMorning(false);
        setEditEvening(false);
        setError(null);
    };

    const handleAttemptClose = () => {
        if (hasUnsavedChanges) {
            const confirmed = window.confirm('You have unsaved changes. Are you sure you want to discard them?');
            if (!confirmed) {
                return;
            }
        }
        setDraftSettings(savedSettings);
        setEditMorning(false);
        setEditEvening(false);
        setError(null);
        onClose();
    };

    const handleRemoveDevice = async (endpoint: string) => {
        try {
            setRemovingEndpoint(endpoint);
            // If the device being removed is this local browser, unsubscribe from pushManager too
            if (typeof window !== 'undefined' && 'serviceWorker' in navigator && 'PushManager' in window) {
                try {
                    const reg = await navigator.serviceWorker.ready;
                    const sub = await reg.pushManager.getSubscription();
                    if (sub && sub.endpoint === endpoint) {
                        await sub.unsubscribe();
                        setIsSubscribedLocally(false);
                        setLocalEndpoint(null);
                    }
                } catch (e) {
                    console.error('Failed to unsubscribe local push manager', e);
                }
            }

            await unsubscribePushNotification(endpoint);
            const updated = await fetchNotificationSubscriptions();
            const updatedSubs = updated.subscriptions || [];
            setSubscriptions(updatedSubs);
            await checkLocalSubscription(updatedSubs);
            await refreshSiteSettingsAfterDeviceChange(activeSiteIDRef.current);
        } catch (err: unknown) {
            setError((err instanceof Error && err.message) || 'Failed to remove device');
        } finally {
            setRemovingEndpoint(null);
        }
    };

    const currentFlavor = draftSettings.morningSummaryFlavor || 'home_planner';
    const activePreview = flavorPreviews[currentFlavor] || flavorPreviews.home_planner;

    const currentEveningFlavor = draftSettings.eveningSummaryFlavor || 'home_planner';
    const activeEveningPreview = eveningFlavorPreviews[currentEveningFlavor] || eveningFlavorPreviews.home_planner;

    return (
        <Dialog.Root open={open} onOpenChange={(isOpen) => { if (!isOpen) handleAttemptClose(); }}>
            <Dialog.Portal>
                <Dialog.Backdrop className="dialog-backdrop" />
                <Dialog.Popup className="dialog-popup notification-dialog-popup" aria-labelledby="notification-modal-title">
                    <div className="modal-header-row">
                        <div className="modal-title-group">
                            <Dialog.Title className="dialog-title" id="notification-modal-title">
                                Notifications
                            </Dialog.Title>
                            {showInlineSiteSelector ? (
                                <div className="modal-site-selector-row">
                                    <span className="modal-site-subtitle">Configuring alerts for:</span>
                                    <Select.Root
                                        value={activeSiteID}
                                        onValueChange={(val) => {
                                            if (val && val !== activeSiteID) {
                                                handleInlineSiteChange(val as string);
                                            }
                                        }}
                                    >
                                        <Select.Trigger
                                            className="select-trigger modal-site-select-trigger"
                                            id="modalSiteSelect"
                                            aria-label="Select site for alert preferences"
                                            data-testid="modal-site-select"
                                        >
                                            <Select.Value>
                                                {activeSiteName}
                                            </Select.Value>
                                            <Select.Icon style={{ display: 'flex', alignItems: 'center' }}>
                                                <svg width="12" height="12" viewBox="0 0 12 12" fill="none" xmlns="http://www.w3.org/2000/svg" aria-hidden="true">
                                                    <path d="M2.5 4.5L6 8L9.5 4.5" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round"/>
                                                </svg>
                                            </Select.Icon>
                                        </Select.Trigger>
                                        <Select.Portal>
                                            <Select.Positioner className="select-positioner" alignItemWithTrigger={false} side="bottom" align="start" sideOffset={4}>
                                                <Select.Popup className="select-popup">
                                                    <Select.List>
                                                        {sites?.map((s) => (
                                                            <Select.Item key={s.id} className="select-item" value={s.id}>
                                                                <Select.ItemText>{s.name || s.id}</Select.ItemText>
                                                            </Select.Item>
                                                        ))}
                                                    </Select.List>
                                                </Select.Popup>
                                            </Select.Positioner>
                                        </Select.Portal>
                                    </Select.Root>
                                </div>
                            ) : (
                                activeSiteName && !isActiveAllSites && (
                                    <span className="modal-site-subtitle">
                                        Configuring alerts for {activeSiteName}
                                    </span>
                                )
                            )}
                        </div>
                        <button
                            type="button"
                            className="dialog-close-icon"
                            aria-label="Close notification settings"
                            onClick={handleAttemptClose}
                        >
                            ✕
                        </button>
                    </div>

                    <div className="modal-scrollable-body">
                        {loading ? (
                            <div style={{ color: 'var(--text-secondary)', fontSize: '0.9rem', padding: '1rem 0' }}>
                                Loading notification preferences...
                            </div>
                        ) : !vapidEnabled ? (
                            <div className="notification-banner warning">
                                <span className="notification-banner-icon" aria-hidden="true">⚠️</span>
                                <div className="notification-banner-content">
                                    <strong>Web Push Not Configured</strong>
                                    Web push keys are not configured on this server instance.
                                </div>
                            </div>
                        ) : (
                            <>
                                {/* Push Notifications Unsupported Warning */}
                                {!isPushSupported && (
                                    <div className="notification-banner warning" data-testid="push-unsupported-banner">
                                        <span className="notification-banner-icon" aria-hidden="true">⚠️</span>
                                        <div className="notification-banner-content">
                                            <strong>Push Notifications Unsupported</strong>
                                            Push notifications are not supported in this browser.
                                        </div>
                                    </div>
                                )}

                                {/* iOS Safari Guidance Banner */}
                                {isIOSWithoutNotifications && (
                                    <div className="notification-banner info">
                                        <span className="notification-banner-icon" aria-hidden="true">📱</span>
                                        <div className="notification-banner-content">
                                            <strong>iOS Safari Push Setup</strong>
                                            To receive notifications on your iPhone or iPad, tap the three-dot menu (⋯), tap <strong>Share</strong>{' '}
                                            <svg
                                                width="15"
                                                height="15"
                                                viewBox="0 0 24 24"
                                                fill="none"
                                                stroke="currentColor"
                                                strokeWidth="2"
                                                strokeLinecap="round"
                                                strokeLinejoin="round"
                                                aria-label="Share"
                                                style={{ display: 'inline-block', verticalAlign: '-2px', margin: '0 2px' }}
                                            >
                                                <path d="M4 12v8a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-8" />
                                                <polyline points="16 6 12 2 8 6" />
                                                <line x1="12" y1="2" x2="12" y2="15" />
                                            </svg>
                                            , tap <strong>&quot;View More&quot;</strong>, then select <strong>&quot;Add to Home Screen&quot;</strong>. Then open RateRudder from your Home Screen.
                                        </div>
                                    </div>
                                )}

                                {/* Android Browser Guidance Banner */}
                                {isAndroidBrowser && !isSubscribedLocally && (
                                    <div className="notification-banner info" data-testid="android-browser-banner">
                                        <span className="notification-banner-icon" aria-hidden="true">💡</span>
                                        <div className="notification-banner-content">
                                            <strong>Android Alert Reliability</strong>
                                            <div>
                                                Chrome may drop some notifications when running in the background. For the most reliable alerts, install RateRudder as an app.
                                            </div>
                                            {canPromptInstall ? (
                                                <div style={{ marginTop: '0.5rem' }}>
                                                    <button
                                                        type="button"
                                                        className="btn btn-primary btn-sm"
                                                        onClick={handleInstallApp}
                                                        data-testid="install-app-btn"
                                                    >
                                                        Install RateRudder
                                                    </button>
                                                </div>
                                            ) : (
                                                <div style={{ marginTop: '0.25rem', fontSize: '0.8rem', color: 'var(--text-secondary)' }}>
                                                    Tap the menu (⋮) and select <strong>&quot;Install and Create Shortcut&quot;</strong>.
                                                </div>
                                            )}
                                        </div>
                                    </div>
                                )}

                                {/* Browser Permission Blocked Alert */}
                                {permission === 'denied' && (
                                    <div className="notification-banner warning">
                                        <span className="notification-banner-icon" aria-hidden="true">🚫</span>
                                        <div className="notification-banner-content">
                                            <strong>Notifications Blocked</strong>
                                            Notifications are blocked in your browser settings. To enable them, tap the lock/settings icon in your address bar and allow Notifications for RateRudder.
                                        </div>
                                    </div>
                                )}

                                {error && (
                                    <div className="error-message" style={{ marginBottom: '0.75rem' }}>
                                        {error}
                                    </div>
                                )}

                                {/* Segment 1: Subscribed Devices */}
                                <div className="notif-segment">
                                    <div className="notif-segment-header notif-devices-header">
                                        <h3 className="notif-segment-title">
                                            Subscribed Devices ({subscriptions.length} of {MAX_PUSH_SUBSCRIPTIONS})
                                        </h3>
                                        <span className="notif-devices-retention-note">
                                            Preferences preserved across device upgrades
                                        </span>
                                    </div>

                                    {subscriptions.length === 0 ? (
                                        <div style={{ color: 'var(--text-secondary)', fontSize: '0.85rem' }}>
                                            {!isPushSupported
                                                ? 'No devices registered yet. Access RateRudder from a supported browser to register for notifications.'
                                                : isIOSWithoutNotifications
                                                ? 'No devices registered yet. Add RateRudder to your Home Screen to register this device.'
                                                : 'No devices registered yet. Subscribe this device below to enable notifications.'}
                                        </div>
                                    ) : (
                                        <div className="device-list">
                                            {subscriptions.map((sub, idx) => {
                                                const isCurrentDevice = Boolean(localEndpoint && sub.endpoint === localEndpoint);
                                                return (
                                                    <div key={sub.endpoint || idx} className="device-item">
                                                        <div className="device-info">
                                                            <div className="device-name-row">
                                                                <span className="device-name">{getDeviceName(sub.userAgent, sub.appType, isCurrentDevice && isStandalone())}</span>
                                                                {isCurrentDevice && (
                                                                    <span className="this-device-badge">This Device</span>
                                                                )}
                                                            </div>
                                                            <span className="device-date">
                                                                Added {sub.tsCreated ? new Date(sub.tsCreated).toLocaleDateString() : 'recently'}
                                                            </span>
                                                        </div>
                                                        <button
                                                            type="button"
                                                            className="text-button danger"
                                                            onClick={() => handleRemoveDevice(sub.endpoint)}
                                                            disabled={saving || subscribing || removingEndpoint === sub.endpoint}
                                                            title="Remove this device"
                                                        >
                                                            {removingEndpoint === sub.endpoint ? 'Removing...' : 'Remove'}
                                                        </button>
                                                    </div>
                                                );
                                            })}
                                        </div>
                                    )}

                                    {/* Subscribe this device button (shown when current browser is not yet subscribed) */}
                                    {!isSubscribedLocally && isPushSupported && !isIOSWithoutNotifications && (
                                        <div style={{ marginTop: subscriptions.length > 0 ? '0.5rem' : '0.25rem' }}>
                                            <button
                                                type="button"
                                                className="btn btn-secondary btn-sm notif-subscribe-btn"
                                                onClick={handleSubscribeThisDevice}
                                                disabled={saving || subscribing || Boolean(removingEndpoint) || atDeviceLimit}
                                            >
                                                {subscribing
                                                    ? 'Subscribing...'
                                                    : atDeviceLimit
                                                    ? `Maximum of ${MAX_PUSH_SUBSCRIPTIONS} devices reached`
                                                    : 'Subscribe this device to notifications'}
                                            </button>
                                            {atDeviceLimit && (
                                                <div className="notif-device-limit-note" data-testid="device-limit-notice">
                                                    Remove an existing device above to register this browser (up to {MAX_PUSH_SUBSCRIPTIONS} devices per account).
                                                </div>
                                            )}
                                        </div>
                                    )}
                                </div>

                                {/* Preferences Area (Shown once at least 1 device is connected) */}
                                {isActiveAllSites ? (
                                    <div className="notif-connect-prompt" data-testid="select-site-prompt">
                                        <span className="notif-prompt-icon" aria-hidden="true">🏠</span>
                                        <div className="notif-prompt-text">
                                            <strong>Select a site to configure alert preferences</strong>
                                            <p>
                                                Subscribed devices above apply across your account. Select a specific site from the header menu to customize daily summaries, real-time alerts, and quiet hours.
                                            </p>
                                        </div>
                                    </div>
                                ) : siteLoading ? (
                                    <div style={{ color: 'var(--text-secondary)', fontSize: '0.9rem', padding: '0.75rem 0' }}>
                                        Loading preferences for {activeSiteName}...
                                    </div>
                                ) : !hasAnyDeviceConnected ? (
                                    <div className="notif-connect-prompt">
                                        <span className="notif-prompt-icon">🔔</span>
                                        <div className="notif-prompt-text">
                                            <strong>
                                                {!isPushSupported
                                                    ? 'Push notifications unsupported'
                                                    : isIOSWithoutNotifications
                                                    ? 'Add to Home Screen to get started'
                                                    : 'Connect this browser above'}
                                            </strong>
                                            <p>
                                                {!isPushSupported
                                                    ? 'This browser does not support Web Push notifications. Use a supported browser or install to your Home Screen on iOS to enable alerts.'
                                                    : isIOSWithoutNotifications
                                                    ? 'Follow the steps above to add RateRudder to your Home Screen to receive morning summaries, evening wrap-ups, and real-time energy alerts.'
                                                    : 'Subscribe this device above to customize daily morning summaries, evening wrap-ups, and real-time energy alerts.'}
                                            </p>
                                        </div>
                                    </div>
                                ) : (
                                    <div style={{ display: 'flex', flexDirection: 'column', gap: '1rem' }}>
                                        {/* Clarity Banner: Applies to all user's connected devices */}
                                        <div className="notification-banner info" data-testid="devices-clarity-banner">
                                            <span className="notification-banner-icon" aria-hidden="true">🔔</span>
                                            <div className="notification-banner-content">
                                                <strong>Applies to all your connected devices for {activeSiteName || 'this site'}</strong>
                                                These alert settings apply to all your connected devices, and your saved preferences are retained even when replacing devices. Other members on this site configure their own notifications.
                                            </div>
                                        </div>

                                        {/* Segment 2: Daily Summaries */}
                                        <div className="notif-segment">
                                            <div className="notif-segment-header">
                                                <h3 className="notif-segment-title">Daily Summaries</h3>
                                            </div>

                                            {/* Morning Summary */}
                                            <div>
                                                <Field.Root className="form-group switch-group" style={{ marginBottom: 0 }}>
                                                    <div className="switch-row">
                                                        <Switch.Root
                                                            id="morningSummaryToggle"
                                                            checked={draftSettings.morningSummaryEnabled}
                                                            onCheckedChange={(val) => {
                                                                handleUpdateDraft({ morningSummaryEnabled: val });
                                                                if (!val) setEditMorning(false);
                                                            }}
                                                            className="switch-root"
                                                            aria-label="Daily Morning Summary"
                                                        >
                                                            <Switch.Thumb className="switch-thumb" />
                                                        </Switch.Root>
                                                        <Field.Label htmlFor="morningSummaryToggle" style={{ cursor: 'pointer' }}>
                                                            Daily Morning Summary
                                                        </Field.Label>
                                                        <HelpButton
                                                            title="Morning Summary"
                                                            description={
                                                                <p>
                                                                    A daily morning briefing sent at your chosen hour with your current battery charge, today&apos;s solar outlook, and projected charge peak or full-charge ETA (details vary by flavor).
                                                                </p>
                                                            }
                                                        />
                                                    </div>
                                                    <Field.Description>
                                                        Get a daily morning wake-up status report with battery charge and solar forecast.
                                                    </Field.Description>
                                                </Field.Root>

                                                {draftSettings.morningSummaryEnabled && (
                                                    !editMorning ? (
                                                        <div
                                                            className="notif-configured-summary"
                                                            onClick={() => setEditMorning(true)}
                                                            role="button"
                                                            tabIndex={0}
                                                            onKeyDown={(e) => {
                                                                if (e.key === 'Enter' || e.key === ' ') {
                                                                    e.preventDefault();
                                                                    setEditMorning(true);
                                                                }
                                                            }}
                                                            aria-label="Edit Daily Morning Summary settings"
                                                        >
                                                            <div className="summary-info">
                                                                <span className="summary-label">Delivery Schedule & Flavor</span>
                                                                <span className="summary-sublabel">
                                                                    {formatHour12(draftSettings.morningSummaryHour ?? 7)} • {flavorPreviews[currentFlavor]?.name || 'Home Planner'}
                                                                </span>
                                                            </div>
                                                            <button
                                                                type="button"
                                                                className="text-button"
                                                                onClick={(e) => {
                                                                    e.stopPropagation();
                                                                    setEditMorning(true);
                                                                }}
                                                                aria-label="Change morning summary settings"
                                                            >
                                                                Change
                                                            </button>
                                                        </div>
                                                    ) : (
                                                        <div className="notif-edit-container">
                                                            <div className="notif-edit-header">
                                                                <span className="notif-edit-title">Customize Morning Summary</span>
                                                                <button
                                                                    type="button"
                                                                    className="text-button"
                                                                    onClick={() => setEditMorning(false)}
                                                                    aria-label="Done editing morning summary"
                                                                >
                                                                    Done
                                                                </button>
                                                            </div>

                                                            <div className="notif-row-split">
                                                                {/* Delivery Hour Dropdown */}
                                                                <Field.Root className="form-group compact">
                                                                    <Field.Label htmlFor="morningSummaryHour" style={{ marginBottom: '0.35rem', display: 'block' }}>Delivery Time</Field.Label>
                                                                    <Select.Root
                                                                        value={String(draftSettings.morningSummaryHour ?? 7)}
                                                                        onValueChange={(val) => handleUpdateDraft({ morningSummaryHour: parseInt(val as string, 10) })}
                                                                    >
                                                                        <Select.Trigger className="select-trigger" id="morningSummaryHour" aria-label="Morning Summary Delivery Time">
                                                                            <Select.Value>
                                                                                {formatHour12(draftSettings.morningSummaryHour ?? 7)}
                                                                            </Select.Value>
                                                                            <Select.Icon style={{ display: 'flex', alignItems: 'center' }}>
                                                                                <svg width="12" height="12" viewBox="0 0 12 12" fill="none" xmlns="http://www.w3.org/2000/svg" aria-hidden="true">
                                                                                    <path d="M2.5 4.5L6 8L9.5 4.5" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round"/>
                                                                                </svg>
                                                                            </Select.Icon>
                                                                        </Select.Trigger>
                                                                        <Select.Portal>
                                                                            <Select.Positioner className="select-positioner" alignItemWithTrigger={false} side="bottom" align="start" sideOffset={4}>
                                                                                <Select.Popup className="select-popup">
                                                                                    <Select.List>
                                                                                        {Array.from({ length: 24 }, (_, i) => (
                                                                                            <Select.Item key={i} className="select-item" value={String(i)}>
                                                                                                <Select.ItemText>{formatHour12(i)}</Select.ItemText>
                                                                                            </Select.Item>
                                                                                        ))}
                                                                                    </Select.List>
                                                                                </Select.Popup>
                                                                            </Select.Positioner>
                                                                        </Select.Portal>
                                                                    </Select.Root>
                                                                </Field.Root>

                                                                {/* Summary Flavor Dropdown */}
                                                                <Field.Root className="form-group compact">
                                                                    <div style={{ display: 'flex', alignItems: 'center', gap: '0.35rem', marginBottom: '0.35rem' }}>
                                                                        <Field.Label htmlFor="morningSummaryFlavor">Summary Flavor</Field.Label>
                                                                        <HelpButton
                                                                            title="Morning Summary Flavors"
                                                                            ariaLabel="More info about morning summary flavors"
                                                                            description={
                                                                                <div>
                                                                                    <p>Choose how you want your daily morning briefing presented:</p>
                                                                                    <ul>
                                                                                        <li><strong>Metrics Heavy:</strong> Detailed numbers including current battery SOC (and kWh), forecasted solar kWh, comparison to yesterday, and full-charge ETA or projected peak.</li>
                                                                                        <li><strong>Home Planner:</strong> Plain-language solar outlook (great, moderate, or low), current battery SOC, and full-charge ETA or peak projection.</li>
                                                                                        <li><strong>Executive Summary:</strong> Concise headline with forecasted solar kWh and current SOC, plus a brief sentence on expected battery charging.</li>
                                                                                        <li><strong>Autonomous Pilot:</strong> Automation-focused summary showing current battery SOC, forecasted solar kWh, refill timing, and daytime self-consumption posture.</li>
                                                                                    </ul>
                                                                                </div>
                                                                            }
                                                                        />
                                                                    </div>
                                                                    <Select.Root
                                                                        value={currentFlavor}
                                                                        onValueChange={(val) => handleUpdateDraft({ morningSummaryFlavor: val as MorningSummaryFlavor })}
                                                                    >
                                                                        <Select.Trigger className="select-trigger" id="morningSummaryFlavor" aria-label="Morning Summary Flavor">
                                                                            <Select.Value>
                                                                                {flavorPreviews[currentFlavor]?.name || 'Home Planner'}
                                                                            </Select.Value>
                                                                            <Select.Icon style={{ display: 'flex', alignItems: 'center' }}>
                                                                                <svg width="12" height="12" viewBox="0 0 12 12" fill="none" xmlns="http://www.w3.org/2000/svg" aria-hidden="true">
                                                                                    <path d="M2.5 4.5L6 8L9.5 4.5" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round"/>
                                                                                </svg>
                                                                            </Select.Icon>
                                                                        </Select.Trigger>
                                                                        <Select.Portal>
                                                                            <Select.Positioner className="select-positioner" alignItemWithTrigger={false} side="bottom" align="start" sideOffset={4}>
                                                                                <Select.Popup className="select-popup">
                                                                                    <Select.List>
                                                                                        {(Object.keys(flavorPreviews) as MorningSummaryFlavor[]).map((flavorKey) => (
                                                                                            <Select.Item key={flavorKey} className="select-item" value={flavorKey}>
                                                                                                <Select.ItemText>{flavorPreviews[flavorKey].name}</Select.ItemText>
                                                                                            </Select.Item>
                                                                                        ))}
                                                                                    </Select.List>
                                                                                </Select.Popup>
                                                                            </Select.Positioner>
                                                                        </Select.Portal>
                                                                    </Select.Root>
                                                                </Field.Root>
                                                            </div>

                                                            {/* Live Notification Preview Box */}
                                                            <div className="notification-preview-box">
                                                                <div className="notification-preview-header">
                                                                    <span>Preview on Device</span>
                                                                </div>
                                                                <div className="notification-preview-card">
                                                                    <div className="notification-preview-icon">
                                                                        <img src="/logo_192.png" alt="RateRudder" />
                                                                    </div>
                                                                    <div className="notification-preview-text">
                                                                        <div className="notification-preview-title">{`${previewSitePrefix}${activePreview.title}`}</div>
                                                                        <div className="notification-preview-body">{activePreview.body}</div>
                                                                    </div>
                                                                </div>
                                                            </div>
                                                        </div>
                                                    )
                                                )}
                                            </div>

                                            <hr className="notif-divider" />

                                            {/* Evening Summary */}
                                            <div>
                                                <Field.Root className="form-group switch-group" style={{ marginBottom: 0 }}>
                                                    <div className="switch-row">
                                                        <Switch.Root
                                                            id="eveningSummaryToggle"
                                                            checked={draftSettings.eveningSummaryEnabled ?? false}
                                                            onCheckedChange={(val) => {
                                                                handleUpdateDraft({ eveningSummaryEnabled: val });
                                                                if (!val) setEditEvening(false);
                                                            }}
                                                            className="switch-root"
                                                            aria-label="Daily Evening Summary"
                                                        >
                                                            <Switch.Thumb className="switch-thumb" />
                                                        </Switch.Root>
                                                        <Field.Label htmlFor="eveningSummaryToggle" style={{ cursor: 'pointer' }}>
                                                            Daily Evening Summary
                                                        </Field.Label>
                                                        <HelpButton
                                                            title="Evening Summary"
                                                            description={
                                                                <p>
                                                                    A daily evening wrap-up sent at your chosen hour with your battery level entering the night, overnight duration or scheduled grid charging, and—depending on flavor—today&apos;s solar generation, home usage, and grid export/import totals.
                                                                </p>
                                                            }
                                                        />
                                                    </div>
                                                    <Field.Description>
                                                        Get an evening digest wrapping up today&apos;s solar performance and overnight battery preparedness.
                                                    </Field.Description>
                                                </Field.Root>

                                                {draftSettings.eveningSummaryEnabled && (
                                                    !editEvening ? (
                                                        <div
                                                            className="notif-configured-summary"
                                                            onClick={() => setEditEvening(true)}
                                                            role="button"
                                                            tabIndex={0}
                                                            onKeyDown={(e) => {
                                                                if (e.key === 'Enter' || e.key === ' ') {
                                                                    e.preventDefault();
                                                                    setEditEvening(true);
                                                                }
                                                            }}
                                                            aria-label="Edit Daily Evening Summary settings"
                                                        >
                                                            <div className="summary-info">
                                                                <span className="summary-label">Delivery Schedule & Flavor</span>
                                                                <span className="summary-sublabel">
                                                                    {formatHour12(draftSettings.eveningSummaryHour ?? 20)} • {eveningFlavorPreviews[currentEveningFlavor]?.name || 'Home Planner'}
                                                                </span>
                                                            </div>
                                                            <button
                                                                type="button"
                                                                className="text-button"
                                                                onClick={(e) => {
                                                                    e.stopPropagation();
                                                                    setEditEvening(true);
                                                                }}
                                                                aria-label="Change evening summary settings"
                                                            >
                                                                Change
                                                            </button>
                                                        </div>
                                                    ) : (
                                                        <div className="notif-edit-container">
                                                            <div className="notif-edit-header">
                                                                <span className="notif-edit-title">Customize Evening Summary</span>
                                                                <button
                                                                    type="button"
                                                                    className="text-button"
                                                                    onClick={() => setEditEvening(false)}
                                                                    aria-label="Done editing evening summary"
                                                                >
                                                                    Done
                                                                </button>
                                                            </div>

                                                            <div className="notif-row-split">
                                                                {/* Delivery Hour Dropdown */}
                                                                <Field.Root className="form-group compact">
                                                                    <Field.Label htmlFor="eveningSummaryHour" style={{ marginBottom: '0.35rem', display: 'block' }}>Delivery Time</Field.Label>
                                                                    <Select.Root
                                                                        value={String(draftSettings.eveningSummaryHour ?? 20)}
                                                                        onValueChange={(val) => handleUpdateDraft({ eveningSummaryHour: parseInt(val as string, 10) })}
                                                                    >
                                                                        <Select.Trigger className="select-trigger" id="eveningSummaryHour" aria-label="Evening Summary Delivery Time">
                                                                            <Select.Value>
                                                                                {formatHour12(draftSettings.eveningSummaryHour ?? 20)}
                                                                            </Select.Value>
                                                                            <Select.Icon style={{ display: 'flex', alignItems: 'center' }}>
                                                                                <svg width="12" height="12" viewBox="0 0 12 12" fill="none" xmlns="http://www.w3.org/2000/svg" aria-hidden="true">
                                                                                    <path d="M2.5 4.5L6 8L9.5 4.5" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round"/>
                                                                                </svg>
                                                                            </Select.Icon>
                                                                        </Select.Trigger>
                                                                        <Select.Portal>
                                                                            <Select.Positioner className="select-positioner" alignItemWithTrigger={false} side="bottom" align="start" sideOffset={4}>
                                                                                <Select.Popup className="select-popup">
                                                                                    <Select.List>
                                                                                        {Array.from({ length: 24 }, (_, i) => (
                                                                                            <Select.Item key={i} className="select-item" value={String(i)}>
                                                                                                <Select.ItemText>{formatHour12(i)}</Select.ItemText>
                                                                                            </Select.Item>
                                                                                        ))}
                                                                                    </Select.List>
                                                                                </Select.Popup>
                                                                            </Select.Positioner>
                                                                        </Select.Portal>
                                                                    </Select.Root>
                                                                </Field.Root>

                                                                {/* Evening Flavor Dropdown */}
                                                                <Field.Root className="form-group compact">
                                                                    <div style={{ display: 'flex', alignItems: 'center', gap: '0.35rem', marginBottom: '0.35rem' }}>
                                                                        <Field.Label htmlFor="eveningSummaryFlavor">Summary Flavor</Field.Label>
                                                                        <HelpButton
                                                                            title="Evening Summary Flavors"
                                                                            ariaLabel="More info about evening summary flavors"
                                                                            description={
                                                                                <div>
                                                                                    <p>Choose how today&apos;s daily wrap-up is delivered:</p>
                                                                                    <ul>
                                                                                        <li><strong>Metrics Heavy:</strong> End-of-day totals for solar generated, home usage, and grid export/import, plus stored battery kWh and overnight projection.</li>
                                                                                        <li><strong>Home Planner:</strong> Plain-language overnight status with battery SOC/kWh and whether it will last through the night, switch to grid around a projected time, or charge on schedule.</li>
                                                                                        <li><strong>Executive Summary:</strong> Concise recap of today&apos;s solar harvest (and grid export or home coverage) along with battery SOC entering the night.</li>
                                                                                        <li><strong>Autonomous Pilot:</strong> Automation-focused recap of today&apos;s solar managed by the battery and how long stored energy will cover overnight load (or when grid charging is scheduled).</li>
                                                                                    </ul>
                                                                                </div>
                                                                            }
                                                                        />
                                                                    </div>
                                                                    <Select.Root
                                                                        value={currentEveningFlavor}
                                                                        onValueChange={(val) => handleUpdateDraft({ eveningSummaryFlavor: val as EveningSummaryFlavor })}
                                                                    >
                                                                        <Select.Trigger className="select-trigger" id="eveningSummaryFlavor" aria-label="Evening Summary Flavor">
                                                                            <Select.Value>
                                                                                {eveningFlavorPreviews[currentEveningFlavor]?.name || 'Home Planner'}
                                                                            </Select.Value>
                                                                            <Select.Icon style={{ display: 'flex', alignItems: 'center' }}>
                                                                                <svg width="12" height="12" viewBox="0 0 12 12" fill="none" xmlns="http://www.w3.org/2000/svg" aria-hidden="true">
                                                                                    <path d="M2.5 4.5L6 8L9.5 4.5" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round"/>
                                                                                </svg>
                                                                            </Select.Icon>
                                                                        </Select.Trigger>
                                                                        <Select.Portal>
                                                                            <Select.Positioner className="select-positioner" alignItemWithTrigger={false} side="bottom" align="start" sideOffset={4}>
                                                                                <Select.Popup className="select-popup">
                                                                                    <Select.List>
                                                                                        {(Object.keys(eveningFlavorPreviews) as EveningSummaryFlavor[]).map((flavorKey) => (
                                                                                            <Select.Item key={flavorKey} className="select-item" value={flavorKey}>
                                                                                                <Select.ItemText>{eveningFlavorPreviews[flavorKey].name}</Select.ItemText>
                                                                                            </Select.Item>
                                                                                        ))}
                                                                                    </Select.List>
                                                                                </Select.Popup>
                                                                            </Select.Positioner>
                                                                        </Select.Portal>
                                                                    </Select.Root>
                                                                </Field.Root>
                                                            </div>

                                                            {/* Live Evening Notification Preview Box */}
                                                            <div className="notification-preview-box">
                                                                <div className="notification-preview-header">
                                                                    <span>Preview on Device</span>
                                                                </div>
                                                                <div className="notification-preview-card">
                                                                    <div className="notification-preview-icon">
                                                                        <img src="/logo_192.png" alt="RateRudder" />
                                                                    </div>
                                                                    <div className="notification-preview-text">
                                                                        <div className="notification-preview-title">{`${previewSitePrefix}${activeEveningPreview.title}`}</div>
                                                                        <div className="notification-preview-body">{activeEveningPreview.body}</div>
                                                                    </div>
                                                                </div>
                                                            </div>
                                                        </div>
                                                    )
                                                )}
                                            </div>
                                        </div>

                                        {/* Segment 3: Real-Time Alerts */}
                                        <div className="notif-segment">
                                            <div className="notif-segment-header notif-realtime-header">
                                                <div className="notif-segment-title-group">
                                                    <h3 className="notif-segment-title">Real-Time Alerts</h3>
                                                    {isRealtimeAlertsActive && (
                                                        <span className="notif-active-pill" data-testid="realtime-active-pill">
                                                            <span className="notif-active-dot" aria-hidden="true" />
                                                            Active • Auto-saved on subscribe
                                                        </span>
                                                    )}
                                                </div>
                                                <div className="notif-mode-toggle" role="group" aria-label="Alert Configuration Mode">
                                                    <button
                                                        type="button"
                                                        className={`notif-mode-btn ${draftSettings.allAlertSensitivity ? 'active' : ''}`}
                                                        onClick={handleSwitchToRecommended}
                                                        aria-pressed={Boolean(draftSettings.allAlertSensitivity)}
                                                    >
                                                        Recommended
                                                    </button>
                                                    <button
                                                        type="button"
                                                        className={`notif-mode-btn ${!draftSettings.allAlertSensitivity ? 'active' : ''}`}
                                                        onClick={handleSwitchToCustom}
                                                        aria-pressed={!draftSettings.allAlertSensitivity}
                                                    >
                                                        Custom
                                                    </button>
                                                </div>
                                            </div>

                                            {draftSettings.allAlertSensitivity ? (
                                                <div className="notif-recommended-container">
                                                    <Field.Root className="form-group" style={{ marginBottom: 0 }}>
                                                        <div style={{ display: 'flex', alignItems: 'center', gap: '0.35rem', marginBottom: '0.35rem' }}>
                                                            <Field.Label htmlFor="alertSensitivitySelect">Alert Sensitivity</Field.Label>
                                                            <HelpButton
                                                                title="Recommended Real-Time Alerts"
                                                                ariaLabel="More info about recommended alerts"
                                                                description={
                                                                    <div>
                                                                        <p>
                                                                            You will automatically receive all current and future real-time energy alerts without needing to configure each alert individually:
                                                                        </p>
                                                                        <ul>
                                                                            <li><strong>Grid Outages & Restoration:</strong> Alerts when grid power is lost for &gt;5 minutes, and when restored.</li>
                                                                            <li><strong>Price Spike Alerts:</strong> Advance warning before abnormal electricity price surges or unusually low/negative price dips.</li>
                                                                            <li><strong>Solar Underproduction:</strong> Midday alert if solar generation drops significantly below weather forecast.</li>
                                                                            <li><strong>High Home Load:</strong> Alerts when power consumption surges and battery will run out or is at reserve, with peak rate guidance.</li>
                                                                            <li><strong>VPP Grid Support:</strong> Alerts when battery discharges to support the grid during an unscheduled demand response event.</li>
                                                                            <li><strong>Future Alerts:</strong> Newly released alert types are automatically enabled at your selected sensitivity.</li>
                                                                        </ul>
                                                                        <p>
                                                                            Sensitivity applies to price spikes, solar underproduction, and high home loads. Grid outage and VPP events are always delivered.
                                                                        </p>
                                                                    </div>
                                                                }
                                                            />
                                                        </div>
                                                        <Select.Root
                                                            value={draftSettings.allAlertSensitivity || 'medium'}
                                                            onValueChange={(val) => handleUpdateDraft({ allAlertSensitivity: val as AlertSensitivity })}
                                                        >
                                                            <Select.Trigger className="select-trigger" id="alertSensitivitySelect" aria-label="Real-Time Alert Sensitivity">
                                                                <Select.Value>
                                                                    {alertSensitivityLabels[draftSettings.allAlertSensitivity || 'medium']}
                                                                </Select.Value>
                                                                <Select.Icon style={{ display: 'flex', alignItems: 'center' }}>
                                                                    <svg width="12" height="12" viewBox="0 0 12 12" fill="none" xmlns="http://www.w3.org/2000/svg" aria-hidden="true">
                                                                        <path d="M2.5 4.5L6 8L9.5 4.5" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round"/>
                                                                    </svg>
                                                                </Select.Icon>
                                                            </Select.Trigger>
                                                            <Select.Portal>
                                                                <Select.Positioner className="select-positioner" alignItemWithTrigger={false} side="bottom" align="start" sideOffset={4}>
                                                                    <Select.Popup className="select-popup">
                                                                        <Select.List>
                                                                            <Select.Item className="select-item" value="disabled">
                                                                                <Select.ItemText>Disabled</Select.ItemText>
                                                                            </Select.Item>
                                                                            <Select.Item className="select-item" value="low">
                                                                                <Select.ItemText>Low Sensitivity</Select.ItemText>
                                                                            </Select.Item>
                                                                            <Select.Item className="select-item" value="medium">
                                                                                <Select.ItemText>Medium Sensitivity</Select.ItemText>
                                                                            </Select.Item>
                                                                            <Select.Item className="select-item" value="high">
                                                                                <Select.ItemText>High Sensitivity</Select.ItemText>
                                                                            </Select.Item>
                                                                        </Select.List>
                                                                    </Select.Popup>
                                                                </Select.Positioner>
                                                            </Select.Portal>
                                                        </Select.Root>
                                                        <Field.Description>
                                                            {draftSettings.allAlertSensitivity === 'disabled'
                                                                ? 'All real-time push alerts are muted.'
                                                                : 'Automatically enables all real-time alerts. Sets sensitivity level for price surges, solar deficits, and heavy home loads.'}
                                                        </Field.Description>
                                                    </Field.Root>

                                                    <div className="notif-recommended-info">
                                                        {draftSettings.allAlertSensitivity === 'disabled' ? (
                                                            <p>
                                                                All real-time alerts are currently disabled. You will not receive push notifications for grid outages, price spikes, solar deficits, or high load.
                                                            </p>
                                                        ) : (
                                                            <p>
                                                                Includes <strong>Grid Outages</strong>, <strong>Price Spikes</strong>, <strong>Solar Deficits</strong>, <strong>High Home Load</strong>, and <strong>VPP Events</strong>, plus newly added alerts automatically.
                                                            </p>
                                                        )}
                                                        <button
                                                            type="button"
                                                            className="text-button"
                                                            onClick={handleSwitchToCustom}
                                                            style={{ fontSize: '0.8125rem', marginTop: '0.25rem', padding: 0 }}
                                                        >
                                                            Customize individual alerts...
                                                        </button>
                                                    </div>
                                                </div>
                                            ) : (
                                                <>
                                                    {/* Grid Outage & Restoration */}
                                                    <Field.Root className="form-group switch-group" style={{ marginBottom: 0 }}>
                                                        <div className="switch-row">
                                                            <Switch.Root
                                                                id="gridOutageToggle"
                                                                checked={draftSettings.gridOutageAlert ?? false}
                                                                onCheckedChange={(val) => handleUpdateDraft({ gridOutageAlert: val })}
                                                                className="switch-root"
                                                                aria-label="Grid Outage & Restoration"
                                                            >
                                                                <Switch.Thumb className="switch-thumb" />
                                                            </Switch.Root>
                                                            <Field.Label htmlFor="gridOutageToggle" style={{ cursor: 'pointer' }}>
                                                                Grid Outage & Restoration
                                                            </Field.Label>
                                                            <HelpButton
                                                        title="Grid Outage Alerts"
                                                        ariaLabel="More info about grid outage alerts"
                                                        description={
                                                            <div>
                                                                <p>
                                                                    Alerts you when the utility grid goes down for more than 5 minutes (debounced to filter out momentary flickers), reporting your battery reserve and estimated runtime. Sends an all-clear notification when grid power resumes.
                                                                </p>
                                                                <NotificationSample
                                                                    headerLabel="Sample Outage Alert"
                                                                    title="🚨 Grid Outage Detected"
                                                                    body="Utility grid power lost. Home running on battery (82% SOC, ~9.5 hrs remaining)."
                                                                />
                                                                <NotificationSample
                                                                    headerLabel="Sample Restoration Alert"
                                                                    title="✅ Grid Power Restored"
                                                                    body="Utility grid is back online. Battery has resumed normal operation."
                                                                />
                                                            </div>
                                                        }
                                                    />
                                                </div>
                                                <Field.Description>
                                                    Alert me if utility grid power is lost for &gt;5 minutes, and when grid power resumes.
                                                </Field.Description>
                                            </Field.Root>

                                            <hr className="notif-divider" />

                                            {/* Price Spike Alert */}
                                            <Field.Root className="form-group" style={{ marginBottom: 0 }}>
                                                <div style={{ display: 'flex', alignItems: 'center', gap: '0.35rem', marginBottom: '0.35rem' }}>
                                                    <Field.Label htmlFor="priceSpikeSelect">Price Spike Alert</Field.Label>
                                                    <HelpButton
                                                        title="Price Spike & Dip Alerts"
                                                        ariaLabel="More info about price spike alerts"
                                                        description={
                                                            <div>
                                                                <p>
                                                                    Advance alert sent before an upcoming real-time price surge or unusual price dip (including negative all-in rates). RateRudder compares rates against recent days at that hour to filter out routine scheduled price changes.
                                                                </p>
                                                                <ul>
                                                                    <li><strong>Low Sensitivity:</strong> Alerts only during major, extreme rate surges or deep price plunges.</li>
                                                                    <li><strong>Medium Sensitivity:</strong> Recommended; alerts during notable, unexpected price spikes or dips.</li>
                                                                    <li><strong>High Sensitivity:</strong> Alerts earlier on smaller rate changes for maximum advance notice.</li>
                                                                </ul>
                                                                <NotificationSample
                                                                    headerLabel="Sample Price Spike Alert"
                                                                    title="⚡ Price Spike Alert: $0.45/kWh Expected"
                                                                    body="Upcoming rate at 2:00 PM is $0.45/kWh (unusually high vs recent days). Battery will prioritize home loads to shield from peak cost."
                                                                />
                                                            </div>
                                                        }
                                                    />
                                                </div>
                                                <Select.Root
                                                    value={draftSettings.priceSpikeAlert || 'disabled'}
                                                    onValueChange={(val) => handleUpdateDraft({ priceSpikeAlert: (val === 'disabled' ? '' : val) as AnomalyAlertSensitivity })}
                                                >
                                                    <Select.Trigger className="select-trigger" id="priceSpikeSelect" aria-label="Real-Time Price Spike Alert">
                                                        <Select.Value placeholder="Select sensitivity...">
                                                            {priceSpikeLabels[draftSettings.priceSpikeAlert || ''] || 'Disabled'}
                                                        </Select.Value>
                                                        <Select.Icon style={{ display: 'flex', alignItems: 'center' }}>
                                                            <svg width="12" height="12" viewBox="0 0 12 12" fill="none" xmlns="http://www.w3.org/2000/svg" aria-hidden="true">
                                                                <path d="M2.5 4.5L6 8L9.5 4.5" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round"/>
                                                            </svg>
                                                        </Select.Icon>
                                                    </Select.Trigger>
                                                    <Select.Portal>
                                                        <Select.Positioner className="select-positioner" alignItemWithTrigger={false} side="bottom" align="start" sideOffset={4}>
                                                            <Select.Popup className="select-popup">
                                                                <Select.List>
                                                                    <Select.Item className="select-item" value="disabled">
                                                                        <Select.ItemText>Disabled</Select.ItemText>
                                                                    </Select.Item>
                                                                    <Select.Item className="select-item" value="low">
                                                                        <Select.ItemText>Low Sensitivity</Select.ItemText>
                                                                    </Select.Item>
                                                                    <Select.Item className="select-item" value="medium">
                                                                        <Select.ItemText>Medium Sensitivity</Select.ItemText>
                                                                    </Select.Item>
                                                                    <Select.Item className="select-item" value="high">
                                                                        <Select.ItemText>High Sensitivity</Select.ItemText>
                                                                    </Select.Item>
                                                                </Select.List>
                                                            </Select.Popup>
                                                        </Select.Positioner>
                                                    </Select.Portal>
                                                </Select.Root>
                                                <Field.Description>
                                                    Advance warning when electricity prices surge or dip abnormally.
                                                </Field.Description>
                                            </Field.Root>

                                            <hr className="notif-divider" />

                                            {/* Solar Underproduction Alert */}
                                            <Field.Root className="form-group" style={{ marginBottom: 0 }}>
                                                <div style={{ display: 'flex', alignItems: 'center', gap: '0.35rem', marginBottom: '0.35rem' }}>
                                                    <Field.Label htmlFor="solarUnderproductionSelect">Solar Underproduction Alert</Field.Label>
                                                    <HelpButton
                                                        title="Solar Underproduction Alerts"
                                                        ariaLabel="More info about solar underproduction alerts"
                                                        description={
                                                            <div>
                                                                <p>
                                                                    Midday check alerting you when solar generation falls substantially below weather forecast expectations. Automatically suppressed during overcast weather, storms, or equipment alarms.
                                                                </p>
                                                                <ul>
                                                                    <li><strong>Low Sensitivity:</strong> Alerts only during severe, unexpected generation shortfalls.</li>
                                                                    <li><strong>Medium Sensitivity:</strong> Recommended; alerts when generation is noticeably below expected levels.</li>
                                                                    <li><strong>High Sensitivity:</strong> Alerts on moderate underproduction for closer system monitoring.</li>
                                                                </ul>
                                                                <NotificationSample
                                                                    headerLabel="Sample Solar Underproduction Alert"
                                                                    title="⚠️ Solar Underproduction Alert"
                                                                    body="Solar panels are generating 1.2 kW, significantly below the 5.4 kW forecast for this hour. Check your solar inverter or breakers."
                                                                />
                                                            </div>
                                                        }
                                                    />
                                                </div>
                                                <Select.Root
                                                    value={draftSettings.solarUnderproductionAlert || 'disabled'}
                                                    onValueChange={(val) => handleUpdateDraft({ solarUnderproductionAlert: (val === 'disabled' ? '' : val) as AnomalyAlertSensitivity })}
                                                >
                                                    <Select.Trigger className="select-trigger" id="solarUnderproductionSelect" aria-label="Unexpected Solar Underproduction">
                                                        <Select.Value placeholder="Select sensitivity...">
                                                            {solarUnderproductionLabels[draftSettings.solarUnderproductionAlert || ''] || 'Disabled'}
                                                        </Select.Value>
                                                        <Select.Icon style={{ display: 'flex', alignItems: 'center' }}>
                                                            <svg width="12" height="12" viewBox="0 0 12 12" fill="none" xmlns="http://www.w3.org/2000/svg" aria-hidden="true">
                                                                <path d="M2.5 4.5L6 8L9.5 4.5" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round"/>
                                                            </svg>
                                                        </Select.Icon>
                                                    </Select.Trigger>
                                                    <Select.Portal>
                                                        <Select.Positioner className="select-positioner" alignItemWithTrigger={false} side="bottom" align="start" sideOffset={4}>
                                                            <Select.Popup className="select-popup">
                                                                <Select.List>
                                                                    <Select.Item className="select-item" value="disabled">
                                                                        <Select.ItemText>Disabled</Select.ItemText>
                                                                    </Select.Item>
                                                                    <Select.Item className="select-item" value="low">
                                                                        <Select.ItemText>Low Sensitivity</Select.ItemText>
                                                                    </Select.Item>
                                                                    <Select.Item className="select-item" value="medium">
                                                                        <Select.ItemText>Medium Sensitivity</Select.ItemText>
                                                                    </Select.Item>
                                                                    <Select.Item className="select-item" value="high">
                                                                        <Select.ItemText>High Sensitivity</Select.ItemText>
                                                                    </Select.Item>
                                                                </Select.List>
                                                            </Select.Popup>
                                                        </Select.Positioner>
                                                    </Select.Portal>
                                                </Select.Root>
                                                <Field.Description>
                                                    Alert me if midday solar falls significantly below weather forecast.
                                                </Field.Description>
                                            </Field.Root>

                                            <hr className="notif-divider" />

                                            {/* High Home Load & Battery Depletion Alert */}
                                            <Field.Root className="form-group" style={{ marginBottom: 0 }}>
                                                <div style={{ display: 'flex', alignItems: 'center', gap: '0.35rem', marginBottom: '0.35rem' }}>
                                                    <Field.Label htmlFor="highHomeLoadSelect">High Home Load Alert</Field.Label>
                                                    <HelpButton
                                                        title="High Home Load Alerts"
                                                        ariaLabel="More info about high home load alerts"
                                                        description={
                                                            <div>
                                                                <p>
                                                                    Alerts you when home electricity consumption surges abnormally, warning whether your battery will run out or has already reached reserve, with actionable electricity price guidance. Automatically suppressed during detected overnight EV charging (when EV Charging Standby is enabled), solar coverage, and off-peak cheapest rate hours (on low/medium sensitivity).
                                                                </p>
                                                                <ul>
                                                                    <li><strong>Low Sensitivity:</strong> Alerts only during extreme, unusually high home load surges for this time of day.</li>
                                                                    <li><strong>Medium Sensitivity:</strong> Recommended; alerts on large, unusual home load surges for this time of day.</li>
                                                                    <li><strong>High Sensitivity:</strong> Alerts on elevated home loads above your typical usage for closer monitoring.</li>
                                                                </ul>
                                                                <NotificationSample
                                                                    headerLabel="Sample High Home Load Alert"
                                                                    title="⚠️ High Home Load Detected"
                                                                    body="Large unusual home load detected (10.6 kW). Battery will run out in ~13 min (SOC 39%). Grid will be used. Rates are currently at today's peak ($0.38/kWh). Consider waiting until 8 PM when rates drop to $0.12/kWh."
                                                                />
                                                            </div>
                                                        }
                                                    />
                                                </div>
                                                <Select.Root
                                                    value={draftSettings.highHomeLoadAlert || 'disabled'}
                                                    onValueChange={(val) => handleUpdateDraft({ highHomeLoadAlert: (val === 'disabled' ? '' : val) as AnomalyAlertSensitivity })}
                                                >
                                                    <Select.Trigger className="select-trigger" id="highHomeLoadSelect" aria-label="Large Unusual Home Load">
                                                        <Select.Value placeholder="Select sensitivity...">
                                                            {highHomeLoadLabels[draftSettings.highHomeLoadAlert || ''] || 'Disabled'}
                                                        </Select.Value>
                                                        <Select.Icon style={{ display: 'flex', alignItems: 'center' }}>
                                                            <svg width="12" height="12" viewBox="0 0 12 12" fill="none" xmlns="http://www.w3.org/2000/svg" aria-hidden="true">
                                                                <path d="M2.5 4.5L6 8L9.5 4.5" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round"/>
                                                            </svg>
                                                        </Select.Icon>
                                                    </Select.Trigger>
                                                    <Select.Portal>
                                                        <Select.Positioner className="select-positioner" alignItemWithTrigger={false} side="bottom" align="start" sideOffset={4}>
                                                            <Select.Popup className="select-popup">
                                                                <Select.List>
                                                                    <Select.Item className="select-item" value="disabled">
                                                                        <Select.ItemText>Disabled</Select.ItemText>
                                                                    </Select.Item>
                                                                    <Select.Item className="select-item" value="low">
                                                                        <Select.ItemText>Low Sensitivity</Select.ItemText>
                                                                    </Select.Item>
                                                                    <Select.Item className="select-item" value="medium">
                                                                        <Select.ItemText>Medium Sensitivity</Select.ItemText>
                                                                    </Select.Item>
                                                                    <Select.Item className="select-item" value="high">
                                                                        <Select.ItemText>High Sensitivity</Select.ItemText>
                                                                    </Select.Item>
                                                                </Select.List>
                                                            </Select.Popup>
                                                        </Select.Positioner>
                                                    </Select.Portal>
                                                </Select.Root>
                                                <Field.Description>
                                                    Alert me when home consumption surges and battery will run out or is at reserve.
                                                </Field.Description>
                                            </Field.Root>

                                            <hr className="notif-divider" />

                                            {/* Unplanned VPP Dispatch */}
                                            <Field.Root className="form-group switch-group" style={{ marginBottom: 0 }}>
                                                <div className="switch-row">
                                                    <Switch.Root
                                                        id="vppDispatchToggle"
                                                        checked={draftSettings.vppDispatchAlert ?? false}
                                                        onCheckedChange={(val) => handleUpdateDraft({ vppDispatchAlert: val })}
                                                        className="switch-root"
                                                        aria-label="Unplanned VPP Grid Support Dispatch"
                                                    >
                                                        <Switch.Thumb className="switch-thumb" />
                                                    </Switch.Root>
                                                    <Field.Label htmlFor="vppDispatchToggle" style={{ cursor: 'pointer' }}>
                                                        Unplanned VPP Grid Support Dispatch
                                                    </Field.Label>
                                                    <HelpButton
                                                        title="VPP Dispatch Alerts"
                                                        ariaLabel="More info about VPP dispatch alerts"
                                                        description={
                                                            <div>
                                                                <p>
                                                                    Alerts you immediately when your battery begins discharging to support the grid during an unscheduled demand response or Virtual Power Plant event.
                                                                </p>
                                                                <NotificationSample
                                                                    headerLabel="Sample VPP Dispatch Alert"
                                                                    title="⚡ Virtual Power Plant Active"
                                                                    body="Your battery is discharging to support the electric grid during an unscheduled VPP event."
                                                                />
                                                            </div>
                                                        }
                                                    />
                                                </div>
                                                <Field.Description>
                                                    Alert me when battery discharges during an unscheduled grid support event.
                                                </Field.Description>
                                            </Field.Root>
                                        </>
                                    )}

                                    <hr className="notif-divider" />

                                    {/* Quiet Hours */}
                                    <Field.Root className="form-group switch-group" style={{ marginBottom: 0 }}>
                                        <div className="switch-row">
                                            <Switch.Root
                                                id="quietPeriodToggle"
                                                checked={isQuietPeriodEnabled}
                                                onCheckedChange={handleToggleQuietPeriod}
                                                className="switch-root"
                                                aria-label="Quiet Hours"
                                            >
                                                <Switch.Thumb className="switch-thumb" />
                                            </Switch.Root>
                                            <Field.Label htmlFor="quietPeriodToggle" style={{ cursor: 'pointer' }}>
                                                Quiet Hours
                                            </Field.Label>
                                            <HelpButton
                                                title="Quiet Period"
                                                ariaLabel="More info about quiet period"
                                                description={
                                                    <div>
                                                        <p>
                                                            Set a daily window where real-time push alerts (such as price spikes, solar deficits, high home loads, VPP dispatches, and grid outages) are muted so you aren&apos;t disturbed while sleeping.
                                                        </p>
                                                        <p>
                                                            If an alert condition is still active when quiet hours end, RateRudder will deliver a notification upon wakeup. Grid power restoration alerts muted during quiet hours are only delivered upon wakeup if power returned within the past hour.
                                                        </p>
                                                        <p>
                                                            Scheduled morning and evening summaries are not affected by this window.
                                                        </p>
                                                    </div>
                                                }
                                            />
                                        </div>
                                        <Field.Description>
                                            Temporarily pause alert-style push notifications during sleeping hours.
                                        </Field.Description>
                                    </Field.Root>

                                    {isQuietPeriodEnabled && (
                                        <div style={{ display: 'flex', flexDirection: 'column', gap: '0.75rem', marginTop: '0.25rem' }}>
                                            <div className="notif-row-split">
                                                {/* Start Hour Dropdown */}
                                                <Field.Root className="form-group compact">
                                                    <Field.Label htmlFor="quietPeriodStartHour" style={{ marginBottom: '0.35rem', display: 'block' }}>Quiet Time Starts</Field.Label>
                                                    <Select.Root
                                                        value={String(quietStartHour)}
                                                        onValueChange={(val) => handleQuietStartHourChange(parseInt(val as string, 10))}
                                                    >
                                                        <Select.Trigger className="select-trigger" id="quietPeriodStartHour" aria-label="Quiet Period Start Time">
                                                            <Select.Value>
                                                                {formatHour12(quietStartHour)}
                                                            </Select.Value>
                                                            <Select.Icon style={{ display: 'flex', alignItems: 'center' }}>
                                                                <svg width="12" height="12" viewBox="0 0 12 12" fill="none" xmlns="http://www.w3.org/2000/svg" aria-hidden="true">
                                                                    <path d="M2.5 4.5L6 8L9.5 4.5" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round"/>
                                                                </svg>
                                                            </Select.Icon>
                                                        </Select.Trigger>
                                                        <Select.Portal>
                                                            <Select.Positioner className="select-positioner" alignItemWithTrigger={false} side="bottom" align="start" sideOffset={4}>
                                                                <Select.Popup className="select-popup">
                                                                    <Select.List>
                                                                        {Array.from({ length: 24 }, (_, i) => (
                                                                            <Select.Item key={i} className="select-item" value={String(i)}>
                                                                                <Select.ItemText>{formatHour12(i)}</Select.ItemText>
                                                                            </Select.Item>
                                                                        ))}
                                                                    </Select.List>
                                                                </Select.Popup>
                                                            </Select.Positioner>
                                                        </Select.Portal>
                                                    </Select.Root>
                                                </Field.Root>

                                                {/* End Hour Dropdown */}
                                                <Field.Root className="form-group compact">
                                                    <Field.Label htmlFor="quietPeriodEndHour" style={{ marginBottom: '0.35rem', display: 'block' }}>Quiet Time Ends</Field.Label>
                                                    <Select.Root
                                                        value={String(quietEndHour)}
                                                        onValueChange={(val) => handleQuietEndHourChange(parseInt(val as string, 10))}
                                                    >
                                                        <Select.Trigger className="select-trigger" id="quietPeriodEndHour" aria-label="Quiet Period End Time">
                                                            <Select.Value>
                                                                {formatHour12(quietEndHour)}
                                                            </Select.Value>
                                                            <Select.Icon style={{ display: 'flex', alignItems: 'center' }}>
                                                                <svg width="12" height="12" viewBox="0 0 12 12" fill="none" xmlns="http://www.w3.org/2000/svg" aria-hidden="true">
                                                                    <path d="M2.5 4.5L6 8L9.5 4.5" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round"/>
                                                                </svg>
                                                            </Select.Icon>
                                                        </Select.Trigger>
                                                        <Select.Portal>
                                                            <Select.Positioner className="select-positioner" alignItemWithTrigger={false} side="bottom" align="start" sideOffset={4}>
                                                                <Select.Popup className="select-popup">
                                                                    <Select.List>
                                                                        {Array.from({ length: 24 }, (_, i) => (
                                                                            <Select.Item key={i} className="select-item" value={String(i)}>
                                                                                <Select.ItemText>{formatHour12(i)}</Select.ItemText>
                                                                            </Select.Item>
                                                                        ))}
                                                                    </Select.List>
                                                                </Select.Popup>
                                                            </Select.Positioner>
                                                        </Select.Portal>
                                                    </Select.Root>
                                                </Field.Root>
                                            </div>

                                            {isQuietPeriodInvalid && (
                                                <div className="quiet-period-error" role="alert">
                                                    Quiet period start and end time cannot be the same.
                                                </div>
                                            )}

                                            <div className="quiet-period-info">
                                                <p>
                                                    Alert-style notifications (price spikes, solar deficits, high home loads, VPP events, and grid outages) will be suppressed from {formatHour12(quietStartHour)} to {formatHour12(quietEndHour)}.
                                                    If an alert condition is still active when quiet hours end, you will receive an alert upon wakeup (grid restoration alerts are only delivered if power returned within the past hour).
                                                    Daily morning and evening summaries are excluded and follow their scheduled delivery times.
                                                </p>
                                            </div>
                                        </div>
                                    )}
                                        </div>
                                    </div>
                                )}
                            </>
                        )}
                    </div>

                    {/* Modal Footer Action Bar */}
                    <div className={`modal-footer ${hasUnsavedChanges ? 'modal-footer-dirty' : ''}`}>
                        {hasUnsavedChanges && (
                            <div className="modal-unsaved-indicator" data-testid="unsaved-changes-indicator">
                                <span className="modal-unsaved-dot" aria-hidden="true" />
                                <span>Unsaved changes for {activeSiteName || 'this site'}</span>
                            </div>
                        )}
                        <div className="modal-footer-right">
                            {hasUnsavedChanges && (
                                <button
                                    type="button"
                                    className="btn btn-ghost-muted"
                                    onClick={handleDiscardChanges}
                                    disabled={saving || subscribing || Boolean(removingEndpoint)}
                                >
                                    Discard Changes
                                </button>
                            )}
                            <button
                                type="button"
                                className="btn btn-secondary"
                                onClick={handleAttemptClose}
                                disabled={saving || subscribing || Boolean(removingEndpoint)}
                            >
                                Cancel
                            </button>
                            {!isActiveAllSites && (
                                <button
                                    type="button"
                                    className="btn btn-primary"
                                    onClick={handleSavePreferences}
                                    disabled={saving || subscribing || Boolean(removingEndpoint) || loading || siteLoading || siteLoadError || !activeSiteID || isQuietPeriodInvalid}
                                >
                                    {saving ? 'Saving...' : 'Save Preferences'}
                                </button>
                            )}
                        </div>
                    </div>
                </Dialog.Popup>
            </Dialog.Portal>
        </Dialog.Root>
    );
};
