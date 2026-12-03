import { lazy, Suspense, useEffect, useState, useRef, useMemo } from 'react';
import { useLocation } from 'wouter';
import { updateSettings, fetchUtilities, fetchESSList, submitESSStage, deleteSite, deleteUser, fetchUtilityPeriods, fetchApps, createApp, revokeApp, AppType, type Settings as SettingsType, type UtilityProviderInfo, type UtilityRateOption, type ESSProviderInfo, type ESSCredentialField, type CredentialsPayload, type UserSite, type TimePeriod, type MinBatterySOCPeriod, type UserApp } from '../api';
import { Field } from '@base-ui/react/field';
import { Input } from '@base-ui/react/input';
import { Button } from '@base-ui/react/button';
import { Switch } from '@base-ui/react/switch';
import { Select } from '@base-ui/react/select';
import { Combobox } from '@base-ui/react/combobox';
import { Dialog } from '@base-ui/react/dialog';
import { Collapsible } from '@base-ui/react/collapsible';
import { InterestForm } from '../components/InterestForm';
import { HelpButton } from '../components/HelpButton';
import { isESSEnabled } from '../utils/enabledProviders';
import { useFeatureFlag } from '../utils/features';
import { areSettingsEqual } from '../utils/settingsUtils';
import './Settings.css';

const ConnectAIDialog = lazy(() =>
    import('../components/ConnectAIDialog').then((m) => ({ default: m.ConnectAIDialog }))
);

const countries = [
    { label: 'United States', value: 'US' },
    { label: 'United Kingdom', value: 'GB' },
    { label: 'Canada', value: 'CA' },
    { label: 'Australia', value: 'AU' },
    { label: 'Germany', value: 'DE' },
    { label: 'France', value: 'FR' },
    { label: 'Italy', value: 'IT' },
    { label: 'Spain', value: 'ES' },
    { label: 'Netherlands', value: 'NL' },
    { label: 'Belgium', value: 'BE' },
    { label: 'Switzerland', value: 'CH' },
    { label: 'Austria', value: 'AT' },
    { label: 'Sweden', value: 'SE' },
    { label: 'Norway', value: 'NO' },
    { label: 'Denmark', value: 'DK' },
    { label: 'Finland', value: 'FI' },
    { label: 'Ireland', value: 'IE' },
    { label: 'New Zealand', value: 'NZ' },
    { label: 'Japan', value: 'JP' },
    { label: 'South Korea', value: 'KR' },
    { label: 'Singapore', value: 'SG' },
    { label: 'Brazil', value: 'BR' },
    { label: 'Mexico', value: 'MX' },
    { label: 'India', value: 'IN' },
    { label: 'South Africa', value: 'ZA' }
];

// Use Balanced profile degradation defaults for low-margin warnings rather than
// adding per-profile complexity for a 1-cent difference.
// Keep roughly aligned with Settings.GetOptimizationParams in pkg/types/settings.go.
const minArbitrageWarningDollarsPerKWH = 0.02;
const minBatteryExportWarningDollarsPerKWH = 0.03;

interface LocationFormProps {
    settings: SettingsType;
    onChange: <K extends keyof SettingsType>(field: K, value: SettingsType[K]) => void;
}

const LocationForm = ({ settings, onChange }: LocationFormProps) => {
    return (
        <>
            <Field.Root className="form-group">
                <Field.Label htmlFor="countryCode">Country</Field.Label>
                <Combobox.Root
                    value={countries.find(c => c.value === settings.countryCode) ?? null}
                    onValueChange={(item) => onChange("countryCode", item?.value ?? '')}
                    items={countries}
                    isItemEqualToValue={(item, val) => item.value === val.value}
                >
                    <div className="combobox-input-wrapper select-trigger">
                        <Combobox.Input placeholder="Select a country..." id="countryCode" className="combobox-input" />
                        <Combobox.Trigger className="combobox-trigger">
                            <svg width="15" height="15" viewBox="0 0 15 15" fill="none" xmlns="http://www.w3.org/2000/svg" aria-hidden="true">
                                <path d="M4.18179 6.18181C4.35753 6.00608 4.64245 6.00608 4.81819 6.18181L7.49999 8.86362L10.1818 6.18181C10.3575 6.00608 10.6424 6.00608 10.8182 6.18181C10.9939 6.35755 10.9939 6.64247 10.8182 6.81821L7.81819 9.81821C7.73379 9.9026 7.61934 9.95001 7.49999 9.95001C7.38064 9.95001 7.26618 9.9026 7.18179 9.81821L4.18179 6.81821C4.00605 6.64247 4.00605 6.35755 4.18179 6.18181Z" fill="currentColor" fillRule="evenodd" clipRule="evenodd"></path>
                            </svg>
                        </Combobox.Trigger>
                    </div>
                    <Combobox.Portal>
                        <Combobox.Positioner className="select-positioner">
                            <Combobox.Popup className="select-popup">
                                <Combobox.List>
                                    {(item: { label: string, value: string }) => (
                                        <Combobox.Item key={item.value} value={item} className="select-item">
                                            {item.label}
                                        </Combobox.Item>
                                    )}
                                </Combobox.List>
                            </Combobox.Popup>
                        </Combobox.Positioner>
                    </Combobox.Portal>
                </Combobox.Root>
            </Field.Root>

            <Field.Root className="form-group">
                <Field.Label htmlFor="postalCode">Zip/Postal Code</Field.Label>
                <Input
                    id="postalCode"
                    type="text"
                    value={settings.postalCode || ''}
                    onChange={(e) => onChange("postalCode", e.target.value)}
                    placeholder="e.g. 90210"
                />
            </Field.Root>

            <div className="weather-attribution">
                Weather data provided by{' '}
                <a href="https://open-meteo.com/" target="_blank" rel="noopener noreferrer">
                    Open-Meteo
                </a>{' '}
                to improve solar prediction.
            </div>
        </>
    );
};

type UtilityRateOptionValue = string | number | boolean | undefined;
type UtilityRateOptionsMap = Record<string, UtilityRateOptionValue>;

interface UtilityFormProps {
    settings: SettingsType;
    onChange: <K extends keyof SettingsType>(field: K, value: SettingsType[K]) => void;
    utilities: UtilityProviderInfo[];
    isWizard?: boolean;
    editUtility?: boolean;
    setEditUtility?: (val: boolean) => void;
    isUtilityDirty?: boolean;
    setIsUtilityDirty?: (val: boolean) => void;
    onUtilityChange?: (provider: string, rate: string, options: UtilityRateOptionsMap) => void;
}

const isValidUtilityOptionValue = (
    opt: UtilityRateOption,
    val: UtilityRateOptionValue
): boolean => {
    if (val === undefined || val === null || val === '') {
        return false;
    }
    if (opt.type === 'select' && opt.choices && opt.choices.length > 0) {
        return opt.choices.some(c => c.value === val);
    }
    return true;
};

const getEffectiveOptionValue = (
    opt: UtilityRateOption,
    rateOptions: UtilityRateOptionsMap | undefined
): UtilityRateOptionValue => {
    const val = rateOptions?.[opt.field];
    if (isValidUtilityOptionValue(opt, val)) {
        return val;
    }
    if (opt.type === 'switch') {
        return !!opt.default;
    }
    return opt.default;
};

const isUtilityOptionVisible = (
    opt: UtilityRateOption,
    allOptions: UtilityRateOption[],
    rateOptions: UtilityRateOptionsMap | undefined
): boolean => {
    if (opt.hidden) {
        return false;
    }
    if (!opt.dependsOn) {
        return true;
    }
    return Object.entries(opt.dependsOn).every(([depField, allowedValues]) => {
        const depOpt = allOptions.find(o => o.field === depField);
        const val = depOpt ? getEffectiveOptionValue(depOpt, rateOptions) : rateOptions?.[depField];
        return allowedValues.some(v => v === val);
    });
};

const applyVisibleUtilityOptionDefaults = (
    rateOptions: UtilityRateOption[],
    currentOpts: UtilityRateOptionsMap | undefined
): UtilityRateOptionsMap => {
    const finalOpts = { ...currentOpts };
    rateOptions.forEach(opt => {
        if (!isUtilityOptionVisible(opt, rateOptions, finalOpts)) {
            return;
        }
        if (!isValidUtilityOptionValue(opt, finalOpts[opt.field])) {
            if (opt.default !== undefined) {
                finalOpts[opt.field] = opt.default;
            }
        }
    });
    return finalOpts;
};

const UtilityForm = ({
    settings,
    onChange,
    utilities,
    isWizard = false,
    editUtility = false,
    setEditUtility,
    isUtilityDirty = false,
    setIsUtilityDirty,
    onUtilityChange
}: UtilityFormProps) => {
    const sortedUtilities = useMemo(() => utilities
        .filter(u => !u.hidden || u.id === settings.utilityProvider)
        .map(u => ({ label: u.name, value: u.id }))
        .sort((a, b) => a.label.localeCompare(b.label)), [utilities, settings.utilityProvider]);

    const selectedUtility = useMemo(
        () => sortedUtilities.find(u => u.value === settings.utilityProvider) ?? null,
        [sortedUtilities, settings.utilityProvider]
    );

    const renderFormFields = () => (
        <>
            <Field.Root className="form-group">
                <Field.Label htmlFor={isWizard ? "wizardUtilityService" : "utilityService"}>
                    Utility Provider
                </Field.Label>
                <Combobox.Root
                    value={selectedUtility}
                    onValueChange={(item) => {
                        if (setEditUtility) setEditUtility(true);
                        if (setIsUtilityDirty) setIsUtilityDirty(true);
                        const providerID = item?.value ?? '';
                        const provider = utilities.find(u => u.id === providerID);
                        const newSettings = {
                            ...settings,
                            utilityProvider: providerID,
                            utilityRate: "",
                            utilityRateOptions: {}
                        };

                        if (provider?.rates && provider.rates.length === 1) {
                            const rate = provider.rates[0];
                            newSettings.utilityRate = rate.id;
                            const newOpts: Record<string, string | number | boolean> = {};
                            (rate.options || []).forEach((opt: UtilityRateOption) => {
                                if (opt.default !== undefined) {
                                    newOpts[opt.field] = opt.default;
                                }
                            });
                            newSettings.utilityRateOptions = newOpts;
                        }

                        onChange('utilityProvider', newSettings.utilityProvider);
                        onChange('utilityRate', newSettings.utilityRate);
                        onChange('utilityRateOptions', newSettings.utilityRateOptions);
                        if (onUtilityChange) {
                            onUtilityChange(newSettings.utilityProvider, newSettings.utilityRate, newSettings.utilityRateOptions);
                        }
                    }}
                    items={sortedUtilities}
                    isItemEqualToValue={(item, val) => item.value === val.value}
                >
                    <div className="combobox-input-wrapper select-trigger">
                        <Combobox.Input
                            placeholder="Select a utility..."
                            id={isWizard ? "wizardUtilityService" : "utilityService"}
                            className="combobox-input"
                        />
                        <Combobox.Trigger className="combobox-trigger" aria-label={isWizard ? "Utility Provider" : "Open popup"}>
                            <svg width="12" height="12" viewBox="0 0 12 12" fill="none" xmlns="http://www.w3.org/2000/svg" aria-hidden="true">
                                <path d="M2.5 4.5L6 8L9.5 4.5" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round"/>
                            </svg>
                        </Combobox.Trigger>
                    </div>
                    <Combobox.Portal>
                        <Combobox.Positioner className="select-positioner">
                            <Combobox.Popup className="select-popup">
                                <Combobox.Empty>
                                    <div className="select-item" style={{ pointerEvents: 'none' }}>No utilities found.</div>
                                </Combobox.Empty>
                                <Combobox.List>
                                    {(item: { label: string, value: string }) => (
                                        <Combobox.Item key={item.value} value={item} className="select-item">
                                            {item.label}
                                        </Combobox.Item>
                                    )}
                                </Combobox.List>
                            </Combobox.Popup>
                        </Combobox.Positioner>
                    </Combobox.Portal>
                </Combobox.Root>
            </Field.Root>

            {settings.utilityProvider && (
                <Field.Root className="form-group">
                    <Field.Label htmlFor={isWizard ? "wizardUtilityRate" : "utilityRate"}>{isWizard ? "Rate Plan" : "Rate/Plan"}</Field.Label>
                    <Select.Root
                        value={settings.utilityRate || ""}
                        onValueChange={(value) => {
                            if (setIsUtilityDirty) setIsUtilityDirty(true);
                            const rateID = value as string;
                            const provider = utilities.find(u => u.id === settings.utilityProvider);
                            const rate = (provider?.rates || []).find(r => r.id === rateID);
                            onChange('utilityRate', rateID);
                            if (rate) {
                                const newOpts: Record<string, string | number | boolean> = {};
                                (rate.options || []).forEach((opt: UtilityRateOption) => {
                                    if (opt.default !== undefined) {
                                        newOpts[opt.field] = opt.default;
                                    }
                                });
                                onChange('utilityRateOptions', newOpts);
                                if (onUtilityChange) onUtilityChange(settings.utilityProvider, rateID, newOpts);
                            } else {
                                onChange('utilityRateOptions', {});
                                if (onUtilityChange) onUtilityChange(settings.utilityProvider, rateID, {});
                            }
                        }}
                    >
                        <Select.Trigger className="select-trigger" id={isWizard ? "wizardUtilityRate" : "utilityRate"} aria-label={isWizard ? "Rate Plan" : "Rate/Plan"}>
                            <Select.Value placeholder="Select rate plan...">
                                {(utilities.find(u => u.id === settings.utilityProvider)?.rates || []).find(r => r.id === settings.utilityRate)?.name || 'Select rate plan...'}
                            </Select.Value>
                            <Select.Icon style={{ display: 'flex', alignItems: 'center' }}>
                                <svg width="12" height="12" viewBox="0 0 12 12" fill="none" xmlns="http://www.w3.org/2000/svg" aria-hidden="true">
                                    <path d="M2.5 4.5L6 8L9.5 4.5" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round"/>
                                </svg>
                            </Select.Icon>
                        </Select.Trigger>
                        <Select.Portal>
                            <Select.Positioner className="select-positioner">
                                <Select.Popup className="select-popup">
                                    <Select.Item className="select-item" value="">
                                        <Select.ItemText>Select a rate/plan...</Select.ItemText>
                                    </Select.Item>
                                    {(utilities.find(u => u.id === settings.utilityProvider)?.rates || []).map(r => (
                                        <Select.Item key={r.id} className="select-item" value={r.id}>
                                            <Select.ItemText>{r.name}</Select.ItemText>
                                        </Select.Item>
                                    ))}
                                </Select.Popup>
                            </Select.Positioner>
                        </Select.Portal>
                    </Select.Root>
                </Field.Root>
            )}

            {settings.utilityProvider && (() => {
                const provider = utilities.find(u => u.id === settings.utilityProvider);
                if (!provider?.ratesNotice) return null;
                return (
                    <div className="warning-notice" style={{ marginTop: '0.5rem', marginBottom: '0.5rem' }} data-testid="utility-rates-notice">
                        {provider.ratesNotice}
                    </div>
                );
            })()}

            {settings.utilityProvider && settings.utilityRate && (() => {
                const provider = utilities.find(u => u.id === settings.utilityProvider);
                const rate = (provider?.rates || []).find(r => r.id === settings.utilityRate);
                if (!rate || !rate.options) return null;
                const rateOptions = rate.options;
                const visibleOptions = rateOptions.filter((opt: UtilityRateOption) =>
                    isUtilityOptionVisible(opt, rateOptions, settings.utilityRateOptions)
                );
                if (visibleOptions.length === 0) return null;

                return (
                    <div className="sub-section">
                        {visibleOptions.map((opt: UtilityRateOption) => (
                            <Field.Root key={opt.field} className={`form-group ${opt.type === 'switch' ? 'switch-group' : ''}`}>
                                {opt.type === 'select' && (
                                    <>
                                        <Field.Label htmlFor={`opt-${opt.field}`}>{opt.name}</Field.Label>
                                        <Select.Root
                                            value={(() => {
                                                const v = getEffectiveOptionValue(opt, settings.utilityRateOptions);
                                                return v !== undefined ? String(v) : '';
                                            })()}
                                            onValueChange={(value) => {
                                                const newOpts = {
                                                    ...settings.utilityRateOptions,
                                                    [opt.field]: value ?? undefined
                                                };
                                                onChange('utilityRateOptions', newOpts);
                                                if (setIsUtilityDirty) setIsUtilityDirty(true);
                                            }}
                                        >
                                            <Select.Trigger className="select-trigger" id={`opt-${opt.field}`}>
                                                <Select.Value>
                                                    {opt.choices?.find(c => c.value === getEffectiveOptionValue(opt, settings.utilityRateOptions))?.name || getEffectiveOptionValue(opt, settings.utilityRateOptions)}
                                                </Select.Value>
                                                <Select.Icon style={{ display: 'flex', alignItems: 'center' }}>
                                                    <svg width="12" height="12" viewBox="0 0 12 12" fill="none" xmlns="http://www.w3.org/2000/svg" aria-hidden="true">
                                                        <path d="M2.5 4.5L6 8L9.5 4.5" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round"/>
                                                    </svg>
                                                </Select.Icon>
                                            </Select.Trigger>
                                            <Select.Portal>
                                                <Select.Positioner className="select-positioner">
                                                    <Select.Popup className="select-popup">
                                                        {opt.choices?.map((choice) => (
                                                            <Select.Item key={choice.value} className="select-item" value={choice.value}>
                                                                <Select.ItemText>{choice.name}</Select.ItemText>
                                                            </Select.Item>
                                                        ))}
                                                    </Select.Popup>
                                                </Select.Positioner>
                                            </Select.Portal>
                                        </Select.Root>
                                    </>
                                )}
                                {opt.type === 'switch' && (
                                    <>
                                        <div className="switch-row">
                                            <Switch.Root
                                                id={`opt-${opt.field}`}
                                                checked={Boolean(settings.utilityRateOptions?.[opt.field] ?? opt.default)}
                                                onCheckedChange={(checked) => {
                                                    const newOpts = {
                                                        ...settings.utilityRateOptions,
                                                        [opt.field]: checked
                                                    };
                                                    onChange('utilityRateOptions', newOpts);
                                                    if (setIsUtilityDirty) setIsUtilityDirty(true);
                                                }}
                                                className="switch-root"
                                            >
                                                <Switch.Thumb className="switch-thumb" />
                                            </Switch.Root>
                                            <Field.Label htmlFor={`opt-${opt.field}`}>{opt.name}</Field.Label>
                                        </div>
                                    </>
                                )}
                                {opt.description && <Field.Description>{opt.description}</Field.Description>}
                            </Field.Root>
                        ))}
                    </div>
                );
            })()}

            <div className="utility-rate-unsupported-link">
                <Dialog.Root>
                    <Dialog.Trigger className="inline-link" type="button">
                        Don't see your rate or options?
                    </Dialog.Trigger>
                    <Dialog.Portal>
                        <Dialog.Backdrop className="dialog-backdrop" />
                        <Dialog.Popup className="dialog-popup">
                            <Dialog.Title className="dialog-title">Request a Rate or Option</Dialog.Title>
                            <Dialog.Description className="dialog-description">
                                Let us know which utility provider, state, or rate plan options you need.
                            </Dialog.Description>
                            <InterestForm
                                utilitiesList={utilities}
                                hideBattery={true}
                                alwaysShowDetails={true}
                            />
                            <Dialog.Close className="btn btn-secondary dialog-close-btn" type="button">
                                Close
                            </Dialog.Close>
                        </Dialog.Popup>
                    </Dialog.Portal>
                </Dialog.Root>
            </div>

            {!isWizard && editUtility && setEditUtility && (
                <button type="button" className="text-button cancel-button" onClick={() => setEditUtility(false)} aria-label="Finish editing Utility Service">Done</button>
            )}
        </>
    );

    if (isWizard) {
        return renderFormFields();
    }

    return (
        <>
            {settings.utilityProvider && settings.utilityRate && !editUtility && setEditUtility ? (
                <button type="button" className="configured-summary" onClick={() => setEditUtility(true)} aria-label="Edit Utility Service">
                    <div className="summary-info">
                        <span className="summary-label">
                            {utilities.find(u => u.id === settings.utilityProvider)?.name || settings.utilityProvider}
                        </span>
                        <span className="summary-sublabel">
                            {utilities.find(u => u.id === settings.utilityProvider)?.rates?.find(r => r.id === settings.utilityRate)?.name || settings.utilityRate}
                        </span>
                    </div>
                    <div className={`summary-status ${isUtilityDirty ? 'pending' : ''}`}>
                        {isUtilityDirty ? 'Pending Save' : 'Configured'}
                    </div>
                </button>
            ) : (
                <div className={editUtility ? "edit-section" : ""}>
                    {renderFormFields()}
                </div>
            )}
        </>
    );
};

interface ESSFormProps {
    settings: SettingsType;
    onChange: <K extends keyof SettingsType>(field: K, value: SettingsType[K]) => void;
    essProviders: ESSProviderInfo[];
    essCredentials: Record<string, string>;
    setEssCredentials: React.Dispatch<React.SetStateAction<Record<string, string>>>;
    isESSDirty: boolean;
    setIsESSDirty: (val: boolean) => void;
    isSaving: boolean;
    isStaging: boolean;
    oauthStatus: 'idle' | 'popup_open' | 'success';
    setOauthStatus: (status: 'idle' | 'popup_open' | 'success') => void;
    currentStage: number;
    setCurrentStage: (stage: number | ((prev: number) => number)) => void;
    handleOAuthLogin: (url: string, fieldName: string) => void;
    handleESSContinue: (e?: React.FormEvent | React.MouseEvent) => Promise<void>;
    handleESSResendStage?: (e?: React.FormEvent | React.MouseEvent) => Promise<void>;
    resendCooldownSeconds?: number;
    onStage0FieldChange?: () => void;
    stageMessage?: string | null;
    isWizard?: boolean;
    editESS?: boolean;
    setEditESS?: (val: boolean) => void;
    essAuthStatus?: SettingsType['essAuthStatus'];
    highlightTOU?: boolean;
    hasSavedCredentialsForRetry?: boolean;
}

const MAX_INTERACTIVE_ESS_BACKOFF_SECONDS = 15 * 60;

const getInteractiveESSBackoffSeconds = (failures: number): number => {
    if (failures <= 1) return 0;
    return Math.min(30 * Math.pow(2, failures - 2), MAX_INTERACTIVE_ESS_BACKOFF_SECONDS);
};

const getInteractiveESSResetWindowSeconds = (failures: number): number => {
    return Math.max(2 * getInteractiveESSBackoffSeconds(failures), MAX_INTERACTIVE_ESS_BACKOFF_SECONDS);
};

const getRemainingESSCooldownSeconds = (essAuthStatus?: SettingsType['essAuthStatus'], nowMs: number = Date.now()): number => {
    const userFailures = essAuthStatus?.consecutiveUserFailures ?? 0;
    if (userFailures <= 1 || !essAuthStatus?.lastUserAttempt) return 0;
    const lastMs = new Date(essAuthStatus.lastUserAttempt).getTime();
    if (isNaN(lastMs)) return 0;
    const elapsedSeconds = Math.max(0, Math.floor((nowMs - lastMs) / 1000));
    if (elapsedSeconds >= getInteractiveESSResetWindowSeconds(userFailures)) return 0;
    const backoffSeconds = getInteractiveESSBackoffSeconds(userFailures);
    return Math.max(0, backoffSeconds - elapsedSeconds);
};

const hasRecentFirstInteractiveFailure = (essAuthStatus?: SettingsType['essAuthStatus'], nowMs: number = Date.now()): boolean => {
    const userFailures = essAuthStatus?.consecutiveUserFailures ?? 0;
    if (userFailures !== 1 || !essAuthStatus?.lastUserAttempt) return false;
    const lastMs = new Date(essAuthStatus.lastUserAttempt).getTime();
    if (isNaN(lastMs)) return false;
    const elapsedSeconds = Math.max(0, Math.floor((nowMs - lastMs) / 1000));
    return elapsedSeconds < MAX_INTERACTIVE_ESS_BACKOFF_SECONDS;
};

const formatWaitDuration = (seconds: number): string => {
    const total = Math.max(0, Math.ceil(seconds));
    const mins = Math.floor(total / 60);
    const secs = total % 60;
    if (mins > 0 && secs > 0) return `${mins}m ${secs}s`;
    if (mins > 0) return `${mins}m`;
    return `${secs}s`;
};

const formatESSRateLimitError = (errMsg: string): string => {
    if (/ESS rate limited, try again in /i.test(errMsg)) {
        return `${errMsg}. RateRudder temporarily pauses login attempts after repeated failures to protect your battery manufacturer account from being locked out.`;
    }
    return errMsg;
};

const isESSAuthFailureError = (errMsg: string): boolean => {
    if (/ESS rate limited/i.test(errMsg)) return false;
    if (/verification code was sent|needs next stage/i.test(errMsg)) return false;
    if (/^failed to verify ess credentials:/i.test(errMsg)) return true;
    if (/invalid utility|location data|postal code|minimum battery|arbitrage|coverage|release|failed to get settings|failed to encrypt|failed to save settings|network|failed to fetch/i.test(errMsg)) {
        return false;
    }
    return true;
};

const getESSGridSummary = (gridCharge?: boolean, exportSolar?: boolean, exportBatteries?: boolean, hasCredentials?: boolean) => {
    if (!hasCredentials) {
        return 'Grid settings will be automatically detected on save';
    }
    const chargeText = gridCharge ? 'Grid Charging' : 'No Grid Charging';
    let exportText = 'No Export';
    if (exportSolar && exportBatteries) {
        exportText = 'Export: Solar & Battery';
    } else if (exportSolar) {
        exportText = 'Export: Solar Only';
    } else if (exportBatteries) {
        exportText = 'Export: Battery Only';
    }
    return `${chargeText} • ${exportText}`;
};

const ESSForm = ({
    settings,
    onChange,
    essProviders,
    essCredentials,
    setEssCredentials,
    isESSDirty,
    setIsESSDirty,
    isSaving,
    isStaging,
    oauthStatus,
    setOauthStatus,
    currentStage,
    setCurrentStage,
    handleOAuthLogin,
    handleESSContinue,
    handleESSResendStage,
    resendCooldownSeconds = 0,
    onStage0FieldChange,
    stageMessage,
    isWizard = false,
    editESS = false,
    setEditESS,
    essAuthStatus,
    highlightTOU = false,
    hasSavedCredentialsForRetry = false
}: ESSFormProps) => {
    const provider = essProviders.find(p => p.id === settings.ess);
    const maxStage = provider
        ? (provider.credentials || []).reduce((max, cred) => {
              const stage = cred.stage ?? 0;
              return stage > max ? stage : max;
          }, 0)
        : 0;

    const effectiveAuthStatus = essAuthStatus ?? settings.essAuthStatus;
    const [nowMs, setNowMs] = useState(() => Date.now());
    const lastUserAttemptMs = effectiveAuthStatus?.lastUserAttempt ? Date.parse(effectiveAuthStatus.lastUserAttempt) || 0 : 0;
    const effectiveNowMs = Math.max(nowMs, lastUserAttemptMs);
    const consecutiveFailures = effectiveAuthStatus?.consecutiveFailures ?? 0;
    const consecutiveSetFailures = effectiveAuthStatus?.consecutiveSetFailures ?? 0;
    const hasStoredCredsForSelectedESS = Boolean(!isWizard && settings.ess && settings.hasCredentials?.[settings.ess]);
    const isAuthFailing = hasStoredCredsForSelectedESS && (consecutiveFailures >= 3 || consecutiveSetFailures >= 3);
    const enphaseExportSchedules = useFeatureFlag('enphaseExportSchedules');
    const isTOUSupported = settings.ess === 'tesla' || settings.ess === 'franklin' || (settings.ess === 'enphase' && enphaseExportSchedules);
    const cooldownSeconds = getRemainingESSCooldownSeconds(effectiveAuthStatus, effectiveNowMs);
    const isCoolingDown = cooldownSeconds > 0;
    const showFirstRetryCaution = !isCoolingDown && hasRecentFirstInteractiveFailure(effectiveAuthStatus, effectiveNowMs);

    useEffect(() => {
        if (!isCoolingDown) return;
        const timer = setInterval(() => {
            setNowMs(Date.now());
        }, 1000);
        return () => clearInterval(timer);
    }, [isCoolingDown]);

    const renderAuthFailureWarning = () => {
        if (!hasStoredCredsForSelectedESS) return null;
        const actionPrompt = editESS
            ? 'Please update or re-link your credentials below'
            : 'Click Update or select your battery system below to update or re-link your credentials';
        if (consecutiveFailures >= 40) {
            return (
                <div className="warning-notice" style={{ marginTop: 0, marginBottom: '1rem' }} data-testid="ess-auth-warning">
                    ⚠️ <strong>Battery authentication is paused.</strong> To prevent your battery manufacturer from locking out your account, RateRudder stopped retrying automatically. {actionPrompt} to resume automation.
                </div>
            );
        }
        if (consecutiveFailures >= 3) {
            return (
                <div className="warning-notice" style={{ marginTop: 0, marginBottom: '1rem' }} data-testid="ess-auth-warning">
                    ⚠️ <strong>Battery authentication has failed {consecutiveFailures} times in a row.</strong> RateRudder is spacing out background retries so your battery manufacturer account does not get locked out. {actionPrompt}.
                </div>
            );
        }
        if (consecutiveSetFailures >= 40) {
            return (
                <div className="warning-notice" style={{ marginTop: 0, marginBottom: '1rem' }} data-testid="ess-auth-warning">
                    ⚠️ <strong>Applying battery mode changes is paused.</strong>{' '}
                    {settings.ess === 'tesla'
                        ? `RateRudder stopped retrying mode updates due to missing command permissions. ${actionPrompt} and make sure all permissions (including Energy Commands) are checked.`
                        : 'RateRudder stopped retrying mode updates automatically. Please check your battery manufacturer app to make sure your account can change battery settings, or re-authenticate below to resume automation.'}
                </div>
            );
        }
        if (consecutiveSetFailures >= 3) {
            return (
                <div className="warning-notice" style={{ marginTop: 0, marginBottom: '1rem' }} data-testid="ess-auth-warning">
                    ⚠️ <strong>Applying battery mode changes has failed {consecutiveSetFailures} times in a row.</strong>{' '}
                    {settings.ess === 'tesla'
                        ? `${actionPrompt} and make sure all permissions (including Energy Commands) are checked.`
                        : 'Please check your battery manufacturer app to make sure your account can change battery settings, or re-authenticate below.'}
                </div>
            );
        }
        return null;
    };

    const renderCooldownNotice = () => {
        if (!settings.ess) return null;
        if (cooldownSeconds > 0) {
            return (
                <div className="warning-notice" style={{ marginTop: 0, marginBottom: '1rem' }} data-testid="ess-cooldown-warning">
                    ⏳ <strong>Please wait {formatWaitDuration(cooldownSeconds)} before trying again.</strong> To protect your battery manufacturer account from being locked out after repeated failed login attempts, RateRudder temporarily pauses credential retries (up to 15 minutes max). Verify your login in the manufacturer app before retrying.
                </div>
            );
        }
        if (showFirstRetryCaution) {
            return (
                <div className="warning-notice" style={{ marginTop: 0, marginBottom: '1rem' }} data-testid="ess-retry-caution">
                    💡 <strong>Double-check your credentials before trying again.</strong> You can retry immediately right now, but additional failed login attempts will require a short wait (starting at 30 seconds, up to 15 minutes) so we don't lock out your battery manufacturer account.
                </div>
            );
        }
        return null;
    };

    const renderFormFields = () => (
        <>
            {renderAuthFailureWarning()}
            {renderCooldownNotice()}
            <Field.Root className="form-group">
                <Field.Label htmlFor={isWizard ? "wizardESS" : "ess"}>System Type</Field.Label>
                <Select.Root
                    value={settings.ess || ""}
                    onValueChange={(value) => {
                        if (setEditESS) setEditESS(true);
                        setIsESSDirty(true);
                        onChange('ess', value as string);
                        onChange('customGridSettings', false);
                        setEssCredentials({});
                        setOauthStatus('idle');
                        setCurrentStage(0);
                    }}
                >
                    <Select.Trigger className="select-trigger" id={isWizard ? "wizardESS" : "ess"} aria-label="ESS Type">
                        <Select.Value placeholder="Select a system type...">
                            {essProviders.find(u => u.id === settings.ess)?.name || 'Select a system type...'}
                        </Select.Value>
                        <Select.Icon style={{ display: 'flex', alignItems: 'center' }}>
                            <svg width="12" height="12" viewBox="0 0 12 12" fill="none" xmlns="http://www.w3.org/2000/svg" aria-hidden="true">
                                <path d="M2.5 4.5L6 8L9.5 4.5" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round"/>
                            </svg>
                        </Select.Icon>
                    </Select.Trigger>
                    <Select.Portal>
                        <Select.Positioner className="select-positioner">
                            <Select.Popup className="select-popup">
                                <Select.Item className="select-item" value="">
                                    <Select.ItemText>Select a system type...</Select.ItemText>
                                </Select.Item>
                                {essProviders.filter(p => !p.hidden || p.id === settings.ess || isESSEnabled(p.id)).map(p => (
                                    <Select.Item key={p.id} className="select-item" value={p.id}>
                                        <Select.ItemText>{p.name}</Select.ItemText>
                                    </Select.Item>
                                ))}
                            </Select.Popup>
                        </Select.Positioner>
                    </Select.Portal>
                </Select.Root>
            </Field.Root>

            {settings.ess && (
                <div style={{ padding: 0 }}>
                    {(() => {
                        const provider = essProviders.find(p => p.id === settings.ess);
                        if (!provider) return null;

                        return (
                            <>
                                {provider.oAuthURLs && Object.keys(provider.oAuthURLs).length > 0 && (
                                    <div style={{ marginBottom: '1rem' }}>
                                        {provider.oAuthKey && provider.oAuthKey.choices && (
                                            <Field.Root className="form-group" style={{ marginBottom: '1rem' }}>
                                                <Field.Label htmlFor={isWizard ? "wizard-oauth-key" : "oauth-key"}>{provider.oAuthKey.name}</Field.Label>
                                                <Select.Root
                                                    value={essCredentials[provider.oAuthKey.field] || (provider.oAuthKey.default !== undefined ? String(provider.oAuthKey.default) : "")}
                                                    onValueChange={(value) => {
                                                        setEssCredentials({ ...essCredentials, [provider.oAuthKey!.field]: value as string });
                                                        setIsESSDirty(true);
                                                    }}
                                                >
                                                    <Select.Trigger className="select-trigger" id={isWizard ? "wizard-oauth-key" : "oauth-key"} aria-label={provider.oAuthKey.name}>
                                                        <Select.Value>
                                                            {provider.oAuthKey.choices?.find(c => c.value === (essCredentials[provider.oAuthKey!.field] || provider.oAuthKey!.default))?.name || (essCredentials[provider.oAuthKey!.field] || provider.oAuthKey!.default)}
                                                        </Select.Value>
                                                        <Select.Icon style={{ display: 'flex', alignItems: 'center' }}>
                                                            <svg width="12" height="12" viewBox="0 0 12 12" fill="none" xmlns="http://www.w3.org/2000/svg" aria-hidden="true">
                                                                <path d="M2.5 4.5L6 8L9.5 4.5" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round"/>
                                                            </svg>
                                                        </Select.Icon>
                                                    </Select.Trigger>
                                                    <Select.Portal>
                                                        <Select.Positioner className="select-positioner">
                                                            <Select.Popup className="select-popup">
                                                                {provider.oAuthKey.choices.map(c => (
                                                                    <Select.Item key={c.value} className="select-item" value={c.value}>
                                                                        <Select.ItemText>{c.name}</Select.ItemText>
                                                                    </Select.Item>
                                                                ))}
                                                            </Select.Popup>
                                                        </Select.Positioner>
                                                    </Select.Portal>
                                                </Select.Root>
                                                {provider.oAuthKey.description && <Field.Description>{provider.oAuthKey.description}</Field.Description>}
                                            </Field.Root>
                                        )}
                                        {essCredentials.authCode ? (
                                            <div className="success-message" style={{ display: 'flex', alignItems: 'center', gap: '0.5rem', marginTop: 0 }}>
                                                <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="3" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" style={{ marginRight: '0.25rem' }}>
                                                    <polyline points="20 6 9 17 4 12" />
                                                </svg>
                                                Received code! Save Settings below to complete.
                                            </div>
                                        ) : (
                                            <>
                                                {hasSavedCredentialsForRetry && (
                                                    <div className="success-message" style={{ display: 'flex', alignItems: 'center', gap: '0.5rem', marginTop: 0, marginBottom: '0.5rem' }}>
                                                        <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="3" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" style={{ marginRight: '0.25rem' }}>
                                                            <polyline points="20 6 9 17 4 12" />
                                                        </svg>
                                                        Account linked! Click {isWizard ? 'Complete Setup' : 'Save Settings'} below to retry, or log in again to link a different account.
                                                    </div>
                                                )}
                                                <Button
                                                    className="save-button"
                                                    style={{ width: '100%' }}
                                                    disabled={oauthStatus === 'popup_open'}
                                                    onClick={() => {
                                                        const keyVal = String(provider.oAuthKey ? (essCredentials[provider.oAuthKey.field] || provider.oAuthKey.default || Object.keys(provider.oAuthURLs!)[0]) : Object.keys(provider.oAuthURLs!)[0]);
                                                        const url = provider.oAuthURLs![keyVal];
                                                        if (url) {
                                                            handleOAuthLogin(url, "authCode");
                                                        }
                                                    }}
                                                    type="button"
                                                >
                                                    {oauthStatus === 'popup_open' && <span className="loading-spinner" aria-hidden="true"></span>}
                                                    {oauthStatus === 'popup_open' ? 'Awaiting link...' : 'Login to link account'}
                                                </Button>
                                                {oauthStatus === 'popup_open' && (
                                                    <div className="warning-notice" style={{ marginTop: '0.5rem' }}>
                                                        Please complete authentication in the popup window.
                                                    </div>
                                                )}
                                            </>
                                        )}
                                    </div>
                                )}
                                {!((provider.oAuthURLs && Object.keys(provider.oAuthURLs).length > 0)) && hasSavedCredentialsForRetry && (maxStage === 0 || currentStage >= maxStage) && (
                                    <div className="success-message" style={{ display: 'flex', alignItems: 'center', gap: '0.5rem', marginTop: 0, marginBottom: '0.75rem' }}>
                                        <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="3" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" style={{ marginRight: '0.25rem' }}>
                                            <polyline points="20 6 9 17 4 12" />
                                        </svg>
                                        Account verified! Click {isWizard ? 'Complete Setup' : 'Save Settings'} below to retry without entering a new code.
                                    </div>
                                )}
                                {!(hasSavedCredentialsForRetry && (maxStage === 0 || currentStage >= maxStage)) && stageMessage && currentStage > 0 && (
                                    <div className="success-message" style={{ display: 'flex', alignItems: 'center', gap: '0.5rem', marginTop: 0, marginBottom: '0.75rem' }}>
                                        {stageMessage}
                                    </div>
                                )}
                                {(provider.credentials || []).filter(cred => ((cred.stage ?? 0) <= currentStage) && !cred.hidden).map(cred => {
                                    const isStage0LoginField = (cred.stage ?? 0) === 0 && (cred.required || cred.type === 'password');
                                    return (
                                    <Field.Root key={cred.field} className="form-group">
                                        <Field.Label htmlFor={`ess-${cred.field}`}>{cred.name}</Field.Label>
                                        {cred.type === 'select' ? (
                                            <Select.Root
                                                value={essCredentials[cred.field] || (cred.default !== undefined ? String(cred.default) : "")}
                                                disabled={isSaving || isStaging}
                                                onValueChange={(value) => {
                                                    if (isStage0LoginField && (currentStage > 0 || hasSavedCredentialsForRetry)) {
                                                        onStage0FieldChange?.();
                                                    }
                                                    setEssCredentials(prev => ({ ...prev, [cred.field]: value as string }));
                                                    setIsESSDirty(true);
                                                }}
                                            >
                                                <Select.Trigger className="select-trigger" id={`ess-${cred.field}`} aria-label={cred.name}>
                                                    <Select.Value placeholder={`Select ${cred.name}`}>
                                                        {cred.choices?.find(c => c.value === (essCredentials[cred.field] || cred.default))?.name || (essCredentials[cred.field] || cred.default)}
                                                    </Select.Value>
                                                    <Select.Icon style={{ display: 'flex', alignItems: 'center' }}>
                                                        <svg width="12" height="12" viewBox="0 0 12 12" fill="none" xmlns="http://www.w3.org/2000/svg" aria-hidden="true">
                                                            <path d="M2.5 4.5L6 8L9.5 4.5" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round"/>
                                                        </svg>
                                                    </Select.Icon>
                                                </Select.Trigger>
                                                <Select.Portal>
                                                    <Select.Positioner className="select-positioner">
                                                        <Select.Popup className="select-popup">
                                                            {cred.choices?.map((choice) => (
                                                                <Select.Item key={choice.value} className="select-item" value={choice.value}>
                                                                    <Select.ItemText>{choice.name}</Select.ItemText>
                                                                </Select.Item>
                                                            ))}
                                                        </Select.Popup>
                                                    </Select.Positioner>
                                                </Select.Portal>
                                            </Select.Root>
                                        ) : (
                                            <Input
                                                id={`ess-${cred.field}`}
                                                value={essCredentials[cred.field] || (cred.default !== undefined ? String(cred.default) : "")}
                                                type={cred.type === 'password' ? 'password' : 'text'}
                                                disabled={isSaving || isStaging}
                                                onChange={(e) => {
                                                    const nextVal = e.target.value;
                                                    if (isStage0LoginField && (currentStage > 0 || hasSavedCredentialsForRetry)) {
                                                        onStage0FieldChange?.();
                                                    }
                                                    setEssCredentials(prev => ({ ...prev, [cred.field]: nextVal }));
                                                    setIsESSDirty(true);
                                                }}
                                                placeholder={`Enter ${cred.name}`}
                                            />
                                        )}
                                        {cred.description && <Field.Description>{cred.description}</Field.Description>}
                                    </Field.Root>
                                    );
                                })}
                                {currentStage > 0 && maxStage > 0 && !hasSavedCredentialsForRetry && handleESSResendStage && (
                                    <div style={{ marginTop: '-0.25rem', marginBottom: '0.75rem' }}>
                                        <button
                                            type="button"
                                            className="text-button"
                                            style={{ marginTop: 0, padding: 0 }}
                                            onClick={handleESSResendStage}
                                            disabled={isStaging || isSaving || resendCooldownSeconds > 0}
                                        >
                                            {isStaging ? 'Sending code...' : resendCooldownSeconds > 0 ? `Resend Code (${resendCooldownSeconds}s)` : 'Resend Code'}
                                        </button>
                                    </div>
                                )}
                            </>
                        );
                    })()}
                </div>
            )}
        </>
    );

    if (isWizard) {
        return (
            <>
                {renderFormFields()}
                <Field.Root className="form-group" style={{ marginTop: '1.25rem' }}>
                    <Field.Label htmlFor="wizard-minBatterySOC">
                        Emergency Backup Reserve %
                        <HelpButton
                            title="Emergency Backup Reserve %"
                            description="Sets the minimum state-of-charge (SOC) level that RateRudder must preserve in your battery. RateRudder will avoid discharging the battery below this reserve to protect against power outages and grid disruptions."
                        />
                    </Field.Label>
                    <Input
                        id="wizard-minBatterySOC"
                        type="number"
                        step="1"
                        min="0"
                        max="100"
                        value={settings.minBatterySOC ?? 20}
                        onChange={(e) => onChange('minBatterySOC', e.target.value === '' ? ('' as unknown as number) : parseFloat(e.target.value))}
                    />
                    <Field.Description>Reserve kept in the battery for emergency backup during outages.</Field.Description>
                </Field.Root>
            </>
        );
    }

    return (
        <>
            {settings.ess && (settings.hasCredentials?.[settings.ess] || isESSDirty) && !editESS ? (
                <>
                    {renderAuthFailureWarning()}
                    {renderCooldownNotice()}
                    <button type="button" className="configured-summary" onClick={() => setEditESS && setEditESS(true)} aria-label="Edit Energy Storage System">
                        <div className="summary-info">
                            <span className="summary-label">{essProviders.find(p => p.id === settings.ess)?.name || settings.ess || 'Unknown System'}</span>
                            <span className="summary-sublabel">
                                {getESSGridSummary(settings.gridChargeBatteries, settings.gridExportSolar, settings.gridExportBatteries, !!settings.hasCredentials?.[settings.ess])}
                            </span>
                        </div>
                        <div className={`summary-status ${isESSDirty ? 'pending' : isAuthFailing ? 'error' : ''}`}>
                            {isESSDirty ? 'Pending Save' : isAuthFailing ? 'Auth Failing' : 'Connected'}
                        </div>
                    </button>
                </>
            ) : (
                <div className={editESS ? "edit-section" : ""}>
                    {renderFormFields()}

                    {!isWizard && settings.ess && settings.hasCredentials?.[settings.ess] && (
                        <>
                            <div className="grid-strategy-grid" style={{ marginTop: '1rem' }}>
                                <Field.Root className="form-group switch-group compact">
                                    <div className="switch-row">
                                        <Switch.Root
                                            id="gridChargeBatteries"
                                            checked={settings.gridChargeBatteries}
                                            onCheckedChange={(checked) => {
                                                onChange('gridChargeBatteries', checked);
                                                onChange('customGridSettings', true);
                                            }}
                                            className="switch-root"
                                        >
                                            <Switch.Thumb className="switch-thumb" />
                                        </Switch.Root>
                                        <Field.Label htmlFor="gridChargeBatteries">Grid Can Charge Battery</Field.Label>
                                    </div>
                                </Field.Root>

                                <Field.Root className="form-group switch-group compact">
                                    <div className="switch-row">
                                        <Switch.Root
                                            id="gridExportSolar"
                                            checked={settings.gridExportSolar}
                                            onCheckedChange={(checked) => {
                                                if (checked && !settings.gridExportSolar && !settings.gridExportBatteries && isTOUSupported) {
                                                    onChange('manageTOUSchedules', true);
                                                } else if (!checked && !settings.gridExportBatteries && settings.manageTOUSchedules) {
                                                    onChange('manageTOUSchedules', false);
                                                }
                                                onChange('gridExportSolar', checked);
                                                onChange('customGridSettings', true);
                                            }}
                                            className="switch-root"
                                        >
                                            <Switch.Thumb className="switch-thumb" />
                                        </Switch.Root>
                                        <Field.Label htmlFor="gridExportSolar">Export Solar to Grid</Field.Label>
                                    </div>
                                </Field.Root>

                                <Field.Root className="form-group switch-group compact">
                                    <div className="switch-row">
                                        <Switch.Root
                                            id="gridExportBatteries"
                                            checked={settings.gridExportBatteries}
                                            onCheckedChange={(checked) => {
                                                if (checked && !settings.gridExportSolar && !settings.gridExportBatteries && isTOUSupported) {
                                                    onChange('manageTOUSchedules', true);
                                                } else if (!checked && !settings.gridExportSolar && settings.manageTOUSchedules) {
                                                    onChange('manageTOUSchedules', false);
                                                }
                                                onChange('gridExportBatteries', checked);
                                                onChange('customGridSettings', true);
                                            }}
                                            className="switch-root"
                                        >
                                            <Switch.Thumb className="switch-thumb" />
                                        </Switch.Root>
                                        <Field.Label htmlFor="gridExportBatteries">Export Battery to Grid</Field.Label>
                                    </div>
                                </Field.Root>

                                {!settings.gridChargeBatteries && !settings.gridExportSolar && !settings.gridExportBatteries && (
                                    <div className="warning-notice" style={{ gridColumn: '1 / -1', marginTop: 0 }} data-testid="grid-restrictions-warning">
                                        ⚠️ Warning: All grid interactions are disabled. The system will only charge from solar and will not charge from the grid or export any energy.
                                    </div>
                                )}
                            </div>

                            {isTOUSupported && (settings.gridExportSolar || settings.gridExportBatteries) && (
                                <div
                                    className={`grid-strategy-grid tou-management-grid${highlightTOU ? ' highlighted-section' : ''}`}
                                    data-testid="tou-management-section"
                                >
                                    <Field.Root className="form-group switch-group compact" style={{ gridColumn: '1 / -1' }}>
                                        <div className="switch-row">
                                            <Switch.Root
                                                id="manageTOUSchedules"
                                                checked={settings.manageTOUSchedules ?? false}
                                                onCheckedChange={(checked) => {
                                                    onChange('manageTOUSchedules', checked);
                                                }}
                                                className="switch-root"
                                            >
                                                <Switch.Thumb className="switch-thumb" />
                                            </Switch.Root>
                                            <Field.Label htmlFor="manageTOUSchedules">Direct Solar and Battery Export Management</Field.Label>
                                        </div>
                                        <Field.Description>
                                            Allows excess solar power and battery energy to export directly to the grid without charging the battery to 100% first.
                                        </Field.Description>
                                        {settings.manageTOUSchedules && (
                                            <div className="warning-notice" style={{ marginTop: '0.5rem' }}>
                                                {settings.ess === 'enphase'
                                                    ? "Notice: This feature requires RateRudder to sync your Enphase Electricity Rate (TOU) tariff to your utility plan and manage Savings profile switching and Discharge to Grid schedules, overwriting manual TOU or discharge schedules in the Enphase App."
                                                    : "Notice: This feature requires RateRudder to manage your battery's Time-Of-Use (TOU) settings, which will overwrite any existing TOU or tariff schedules configured in your manufacturer app."}
                                            </div>
                                        )}
                                    </Field.Root>
                                </div>
                            )}
                        </>
                    )}

                    {editESS && (
                        <div className="ess-actions" style={{ display: 'flex', gap: '1rem', marginTop: '1.5rem', alignItems: 'center' }}>
                            {maxStage > currentStage && (
                                <button
                                    type="button"
                                    className="save-button"
                                    style={{ width: 'auto', padding: '0.5rem 1.5rem', marginTop: 0 }}
                                    onClick={handleESSContinue}
                                    disabled={isStaging}
                                >
                                    {isStaging && <span className="loading-spinner" aria-hidden="true"></span>}
                                    {isStaging ? 'Submitting...' : 'Continue'}
                                </button>
                            )}
                            <button
                                type="button"
                                className="text-button cancel-button"
                                style={{ marginTop: 0 }}
                                onClick={() => {
                                    if (setEditESS) setEditESS(false);
                                    if (maxStage > 0) {
                                        onStage0FieldChange?.();
                                    } else {
                                        setCurrentStage(0);
                                    }
                                }}
                                aria-label="Finish editing Energy Storage System"
                            >
                                {maxStage > currentStage ? 'Cancel' : 'Done'}
                            </button>
                        </div>
                    )}
                </div>
            )}
        </>
    );
};

const Settings = ({
    siteID,
    settings: parentSettings,
    onSettingsSaved,
    onShowTutorial,
    sites = [],
    beforeLeaveRef
}: {
    siteID?: string,
    settings: SettingsType | null,
    onSettingsSaved?: () => Promise<void>,
    onShowTutorial?: () => void,
    sites?: UserSite[],
    beforeLeaveRef?: React.MutableRefObject<(() => boolean) | null>
}) => {
    const [settings, setSettings] = useState<SettingsType | null>(null);
    const [isUtilityDirty, setIsUtilityDirty] = useState(false);
    const [isESSDirty, setIsESSDirty] = useState(false);
    const [savedCredentialsProviders, setSavedCredentialsProviders] = useState<Record<string, boolean>>({});
    const [reconnectRequiredProviders, setReconnectRequiredProviders] = useState<Record<string, boolean>>({});
    const [utilities, setUtilities] = useState<UtilityProviderInfo[]>([]);
    const [essProviders, setEssProviders] = useState<ESSProviderInfo[]>([]);
    const [loadingLists, setLoadingLists] = useState(true);
    const [isSaving, setIsSaving] = useState(false);
    const [error, setError] = useState<string | null>(null);
    const [successMessage, setSuccessMessage] = useState<string | null>(null);
    const [currentStage, setCurrentStage] = useState(0);
    const [essStageToken, setEssStageToken] = useState<string | null>(null);
    const [isStaging, setIsStaging] = useState(false);
    const [stageMessage, setStageMessage] = useState<string | null>(null);
    const [resendCooldownSeconds, setResendCooldownSeconds] = useState(0);

    useEffect(() => {
        if (resendCooldownSeconds <= 0) return;
        const timer = setInterval(() => {
            setResendCooldownSeconds(prev => (prev > 1 ? prev - 1 : 0));
        }, 1000);
        return () => clearInterval(timer);
    }, [resendCooldownSeconds]);
    const [localEssAuthStatus, setLocalEssAuthStatus] = useState<SettingsType['essAuthStatus']>(undefined);
    const [minArbitrageInput, setMinArbitrageInput] = useState<string>('');
    const [minBatteryExportInput, setMinBatteryExportInput] = useState<string>('');

    const recordInteractiveESSAuthResult = (succeeded: boolean) => {
        const now = new Date();
        const nowIso = now.toISOString();
        const nowTime = now.getTime();
        setLocalEssAuthStatus(prev => {
            const current = prev ?? settings?.essAuthStatus;
            if (succeeded) {
                return {
                    ...current,
                    consecutiveFailures: 0,
                    consecutiveSetFailures: 0,
                    consecutiveUserFailures: 0,
                    lastAttempt: nowIso,
                    lastUserAttempt: nowIso,
                };
            }
            const prevUserFailures = current?.consecutiveUserFailures ?? 0;
            const lastUserMs = current?.lastUserAttempt ? new Date(current.lastUserAttempt).getTime() : 0;
            const resetWindowMs = getInteractiveESSResetWindowSeconds(prevUserFailures) * 1000;
            const expired = !lastUserMs || isNaN(lastUserMs) || (nowTime - lastUserMs) >= resetWindowMs;
            const baseUserFailures = expired ? 0 : prevUserFailures;
            return {
                ...current,
                consecutiveFailures: current?.consecutiveFailures ?? 0,
                lastAttempt: current?.lastAttempt ?? nowIso,
                consecutiveUserFailures: baseUserFailures + 1,
                lastUserAttempt: nowIso,
            };
        });
    };

    const loading = loadingLists || !settings;

    const [, navigate] = useLocation();
    const [forceFullSettings, setForceFullSettings] = useState(false);
    const [wizardStep, setWizardStep] = useState(1);
    const [isInWizard, setIsInWizard] = useState<boolean | null>(null);
    const [showGridSettingsModal, setShowGridSettingsModal] = useState(false);
    const [gridSettingsDirty, setGridSettingsDirty] = useState(false);

    if (settings && isInWizard === null) {
        const isUtility = !!settings.utilityProvider && settings.utilityProvider !== "";
        const isESS = !!settings.ess && settings.ess !== "" && !!settings.hasCredentials?.[settings.ess];
        setIsInWizard(!isUtility && !isESS);
    }

    const [rawUtilityPeriods, setUtilityPeriods] = useState<TimePeriod[] | null>(null);
    const [loadingPeriods, setLoadingPeriods] = useState(false);
    const [scheduleMode, setScheduleMode] = useState<'named' | 'custom'>('named');
    const [editBattery, setEditBattery] = useState(false);
    const [batteryError, setBatteryError] = useState<string | null>(null);

    const [rawApps, setApps] = useState<UserApp[]>([]);
    const [newAppName, setNewAppName] = useState('');
    const [createdToken, setCreatedToken] = useState<string | null>(null);
    const [isCreatingApp, setIsCreatingApp] = useState(false);
    const [appError, setAppError] = useState<string | null>(null);
    const [copiedToken, setCopiedToken] = useState(false);
    const [copiedSummaryUrl, setCopiedSummaryUrl] = useState(false);
    const [copiedMcpUrl, setCopiedMcpUrl] = useState(false);
    const [isConnectAIDialogOpen, setIsConnectAIDialogOpen] = useState(false);
    const [isManualAppsOpen, setIsManualAppsOpen] = useState(false);

    const isAppsFeatureEnabled = useFeatureFlag('connectedApps');
    const apps = !siteID || !isAppsFeatureEnabled ? [] : rawApps;
    const enphaseExportSchedules = useFeatureFlag('enphaseExportSchedules');
    const isTOUSupportedESS = (ess?: string) =>
        ess === 'tesla' || ess === 'franklin' || (ess === 'enphase' && enphaseExportSchedules);
    const hasSettings = settings !== null;
    const utilityPeriods = hasSettings && (!settings?.utilityProvider || !settings?.utilityRate) ? [] : rawUtilityPeriods;
    const hasNamedRatePeriods = utilityPeriods !== null ? utilityPeriods.some(p => p.name && p.name !== '') : true;

    const validateUtilityAndPeriods = async (
        newProvider: string,
        newRate: string,
        newOpts: Record<string, unknown>
    ) => {
        if (!newProvider || !newRate) {
            setUtilityPeriods([]);
            setBatteryError(null);
            return;
        }
        try {
            const fetched = await fetchUtilityPeriods(siteID, newProvider, newRate, newOpts);
            setUtilityPeriods(fetched || []);

            setSettings(prevSettings => {
                if (!prevSettings) return prevSettings;
                const hasExistingPeriods = prevSettings.minBatterySOCPeriods && prevSettings.minBatterySOCPeriods.length > 0;
                if (!hasExistingPeriods) {
                    setBatteryError(null);
                    return prevSettings;
                }

                const isRateBased = scheduleMode === 'named' || prevSettings.minBatterySOCPeriods?.some((p: MinBatterySOCPeriod) => !!p.utilityPeriodName);
                if (isRateBased) {
                    const fetchedNames = fetched ? fetched.filter((p: TimePeriod) => p.name && p.name !== '').map((p: TimePeriod) => p.name!) : [];
                    const uniqueFetchedNames = Array.from(new Set(fetchedNames));

                    if (uniqueFetchedNames.length === 0) {
                        setBatteryError(null);
                        setScheduleMode('custom');
                        const custom: MinBatterySOCPeriod[] = [
                            { hours: [{ hourStart: 0, minuteStart: 0, hourEnd: 24, minuteEnd: 0 }], minBatterySOC: prevSettings.minBatterySOC ?? 20 }
                        ];
                        return {
                            ...prevSettings,
                            minBatterySOCPeriods: custom,
                            minBatterySOC: prevSettings.minBatterySOC ?? 20,
                        };
                    } else {
                        const currentPeriods = prevSettings.minBatterySOCPeriods || [];
                        const reconciledPeriods: MinBatterySOCPeriod[] = uniqueFetchedNames.map(name => {
                            const exact = currentPeriods.find(p => p.utilityPeriodName === name);
                            if (exact) {
                                return { utilityPeriodName: name, minBatterySOC: exact.minBatterySOC };
                            }
                            const fuzzy = currentPeriods.find(p =>
                                p.utilityPeriodName && (
                                    p.utilityPeriodName.toLowerCase().includes(name.toLowerCase()) ||
                                    name.toLowerCase().includes(p.utilityPeriodName.toLowerCase())
                                )
                            );
                            return {
                                utilityPeriodName: name,
                                minBatterySOC: fuzzy ? fuzzy.minBatterySOC : (prevSettings.minBatterySOC ?? 20),
                            };
                        });

                        setBatteryError(null);
                        const minVal = Math.min(...reconciledPeriods.map(p => p.minBatterySOC ?? 0));
                        return {
                            ...prevSettings,
                            minBatterySOCPeriods: reconciledPeriods,
                            minBatterySOC: isFinite(minVal) ? minVal : (prevSettings.minBatterySOC ?? 20),
                        };
                    }
                } else {
                    setBatteryError(null);
                    return prevSettings;
                }
            });
        } catch (err) {
            setUtilityPeriods([]);
            console.error("Failed to re-validate utility periods", err);
        }
    };

    const [prevMinBatterySOCPeriods, setPrevMinBatterySOCPeriods] = useState(settings?.minBatterySOCPeriods);
    if (settings?.minBatterySOCPeriods !== prevMinBatterySOCPeriods) {
        setPrevMinBatterySOCPeriods(settings?.minBatterySOCPeriods);
        if (settings?.minBatterySOCPeriods && settings.minBatterySOCPeriods.length > 0) {
            const hasNamed = settings.minBatterySOCPeriods.some((p: MinBatterySOCPeriod) => p.utilityPeriodName);
            setScheduleMode(hasNamed ? 'named' : 'custom');
        }
    }

    const rateOptionsKey = JSON.stringify(settings?.utilityRateOptions);
    useEffect(() => {
        if (!hasSettings) return;
        if (!settings?.utilityProvider || !settings?.utilityRate) {
            return;
        }
        if (siteID) {
            fetchUtilityPeriods(siteID, settings.utilityProvider, settings.utilityRate, settings.utilityRateOptions)
                .then(periods => setUtilityPeriods(periods || []))
                .catch(() => setUtilityPeriods([]));
        }
    }, [siteID, hasSettings, settings?.utilityProvider, settings?.utilityRate, settings?.utilityRateOptions, rateOptionsKey]);

    const handleOpenReserveSchedule = async () => {
        setLoadingPeriods(true);
        try {
            const fetched = await fetchUtilityPeriods(
                siteID,
                settings?.utilityProvider,
                settings?.utilityRate,
                settings?.utilityRateOptions
            );
            setUtilityPeriods(fetched || []);
            const fetchedNames = fetched ? fetched.filter((p: TimePeriod) => p.name && p.name !== '').map((p: TimePeriod) => p.name!) : [];
            if (fetchedNames.length === 0) {
                setBatteryError(null);
                setScheduleMode('custom');
                const custom: MinBatterySOCPeriod[] = [
                    { hours: [{ hourStart: 0, minuteStart: 0, hourEnd: 24, minuteEnd: 0 }], minBatterySOC: settings?.minBatterySOC ?? 20 }
                ];
                updateMinBatterySOCPeriods(custom);
                return;
            }
            const uniqueNames = Array.from(new Set(fetchedNames));
            const initialPeriods: MinBatterySOCPeriod[] = uniqueNames.map(name => ({
                utilityPeriodName: name,
                minBatterySOC: settings?.minBatterySOC ?? 20,
            }));
            updateMinBatterySOCPeriods(initialPeriods);
            setScheduleMode('named');
            setBatteryError(null);
        } catch {
            setScheduleMode('custom');
            const custom: MinBatterySOCPeriod[] = [
                { hours: [{ hourStart: 0, minuteStart: 0, hourEnd: 24, minuteEnd: 0 }], minBatterySOC: settings?.minBatterySOC ?? 20 }
            ];
            updateMinBatterySOCPeriods(custom);
        } finally {
            setLoadingPeriods(false);
        }
    };

    const normalizeMinBatterySOC = (s: SettingsType): SettingsType => {
        const copy = { ...s };
        if (copy.minBatterySOCPeriods && copy.minBatterySOCPeriods.length > 0) {
            const fallbackSOC = typeof copy.minBatterySOC === 'number' && !isNaN(copy.minBatterySOC) ? copy.minBatterySOC : 20;
            copy.minBatterySOCPeriods = copy.minBatterySOCPeriods.map(p => {
                const parsed = typeof p.minBatterySOC === 'number' ? p.minBatterySOC : parseFloat(String(p.minBatterySOC));
                return {
                    ...p,
                    minBatterySOC: !isNaN(parsed) ? parsed : fallbackSOC,
                };
            });
            const minVal = Math.min(...copy.minBatterySOCPeriods.map(p => p.minBatterySOC));
            copy.minBatterySOC = isFinite(minVal) ? minVal : fallbackSOC;
        } else if (copy.minBatterySOC !== undefined && copy.minBatterySOC !== null) {
            const parsed = typeof copy.minBatterySOC === 'number' ? copy.minBatterySOC : parseFloat(String(copy.minBatterySOC));
            copy.minBatterySOC = !isNaN(parsed) ? parsed : 20;
        }
        return copy;
    };

    const COVERAGE_ERROR_MESSAGE = "⚠️ Reserve SOC periods must cover all 24 hours without gaps or overlaps.";

    const updateMinBatterySOCPeriods = (newPeriods: MinBatterySOCPeriod[] | undefined) => {
        if (!newPeriods || newPeriods.length === 0 || !validate24HourCoverage(newPeriods)) {
            setError(prev => (prev === COVERAGE_ERROR_MESSAGE ? null : prev));
        }
        setSettings(prev => {
            if (!prev) return prev;
            if (!newPeriods || newPeriods.length === 0) {
                return {
                    ...prev,
                    minBatterySOCPeriods: undefined,
                };
            }
            const validSOCs = newPeriods
                .map(p => typeof p.minBatterySOC === 'number' ? p.minBatterySOC : parseFloat(String(p.minBatterySOC)))
                .filter(v => !isNaN(v));
            const minVal = validSOCs.length > 0 ? Math.min(...validSOCs) : (prev.minBatterySOC ?? 20);
            return {
                ...prev,
                minBatterySOCPeriods: newPeriods,
                minBatterySOC: isFinite(minVal) ? minVal : (prev.minBatterySOC ?? 20),
            };
        });
    };

    const validate24HourCoverage = (periods: MinBatterySOCPeriod[]) => {
        const hasCustomHours = periods.some(p => !p.utilityPeriodName && p.hours && p.hours.length > 0);
        if (!hasCustomHours) {
            return null;
        }
        const counts = new Array(24).fill(0);
        for (const p of periods) {
            if (p.utilityPeriodName) continue;
            for (const hp of p.hours || []) {
                const start = hp.hourStart;
                const end = hp.hourEnd;
                if (start === end) continue;
                for (let h = 0; h < 24; h++) {
                    if (start < end) {
                        if (h >= start && h < end) counts[h]++;
                    } else if (start > end) {
                        if (h >= start || h < end) counts[h]++;
                    }
                }
            }
        }
        const uncovered = counts.some(c => c === 0);
        const overlapping = counts.some(c => c > 1);
        if (uncovered || overlapping) {
            return COVERAGE_ERROR_MESSAGE;
        }
        return null;
    };

    const handleTogglePause = async () => {
        if (!settings) return;
        const newPause = !settings.pause;
        let persistedBase: SettingsType = settings;
        if (originalSettings) {
            try {
                persistedBase = JSON.parse(originalSettings) as SettingsType;
            } catch {
                persistedBase = settings;
            }
        }
        const persistedPayload = normalizeMinBatterySOC({ ...persistedBase, pause: newPause });
        setSettings(prev => prev ? ({ ...prev, pause: newPause }) : null);
        try {
            setIsSaving(true);
            setError(null);
            await updateSettings(persistedPayload, siteID);
            setOriginalSettings(JSON.stringify(persistedPayload));
            setSuccessMessage(newPause ? 'Automation paused' : 'Automation resumed');
            if (onSettingsSaved) {
                await onSettingsSaved();
            }
            setTimeout(() => setSuccessMessage(null), 3000);
        } catch (err) {
            setError(err instanceof Error ? err.message : 'Failed to update pause state');
            setSettings(prev => prev ? ({ ...prev, pause: !newPause }) : null);
        } finally {
            setIsSaving(false);
        }
    };

    const [essCredentials, setEssCredentials] = useState<Record<string, string>>({});
    const [oauthStatus, setOauthStatus] = useState<'idle' | 'popup_open' | 'success'>('idle');
    const [errorScrollTick, setErrorScrollTick] = useState(0);
    const savingRef = useRef(false);
    const deletingRef = useRef(false);
    const restoringHistoryRef = useRef(false);
    const skipNextHistoryGuardRef = useRef(false);
    const lastConfirmedLocationRef = useRef({
        pathname: window.location.pathname,
        search: window.location.search,
        hash: window.location.hash,
    });
    const submitErrorRef = useRef<HTMLDivElement | null>(null);
    const unsavedBarRef = useRef<HTMLDivElement | null>(null);
    const [originalSettings, setOriginalSettings] = useState<string | null>(null);
    const oauthTimerRef = useRef<ReturnType<typeof setInterval> | null>(null);
    const oauthListenerRef = useRef<((event: MessageEvent) => void) | null>(null);

    useEffect(() => {
        return () => {
            if (oauthTimerRef.current) {
                clearInterval(oauthTimerRef.current);
            }
            if (oauthListenerRef.current) {
                window.removeEventListener('message', oauthListenerRef.current);
            }
        };
    }, []);

    // UI State for consolidated views
    const [editUtility, setEditUtility] = useState(false);
    const [editESS, setEditESS] = useState(false);
    const [showAdvanced, setShowAdvanced] = useState(false);
    const [highlightTOU, setHighlightTOU] = useState(false);
    const [highlightEV, setHighlightEV] = useState(false);
    const [highlightESS, setHighlightESS] = useState(false);
    const [highlightUtility, setHighlightUtility] = useState(false);
    const [deepLinkHandled, setDeepLinkHandled] = useState(false);

    if (!loading && settings && !deepLinkHandled) {
        const searchParams = new URLSearchParams(window.location.search);
        const touParam = searchParams.get('tou');
        const hasTOU = (searchParams.has('tou') && touParam !== '0' && touParam !== 'false') || window.location.hash === '#tou';
        const evParam = searchParams.get('ev');
        const hasEV = (searchParams.has('ev') && evParam !== '0' && evParam !== 'false') || window.location.hash === '#ev';
        const essParam = searchParams.get('ess');
        const hasESS = (searchParams.has('ess') && essParam !== '0' && essParam !== 'false') || window.location.hash === '#ess';
        const tariffParam = searchParams.get('tariff');
        const hasTariff = (searchParams.has('tariff') && tariffParam !== '0' && tariffParam !== 'false') || window.location.hash === '#tariff';
        if (hasTOU || hasEV || hasESS || hasTariff) {
            setDeepLinkHandled(true);
            setForceFullSettings(true);
            setIsInWizard(false);
            if (hasTOU) {
                setEditESS(true);
                setHighlightTOU(true);
            }
            if (hasEV) {
                setHighlightEV(true);
            }
            if (hasESS) {
                setEditESS(true);
                setHighlightESS(true);
            }
            if (hasTariff) {
                setEditUtility(true);
                setHighlightUtility(true);
            }
        }
    }

    useEffect(() => {
        if (!highlightTOU || !editESS || loading) return;
        const target = document.querySelector('[data-testid="tou-management-section"]') || document.querySelector('[data-testid="ess-section"]');
        if (target && typeof target.scrollIntoView === 'function') {
            target.scrollIntoView({ behavior: 'smooth', block: 'center' });
        }
    }, [highlightTOU, editESS, loading]);

    useEffect(() => {
        if (!highlightESS || highlightTOU || !editESS || loading) return;
        const target = document.querySelector('[data-testid="ess-section"]');
        if (target && typeof target.scrollIntoView === 'function') {
            target.scrollIntoView({ behavior: 'smooth', block: 'center' });
        }
    }, [highlightESS, highlightTOU, editESS, loading]);

    useEffect(() => {
        if (!highlightEV || highlightTOU || highlightESS || loading) return;
        const target = document.querySelector('[data-testid="ev-charging-section"]');
        if (target && typeof target.scrollIntoView === 'function') {
            target.scrollIntoView({ behavior: 'smooth', block: 'center' });
        }
    }, [highlightEV, highlightTOU, highlightESS, loading]);

    useEffect(() => {
        if (!highlightUtility || highlightTOU || highlightESS || highlightEV || !editUtility || loading) return;
        const target = document.querySelector('[data-testid="utility-section"]');
        if (target && typeof target.scrollIntoView === 'function') {
            target.scrollIntoView({ behavior: 'smooth', block: 'center' });
        }
    }, [highlightUtility, highlightTOU, highlightESS, highlightEV, editUtility, loading]);

    const [isDeleteDialogOpen, setIsDeleteDialogOpen] = useState(false);
    const [deleteAccountChecked, setDeleteAccountChecked] = useState(false);
    const [isDeleting, setIsDeleting] = useState(false);
    const [deleteError, setDeleteError] = useState<string | null>(null);

    const isLastSite = sites.length <= 1;

    const handleConfirmDelete = async () => {
        if (!siteID) return;
        deletingRef.current = true;
        setIsDeleting(true);
        setDeleteError(null);
        try {
            await deleteSite(siteID);

            if (deleteAccountChecked && isLastSite) {
                await deleteUser();
                window.location.href = '/';
                return;
            }

            const remainingSites = sites.filter(s => s.id !== siteID);
            if (remainingSites.length === 0) {
                window.location.href = '/welcome';
            } else {
                window.location.href = '/dashboard';
            }
        } catch (err: unknown) {
            deletingRef.current = false;
            console.error("Deletion failed", err);
            setDeleteError((err instanceof Error && err.message) || "An error occurred during deletion");
            setIsDeleting(false);
        }
    };

    const [prevSiteIDForReset, setPrevSiteIDForReset] = useState(siteID);
    if (siteID !== prevSiteIDForReset) {
        setPrevSiteIDForReset(siteID);
        if (siteID) {
            setCreatedToken(null);
            setCopiedToken(false);
            setCopiedSummaryUrl(false);
            setAppError(null);
            setNewAppName('');
            setIsConnectAIDialogOpen(false);
            setIsManualAppsOpen(false);
            setSavedCredentialsProviders({});
            setReconnectRequiredProviders({});
            setEssStageToken(null);
            setStageMessage(null);
            setResendCooldownSeconds(0);
        }
    }

    useEffect(() => {
        if (!siteID) return;
        let active = true;

        const loadLists = async () => {
            try {
                setLoadingLists(true);
                setCurrentStage(0);
                const [utilitiesData, essProvidersData] = await Promise.all([
                    fetchUtilities(siteID),
                    fetchESSList(siteID)
                ]);
                if (active) {
                    setUtilities(utilitiesData);
                    setEssProviders(essProvidersData);
                    setError(null);
                }
            } catch (err) {
                if (active) {
                    setError(err instanceof Error ? err.message : 'Failed to load options');
                }
            } finally {
                if (active) {
                    setLoadingLists(false);
                }
            }
        };

        loadLists();

        return () => {
            active = false;
        };
    }, [siteID]);

    useEffect(() => {
        if (!siteID || !isAppsFeatureEnabled) {
            return;
        }
        let active = true;

        fetchApps(siteID)
            .then(data => {
                if (active) setApps(data || []);
            })
            .catch(() => {
                if (active) setApps([]);
            });

        return () => {
            active = false;
        };
    }, [siteID, isAppsFeatureEnabled]);

    const handleCreateAppWithName = async (name: string): Promise<{ token: string; app: UserApp }> => {
        if (!siteID) {
            throw new Error('No site selected');
        }
        const trimmed = name.trim();
        if (!trimmed) {
            throw new Error('App name is required');
        }
        const res = await createApp(siteID, trimmed);
        setApps(prev => [...prev, res.app]);
        return res;
    };

    const handleCreateApp = async () => {
        if (!siteID || !newAppName.trim()) return;
        setIsCreatingApp(true);
        setAppError(null);
        setCreatedToken(null);
        try {
            const res = await handleCreateAppWithName(newAppName);
            setCreatedToken(res.token);
            setNewAppName('');
            setCopiedToken(false);
            setCopiedSummaryUrl(false);
        } catch (err) {
            setAppError(err instanceof Error ? err.message : 'Failed to create API key');
        } finally {
            setIsCreatingApp(false);
        }
    };

    const handleRevokeApp = async (id: string) => {
        if (!siteID) return;
        setAppError(null);
        try {
            await revokeApp(siteID, id);
            setApps(prev => prev.filter(a => a.id !== id));
        } catch (err) {
            setAppError(err instanceof Error ? err.message : 'Failed to revoke app');
        }
    };

    const handleCopyText = async (text: string, setCopied: (val: boolean) => void) => {
        if (!navigator.clipboard?.writeText) return;
        try {
            await navigator.clipboard.writeText(text);
            setCopied(true);
            setTimeout(() => setCopied(false), 2000);
        } catch {
            setCopied(false);
        }
    };

    const hasEssCredentialsDraft = Object.values(essCredentials).some(
        val => val !== undefined && val !== null && val !== ''
    );
    const hasSavedCredentialsDraft = Object.values(savedCredentialsProviders).some(Boolean);

    const hasSettingsDiff = Boolean(
        settings &&
        originalSettings &&
        (() => {
            try {
                return !areSettingsEqual(settings, JSON.parse(originalSettings));
            } catch {
                return JSON.stringify(settings) !== originalSettings;
            }
        })()
    );

    const isDirty = Boolean(
        settings &&
        originalSettings &&
        (hasSettingsDiff || isESSDirty || hasEssCredentialsDraft || hasSavedCredentialsDraft)
    );

    const [syncedParent, setSyncedParent] = useState<{
        parentSettings: SettingsType | null;
        siteID?: string;
        initialized: boolean;
    }>({ parentSettings: null, siteID: undefined, initialized: false });

    if (parentSettings && (syncedParent.parentSettings !== parentSettings || syncedParent.siteID !== siteID)) {
        const isFirstLoadOrSiteSwitch = !syncedParent.initialized || syncedParent.siteID !== siteID;
        const wasPreviouslyInitialized = syncedParent.initialized;
        setSyncedParent({ parentSettings, siteID, initialized: true });

        const initial = normalizeMinBatterySOC({
            ...parentSettings,
            gridChargeBatteries: parentSettings.gridChargeBatteries ?? true,
            gridExportSolar: parentSettings.gridExportSolar ?? false,
            gridExportBatteries: parentSettings.gridExportBatteries ?? false
        });

        if (isFirstLoadOrSiteSwitch) {
            setSettings(initial);
            setMinArbitrageInput(initial.minArbitrageDifferenceDollarsPerKWH ? String(initial.minArbitrageDifferenceDollarsPerKWH) : '');
            setMinBatteryExportInput(initial.minBatteryExportDifferenceDollarsPerKWH ? String(initial.minBatteryExportDifferenceDollarsPerKWH) : '');
            setLocalEssAuthStatus(parentSettings.essAuthStatus);
            setOriginalSettings(JSON.stringify(initial));
            if (wasPreviouslyInitialized) {
                setEssCredentials({});
                setEssStageToken(null);
                setOauthStatus('idle');
                setIsESSDirty(false);
                setIsUtilityDirty(false);
                setEditUtility(false);
                setEditBattery(false);
                setBatteryError(null);
                setError(null);
                setIsInWizard(null);
            }
            setEditESS(Boolean(parentSettings.ess && !parentSettings.hasCredentials?.[parentSettings.ess]));
        } else if (!isInWizard && (isDirty || isUtilityDirty)) {
            if (originalSettings) {
                try {
                    const orig = JSON.parse(originalSettings) as SettingsType;
                    const mergedOrig = normalizeMinBatterySOC({
                        ...orig,
                        notifications: parentSettings.notifications,
                        essAuthStatus: parentSettings.essAuthStatus,
                        features: parentSettings.features,
                        pause: parentSettings.pause ?? orig.pause,
                    });
                    setOriginalSettings(JSON.stringify(mergedOrig));
                } catch {
                    // Keep existing originalSettings on parse error
                }
            }
            setSettings(prev => prev ? ({
                ...prev,
                notifications: parentSettings.notifications,
                essAuthStatus: parentSettings.essAuthStatus,
                features: parentSettings.features,
                pause: parentSettings.pause ?? prev.pause,
            }) : initial);
            setLocalEssAuthStatus(parentSettings.essAuthStatus);
        } else {
            setSettings(initial);
            setMinArbitrageInput(initial.minArbitrageDifferenceDollarsPerKWH ? String(initial.minArbitrageDifferenceDollarsPerKWH) : '');
            setMinBatteryExportInput(initial.minBatteryExportDifferenceDollarsPerKWH ? String(initial.minBatteryExportDifferenceDollarsPerKWH) : '');
            setLocalEssAuthStatus(parentSettings.essAuthStatus);
            setOriginalSettings(JSON.stringify(initial));
            if (parentSettings.ess && !parentSettings.hasCredentials?.[parentSettings.ess]) {
                setEditESS(true);
            }
        }
    }

    useEffect(() => {
        if (!beforeLeaveRef) return;
        if (!isDirty || isInWizard) {
            beforeLeaveRef.current = null;
            return;
        }
        beforeLeaveRef.current = () => {
            if (savingRef.current || deletingRef.current || restoringHistoryRef.current) {
                return true;
            }
            const confirmed = window.confirm('You have unsaved changes. Are you sure you want to leave?');
            if (confirmed) {
                skipNextHistoryGuardRef.current = true;
                queueMicrotask(() => {
                    skipNextHistoryGuardRef.current = false;
                });
            }
            return confirmed;
        };
        return () => {
            beforeLeaveRef.current = null;
        };
    }, [beforeLeaveRef, isDirty, isInWizard]);

    useEffect(() => {
        const handleBeforeUnload = (e: BeforeUnloadEvent) => {
            if (isDirty && !savingRef.current && !deletingRef.current) {
                e.preventDefault();
                e.returnValue = '';
            }
        };
        window.addEventListener('beforeunload', handleBeforeUnload);

        lastConfirmedLocationRef.current = {
            pathname: window.location.pathname,
            search: window.location.search,
            hash: window.location.hash,
        };

        if (!isDirty || isInWizard) {
            return () => window.removeEventListener('beforeunload', handleBeforeUnload);
        }

        const confirmLeave = (targetUrl?: string | URL | null) => {
            if (savingRef.current || deletingRef.current || restoringHistoryRef.current) return true;
            if (skipNextHistoryGuardRef.current) {
                skipNextHistoryGuardRef.current = false;
                return true;
            }
            if (targetUrl != null) {
                try {
                    const url = new URL(targetUrl.toString(), window.location.origin);
                    const currentViewSite = new URLSearchParams(window.location.search).get('viewSite') ?? '';
                    const nextViewSite = url.searchParams.get('viewSite') ?? '';
                    if (
                        url.origin === window.location.origin &&
                        url.pathname === window.location.pathname &&
                        nextViewSite === currentViewSite
                    ) {
                        return true;
                    }
                } catch {
                    // Proceed to confirm if URL parsing fails
                }
            }
            return window.confirm('You have unsaved changes. Are you sure you want to leave?');
        };

        const originalPushState = window.history.pushState;
        const originalReplaceState = window.history.replaceState;

        window.history.pushState = function (...args: Parameters<History['pushState']>) {
            if (!confirmLeave(args[2])) {
                return;
            }
            const result = originalPushState.apply(this, args);
            lastConfirmedLocationRef.current = {
                pathname: window.location.pathname,
                search: window.location.search,
                hash: window.location.hash,
            };
            return result;
        };

        window.history.replaceState = function (...args: Parameters<History['replaceState']>) {
            if (!confirmLeave(args[2])) {
                return;
            }
            const result = originalReplaceState.apply(this, args);
            lastConfirmedLocationRef.current = {
                pathname: window.location.pathname,
                search: window.location.search,
                hash: window.location.hash,
            };
            return result;
        };

        const handlePopState = (e: PopStateEvent) => {
            if (savingRef.current || deletingRef.current || restoringHistoryRef.current) {
                lastConfirmedLocationRef.current = {
                    pathname: window.location.pathname,
                    search: window.location.search,
                    hash: window.location.hash,
                };
                return;
            }

            const last = lastConfirmedLocationRef.current;
            const currentPathname = window.location.pathname;
            const currentSearch = window.location.search;
            const currentHash = window.location.hash;
            const lastViewSite = new URLSearchParams(last.search).get('viewSite') ?? '';
            const currentViewSite = new URLSearchParams(currentSearch).get('viewSite') ?? '';

            const isInPageQueryOrHashChange =
                currentPathname === last.pathname &&
                currentViewSite === lastViewSite &&
                (currentSearch !== last.search || currentHash !== last.hash);

            if (isInPageQueryOrHashChange) {
                lastConfirmedLocationRef.current = {
                    pathname: currentPathname,
                    search: currentSearch,
                    hash: currentHash,
                };
                return;
            }

            const confirmed = window.confirm('You have unsaved changes. Are you sure you want to leave?');
            if (confirmed) {
                lastConfirmedLocationRef.current = {
                    pathname: currentPathname,
                    search: currentSearch,
                    hash: currentHash,
                };
                return;
            }

            e.stopImmediatePropagation();
            const restoreUrl = `${last.pathname}${last.search}${last.hash}`;
            restoringHistoryRef.current = true;
            try {
                originalPushState.call(window.history, null, '', restoreUrl);
            } finally {
                restoringHistoryRef.current = false;
            }
        };

        window.addEventListener('popstate', handlePopState, true);

        return () => {
            window.removeEventListener('beforeunload', handleBeforeUnload);
            window.removeEventListener('popstate', handlePopState, true);
            window.history.pushState = originalPushState;
            window.history.replaceState = originalReplaceState;
        };
    }, [isDirty, isInWizard]);

    useEffect(() => {
        if (!error || errorScrollTick === 0) return;
        const errorEl =
            submitErrorRef.current ??
            document.querySelector('.submit-section .error-message') ??
            document.querySelector('.error-message');
        if (errorEl && typeof errorEl.scrollIntoView === 'function') {
            errorEl.scrollIntoView({ behavior: 'smooth', block: 'center' });
        }
    }, [error, errorScrollTick]);

    const showUnsavedBar = Boolean(isDirty && !isInWizard && !showGridSettingsModal);

    useEffect(() => {
        const rootEl = document.documentElement;
        if (!showUnsavedBar || !unsavedBarRef.current) {
            rootEl.style.removeProperty('--unsaved-bar-offset');
            return;
        }
        const barEl = unsavedBarRef.current;
        const updateOffset = () => {
            const height = Math.ceil(barEl.getBoundingClientRect().height);
            if (height > 0) {
                rootEl.style.setProperty('--unsaved-bar-offset', `${height}px`);
            }
        };
        updateOffset();
        let observer: ResizeObserver | null = null;
        if (typeof ResizeObserver !== 'undefined') {
            observer = new ResizeObserver(updateOffset);
            observer.observe(barEl);
        }
        return () => {
            observer?.disconnect();
            rootEl.style.removeProperty('--unsaved-bar-offset');
        };
    }, [showUnsavedBar, error]);

    const handleDiscard = () => {
        if (oauthTimerRef.current) {
            clearInterval(oauthTimerRef.current);
            oauthTimerRef.current = null;
        }
        if (oauthListenerRef.current) {
            window.removeEventListener('message', oauthListenerRef.current);
            oauthListenerRef.current = null;
        }
        if (originalSettings) {
            const restored: SettingsType = JSON.parse(originalSettings);
            setSettings(restored);
            setMinArbitrageInput(restored.minArbitrageDifferenceDollarsPerKWH ? String(restored.minArbitrageDifferenceDollarsPerKWH) : '');
            setMinBatteryExportInput(restored.minBatteryExportDifferenceDollarsPerKWH ? String(restored.minBatteryExportDifferenceDollarsPerKWH) : '');
            setEssCredentials({});
            setOauthStatus('idle');
            setCurrentStage(0);
            setIsUtilityDirty(false);
            setIsESSDirty(false);
            setEditESS(Boolean(restored.ess && !restored.hasCredentials?.[restored.ess]));
            setEditBattery(false);
            setEditUtility(false);
            setBatteryError(null);
            setSavedCredentialsProviders({});
            setReconnectRequiredProviders({});
            setEssStageToken(null);
            setStageMessage(null);
            setResendCooldownSeconds(0);
            setError(null);
        }
    };

    const handleStage0FieldChange = () => {
        setCurrentStage(0);
        setEssStageToken(null);
        setStageMessage(null);
        setResendCooldownSeconds(0);
        clearOneTimeCredentials();
        if (settings?.ess) {
            setSavedCredentialsProviders(prev => {
                if (!prev[settings.ess]) return prev;
                const next = { ...prev };
                delete next[settings.ess];
                return next;
            });
        }
    };

    const handleESSContinue = async (e?: React.FormEvent | React.MouseEvent) => {
        if (e) {
            e.preventDefault();
            e.stopPropagation();
        }
        if (!settings || !settings.ess) return;
        setIsStaging(true);
        setError(null);
        setStageMessage(null);
        let attemptedStage = false;
        try {
            const provider = essProviders.find(p => p.id === settings.ess);
            if (!provider) throw new Error('Selected ESS provider not found');

            const payload: Record<string, string> = {};
            const stageFields = (provider.credentials || []).filter(cred => (cred.stage ?? 0) <= currentStage);
            for (const cred of stageFields) {
                const val = essCredentials[cred.field] || (cred.default !== undefined ? String(cred.default) : "");
                if (cred.required && !val) {
                    throw new Error(`The ${cred.name} field is required.`);
                }
                payload[cred.field] = val;
            }

            attemptedStage = true;
            const stageRes = essStageToken
                ? await submitESSStage(settings.ess, payload, siteID, essStageToken)
                : await submitESSStage(settings.ess, payload, siteID);
            setEssStageToken(stageRes?.stageToken ?? null);
            setCurrentStage(prev => prev + 1);
            setStageMessage('Verification code sent. Please check your email and enter it below.');
        } catch (err) {
            const errMsg = err instanceof Error ? err.message : 'Failed to advance stage';
            if (attemptedStage && isESSAuthFailureError(errMsg)) {
                recordInteractiveESSAuthResult(false);
            }
            setError(formatESSRateLimitError(errMsg));
        } finally {
            setIsStaging(false);
        }
    };

    const handleESSResendStage = async (e?: React.FormEvent | React.MouseEvent) => {
        if (e) {
            e.preventDefault();
            e.stopPropagation();
        }
        if (!settings || !settings.ess) return;
        setIsStaging(true);
        setError(null);
        setStageMessage(null);
        let attemptedStage = false;
        try {
            const provider = essProviders.find(p => p.id === settings.ess);
            if (!provider) throw new Error('Selected ESS provider not found');

            const payload: Record<string, string> = {};
            const stage0Fields = (provider.credentials || []).filter(cred => (cred.stage ?? 0) === 0);
            for (const cred of stage0Fields) {
                const val = essCredentials[cred.field] || (cred.default !== undefined ? String(cred.default) : "");
                if (cred.required && !val) {
                    throw new Error(`The ${cred.name} field is required.`);
                }
                payload[cred.field] = val;
            }

            attemptedStage = true;
            const stageRes = await submitESSStage(settings.ess, payload, siteID);
            setEssStageToken(stageRes?.stageToken ?? null);
            clearOneTimeCredentials();
            setResendCooldownSeconds(30);
            setStageMessage('A new verification code has been sent. Please check your email.');
        } catch (err) {
            const errMsg = err instanceof Error ? err.message : 'Failed to resend code';
            if (attemptedStage && isESSAuthFailureError(errMsg)) {
                recordInteractiveESSAuthResult(false);
            }
            setError(formatESSRateLimitError(errMsg));
        } finally {
            setIsStaging(false);
        }
    };

    const clearOneTimeCredentials = () => {
        const provider = essProviders.find(p => p.id.toLowerCase() === settings?.ess?.toLowerCase());
        const oneTimeFields = new Set<string>(['authCode']);
        if (provider) {
            const fields = (provider.credentials || [])
                .filter(c => c.oneTime)
                .map(c => c.field);
            fields.forEach(f => oneTimeFields.add(f));
            if (provider.oAuthKey && provider.oAuthKey.oneTime) {
                oneTimeFields.add(provider.oAuthKey.field);
            }
        }

        setEssCredentials(prev => {
            const next = { ...prev };
            oneTimeFields.forEach(field => {
                delete next[field];
            });
            return next;
        });
    };

    const buildESSCredentialsPayload = (
        essProvider: ESSProviderInfo | undefined,
        hasSavedCredentials: boolean,
    ): CredentialsPayload | undefined => {
        if (!essProvider || (!isESSDirty && Object.keys(essCredentials).length === 0)) {
            return undefined;
        }
        const credentialsPayload: CredentialsPayload = { [essProvider.id]: {} };
        const processCred = (cred: ESSCredentialField) => {
            let val: string | number | boolean | undefined = essCredentials[cred.field];
            if (val === undefined || val === null || val === "") {
                val = cred.default;
            }

            if (cred.required && (val === undefined || val === null || val === "")) {
                if ((cred.oneTime || cred.field === 'authCode') && hasSavedCredentials) {
                    return;
                }
                // TODO: we should probably have the backend define better errors
                setEditESS(true);
                if (cred.field === 'authCode') {
                    throw new Error('Login to connect your energy system.');
                }
                throw new Error(`The ${cred.name} field is required.`);
            }
            if (val !== undefined && val !== null && val !== "") {
                credentialsPayload[essProvider.id][cred.field] = val;
            }
        };

        for (const cred of (essProvider.credentials || [])) {
            processCred(cred);
        }
        if (essProvider.oAuthKey) {
            processCred(essProvider.oAuthKey);
        }
        return credentialsPayload;
    };

    const handleSubmit = async (e: React.FormEvent) => {
        e.preventDefault();
        if (!settings || savingRef.current) return;

        if (editESS && maxStage > currentStage) {
            handleESSContinue(e);
            return;
        }

        const isESSAlreadyConfigured = settings ? (!!settings.ess && settings.ess !== "" && !!settings.hasCredentials?.[settings.ess]) : false;

        if (settings.minBatterySOCPeriods && settings.minBatterySOCPeriods.length > 0) {
            const coverageError = validate24HourCoverage(settings.minBatterySOCPeriods);
            if (coverageError) {
                setEditBattery(true);
                if (settings.minBatterySOCPeriods.some(p => !p.utilityPeriodName)) {
                    setScheduleMode('custom');
                }
                setError(coverageError);
                setErrorScrollTick(prev => prev + 1);
                return;
            }
        }

        let attemptedESSAuth = false;
        let submittedESS = '';
        try {
            savingRef.current = true;
            setIsSaving(true);
            setError(null);
            setSuccessMessage(null);

            // Merge default values for visible utility rate options
            const utilityProvider = utilities.find(u => u.id === settings.utilityProvider);
            const utilityRate = (utilityProvider?.rates || []).find(r => r.id === settings.utilityRate);
            const finalSettings = normalizeMinBatterySOC({ ...settings });
            if (utilityRate) {
                finalSettings.utilityRateOptions = applyVisibleUtilityOptionDefaults(
                    utilityRate.options || [],
                    finalSettings.utilityRateOptions
                );
            }

            const essProvider = essProviders.find(p => p.id === settings.ess);
            const hasSavedCredentials = Boolean(
                essProvider && (
                    savedCredentialsProviders[essProvider.id] ||
                    (settings.hasCredentials?.[essProvider.id] && !reconnectRequiredProviders[essProvider.id])
                )
            );
            const credentialsPayload = buildESSCredentialsPayload(essProvider, hasSavedCredentials);

            submittedESS = finalSettings.ess || '';
            const didSubmitESSCredentials = Boolean((credentialsPayload || essStageToken) && submittedESS);
            attemptedESSAuth = didSubmitESSCredentials;
            if (essStageToken) {
                await updateSettings(finalSettings, siteID, credentialsPayload, essStageToken);
            } else {
                await updateSettings(finalSettings, siteID, credentialsPayload);
            }
            if (attemptedESSAuth) {
                recordInteractiveESSAuthResult(true);
            }
            setSuccessMessage('Settings saved successfully');

            const updatedSettings = didSubmitESSCredentials && finalSettings.ess ? {
                ...finalSettings,
                hasCredentials: {
                    ...finalSettings.hasCredentials,
                    [finalSettings.ess]: true
                },
                ...(finalSettings.essAuthStatus ? {
                    essAuthStatus: {
                        ...finalSettings.essAuthStatus,
                        consecutiveFailures: 0,
                        consecutiveSetFailures: 0,
                        consecutiveUserFailures: 0,
                    }
                } : {})
            } : finalSettings;

            const isESSNowConfigured = updatedSettings ? (!!updatedSettings.ess && updatedSettings.ess !== "" && !!updatedSettings.hasCredentials?.[updatedSettings.ess]) : false;

            const isGridModalSetup = ['tesla', 'franklin', 'enphase'].includes(finalSettings.ess) && !finalSettings.customGridSettings && !isESSAlreadyConfigured && isESSNowConfigured;
            setSettings(updatedSettings);
            setOriginalSettings(JSON.stringify(updatedSettings));
            if (didSubmitESSCredentials && settings.ess) {
                setEditESS(false);
                setEssCredentials({});
                setOauthStatus('idle');
            }
            setEssStageToken(null);
            setSavedCredentialsProviders({});
            setReconnectRequiredProviders({});
            setStageMessage(null);
            setIsUtilityDirty(false);
            setIsESSDirty(false);

            if (onSettingsSaved) {
                await onSettingsSaved();
            }

            if (isGridModalSetup) {
                setGridSettingsDirty(false);
                setShowGridSettingsModal(true);
            } else {
                if (!isESSAlreadyConfigured && isESSNowConfigured && !updatedSettings.pause) {
                    if (onShowTutorial) {
                        onShowTutorial();
                    }
                }
            }

            setTimeout(() => setSuccessMessage(null), 3000);
        } catch (err) {
            const errMsg = err instanceof Error ? err.message : 'Failed to save settings';
            const credentialsSaved = Boolean((err as { credentialsSaved?: boolean })?.credentialsSaved);
            const isAuthErr = attemptedESSAuth && (credentialsSaved || isESSAuthFailureError(errMsg));
            if (isAuthErr) {
                recordInteractiveESSAuthResult(false);
            }
            if (attemptedESSAuth && credentialsSaved && submittedESS) {
                setSavedCredentialsProviders(prev => ({ ...prev, [submittedESS]: true }));
                setEssStageToken(null);
            } else if (/verification session expired|invalid ess verification token/i.test(errMsg)) {
                setEssStageToken(null);
                setCurrentStage(0);
            } else if (
                attemptedESSAuth &&
                submittedESS &&
                /authorization code is invalid|code is invalid|invalid_grant|unauthorized/i.test(errMsg)
            ) {
                setReconnectRequiredProviders(prev => ({ ...prev, [submittedESS]: true }));
                setSavedCredentialsProviders(prev => {
                    if (!prev[submittedESS]) return prev;
                    const next = { ...prev };
                    delete next[submittedESS];
                    return next;
                });
            }
            if (errMsg.toLowerCase().includes("authorization code is invalid") || errMsg.toLowerCase().includes("code is invalid")) {
                setError("The authorization code expired. Please click 'Login to link account' again and save immediately.");
                setEditESS(true);
            } else {
                setError(formatESSRateLimitError(errMsg));
                if (attemptedESSAuth || /credential|energy system|ess|oauth/i.test(errMsg)) {
                    setEditESS(true);
                } else if (/reserve|minbatterysoc|battery soc/i.test(errMsg)) {
                    setEditBattery(true);
                } else if (/utility|tariff|rate plan/i.test(errMsg)) {
                    setEditUtility(true);
                } else if (/arbitrage|battery export|solar trend|bell curve|net metering|optimization profile|home load/i.test(errMsg)) {
                    setShowAdvanced(true);
                }
            }
            setErrorScrollTick(prev => prev + 1);
            if (attemptedESSAuth) {
                setStageMessage(null);
            }
            if (isAuthErr) {
                setOauthStatus('idle');
                clearOneTimeCredentials();
            }
        } finally {
            savingRef.current = false;
            setIsSaving(false);
        }
    };

    const handleChange = <K extends keyof SettingsType>(field: K, value: SettingsType[K]) => {
        if (field === 'ess') {
            setEssStageToken(null);
            setStageMessage(null);
            setResendCooldownSeconds(0);
            setSavedCredentialsProviders({});
            setReconnectRequiredProviders({});
        }
        setSettings(prev => prev ? ({ ...prev, [field]: value }) : null);
    };

    const scrollToSection = (testId: string) => {
        const element = document.querySelector(`[data-testid="${testId}"]`);
        if (element) {
            element.scrollIntoView({ behavior: 'smooth', block: 'start' });
        }
    };

    const handleWizardSave = async (e: React.FormEvent, step: number) => {
        e.preventDefault();
        if (!settings || savingRef.current) return;

        if (step === 3 && maxStage > currentStage) {
            handleESSContinue(e);
            return;
        }

        if (step < 3) {
            if (step === 2) {
                const utilityProvider = utilities.find(u => u.id === settings.utilityProvider);
                const utilityRate = (utilityProvider?.rates || []).find(r => r.id === settings.utilityRate);
                if (utilityRate) {
                    const finalOpts = applyVisibleUtilityOptionDefaults(
                        utilityRate.options || [],
                        settings.utilityRateOptions
                    );
                    setSettings(prev => prev ? ({ ...prev, utilityRateOptions: finalOpts }) : null);
                }
            }
            setWizardStep(prev => prev + 1);
            return;
        }

        const isESSAlreadyConfigured = settings ? (!!settings.ess && settings.ess !== "" && !!settings.hasCredentials?.[settings.ess]) : false;

        let success = false;
        let attemptedESSAuth = false;
        let submittedESS = '';
        try {
            savingRef.current = true;
            setIsSaving(true);
            setError(null);
            setSuccessMessage(null);

            const finalSettings = normalizeMinBatterySOC({ ...settings });

            const essProvider = essProviders.find(p => p.id === settings.ess);
            const hasSavedCredentials = Boolean(
                essProvider && (
                    savedCredentialsProviders[essProvider.id] ||
                    (settings.hasCredentials?.[essProvider.id] && !reconnectRequiredProviders[essProvider.id])
                )
            );
            const credentialsPayload = buildESSCredentialsPayload(essProvider, hasSavedCredentials);

            submittedESS = finalSettings.ess || '';
            const didSubmitESSCredentials = Boolean((credentialsPayload || essStageToken) && submittedESS);
            attemptedESSAuth = didSubmitESSCredentials;
            if (essStageToken) {
                await updateSettings(finalSettings, siteID, credentialsPayload, essStageToken);
            } else {
                await updateSettings(finalSettings, siteID, credentialsPayload);
            }
            if (attemptedESSAuth) {
                recordInteractiveESSAuthResult(true);
            }
            setSuccessMessage('Setup complete!');

            if (onSettingsSaved) {
                await onSettingsSaved();
            }

            const isESSNowConfigured = !!finalSettings.ess && finalSettings.ess !== "" && (!!finalSettings.hasCredentials?.[finalSettings.ess] || didSubmitESSCredentials);

            if (didSubmitESSCredentials && finalSettings.ess) {
                setEditESS(false);
                setEssCredentials({});
                setOauthStatus('idle');
            }
            setEssStageToken(null);
            setSavedCredentialsProviders({});
            setReconnectRequiredProviders({});
            setStageMessage(null);
            setIsUtilityDirty(false);
            setIsESSDirty(false);
            setOriginalSettings(JSON.stringify(finalSettings));
            if (['tesla', 'franklin', 'enphase'].includes(finalSettings.ess)) {
                savingRef.current = false;
                setIsSaving(false);
                setGridSettingsDirty(false);
                setShowGridSettingsModal(true);
            } else {
                if (!isESSAlreadyConfigured && isESSNowConfigured && !finalSettings.pause) {
                    if (onShowTutorial) {
                        onShowTutorial();
                    }
                }
                navigate('/dashboard');
            }
            success = true;
        } catch (err) {
            const errMsg = err instanceof Error ? err.message : 'Failed to save settings';
            const credentialsSaved = Boolean((err as { credentialsSaved?: boolean })?.credentialsSaved);
            const isAuthErr = attemptedESSAuth && (credentialsSaved || isESSAuthFailureError(errMsg));
            if (isAuthErr) {
                recordInteractiveESSAuthResult(false);
            }
            if (attemptedESSAuth && credentialsSaved && submittedESS) {
                setSavedCredentialsProviders(prev => ({ ...prev, [submittedESS]: true }));
                setEssStageToken(null);
            } else if (/verification session expired|invalid ess verification token/i.test(errMsg)) {
                setEssStageToken(null);
                setCurrentStage(0);
            } else if (
                attemptedESSAuth &&
                submittedESS &&
                /authorization code is invalid|code is invalid|invalid_grant|unauthorized/i.test(errMsg)
            ) {
                setReconnectRequiredProviders(prev => ({ ...prev, [submittedESS]: true }));
                setSavedCredentialsProviders(prev => {
                    if (!prev[submittedESS]) return prev;
                    const next = { ...prev };
                    delete next[submittedESS];
                    return next;
                });
            }
            if (errMsg.toLowerCase().includes("authorization code is invalid") || errMsg.toLowerCase().includes("code is invalid")) {
                setError("The authorization code expired. Please click 'Login to link account' again and save immediately.");
                setEditESS(true);
            } else {
                setError(formatESSRateLimitError(errMsg));
            }
            if (attemptedESSAuth) {
                setStageMessage(null);
            }
            if (isAuthErr) {
                setOauthStatus('idle');
                clearOneTimeCredentials();
            }
        } finally {
            if (!success) {
                savingRef.current = false;
                setIsSaving(false);
            }
        }
    };

    const handleConfirmGridSettings = async () => {
        if (!settings) return;
        if (!gridSettingsDirty) {
            setShowGridSettingsModal(false);
            if (onShowTutorial && !settings.pause) {
                onShowTutorial();
            }
            if (isInWizard) {
                savingRef.current = true;
                navigate('/dashboard');
            }
            return;
        }

        let success = false;
        try {
            savingRef.current = true;
            setIsSaving(true);
            const nextSettings = { ...settings, customGridSettings: true };
            await updateSettings(nextSettings, siteID);
            setSettings(nextSettings);
            setOriginalSettings(JSON.stringify(nextSettings));
            setShowGridSettingsModal(false);
            if (onSettingsSaved) {
                await onSettingsSaved();
            }
            if (onShowTutorial && !settings.pause) {
                onShowTutorial();
            }
            success = true;
            if (isInWizard) {
                navigate('/dashboard');
            } else {
                savingRef.current = false;
            }
        } catch (err) {
            const errMsg = err instanceof Error ? err.message : 'Failed to save grid settings';
            setError(errMsg);
        } finally {
            if (!success) {
                savingRef.current = false;
            }
            setIsSaving(false);
        }
    };

    const handleOAuthLogin = (url: string, fieldName: string) => {
        const width = 500;
        const height = 600;
        const left = window.screenX + (window.outerWidth - width) / 2;
        const top = window.screenY + (window.outerHeight - height) / 2;

        const oauthUrl = new URL(url);
        // add the siteID as the state parameter
        if (siteID) {
            oauthUrl.searchParams.set('state', siteID);
        }

        const popup = window.open(
            oauthUrl.toString(),
            'OAuthLogin',
            `width=${width},height=${height},left=${left},top=${top},status=yes,scrollbars=yes`
        );

        if (!popup) {
            setError('Please allow popups for this site to log in.');
            return;
        }

        // Clear any existing listener/timer before starting a new one
        if (oauthTimerRef.current) {
            clearInterval(oauthTimerRef.current);
            oauthTimerRef.current = null;
        }
        if (oauthListenerRef.current) {
            window.removeEventListener('message', oauthListenerRef.current);
            oauthListenerRef.current = null;
        }

        const targetESS = settings?.ess;
        setOauthStatus('popup_open');
        setError(null);

        const cleanupOAuth = () => {
            window.removeEventListener('message', listener);
            oauthListenerRef.current = null;
            if (oauthTimerRef.current) {
                clearInterval(oauthTimerRef.current);
                oauthTimerRef.current = null;
            }
        };

        const listener = (event: MessageEvent) => {
            if (event.origin !== window.location.origin) return;

            if (event.data && event.data.type === 'OAUTH_CODE') {
                if (siteID && event.data.state !== siteID) {
                    setError('Authentication state mismatch. Please try again.');
                    setOauthStatus('idle');
                    cleanupOAuth();
                    return;
                }

                setEssCredentials(prev => ({
                    ...prev,
                    [fieldName]: event.data.code
                }));
                if (targetESS) {
                    setReconnectRequiredProviders(prev => ({ ...prev, [targetESS]: true }));
                    setSavedCredentialsProviders(prev => {
                        if (!prev[targetESS]) return prev;
                        const next = { ...prev };
                        delete next[targetESS];
                        return next;
                    });
                }
                setOauthStatus('success');
                setIsESSDirty(true);
                cleanupOAuth();
            } else if (event.data && event.data.type === 'OAUTH_ERROR') {
                if (siteID && event.data.state && event.data.state !== siteID) {
                    return;
                }
                const oauthErr = String(event.data.error || '').toLowerCase();
                const oauthDesc = typeof event.data.errorDescription === 'string' ? event.data.errorDescription : '';
                if (oauthErr.includes('denied') || oauthErr.includes('cancel')) {
                    setError("Authorization was cancelled or permissions were not granted. Please click 'Login to link account' and approve all requested permissions.");
                } else if (oauthDesc) {
                    setError(`Authorization failed: ${oauthDesc}`);
                } else {
                    setError("Authorization did not complete. Please click 'Login to link account' and try again.");
                }
                setOauthStatus('idle');
                cleanupOAuth();
            }
        };

        window.addEventListener('message', listener);
        oauthListenerRef.current = listener;

        const timer = setInterval(() => {
            if (popup.closed) {
                clearInterval(timer);
                oauthTimerRef.current = null;
                window.removeEventListener('message', listener);
                oauthListenerRef.current = null;
                setOauthStatus(current => {
                    if (current === 'popup_open') {
                        return 'idle';
                    }
                    return current;
                });
            }
        }, 500);
        oauthTimerRef.current = timer;
    };

    if (loading) return (
        <div className="loading-screen">
            <span className="loading-spinner loading-spinner-large" aria-hidden="true"></span>
            Loading settings...
        </div>
    );
    if (!settings) return <div>Error loading settings</div>;

    const provider = essProviders.find(p => p.id === settings.ess);
    const maxStage = provider
        ? (provider.credentials || []).reduce((max, cred) => {
              const stage = cred.stage ?? 0;
              return stage > max ? stage : max;
          }, 0)
        : 0;

    const initialSettingsObj: SettingsType | null = (() => {
        if (originalSettings) {
            try {
                return JSON.parse(originalSettings);
            } catch {
                return null;
            }
        }
        return parentSettings;
    })();

    const isLocationConfigured = Boolean(initialSettingsObj?.countryCode && initialSettingsObj?.postalCode);
    const isUtilityConfigured = Boolean(
        initialSettingsObj?.utilityProvider &&
        initialSettingsObj.utilityProvider !== "" &&
        initialSettingsObj?.utilityRate &&
        initialSettingsObj.utilityRate !== ""
    );
    const isESSConfigured = Boolean(
        initialSettingsObj?.ess &&
        initialSettingsObj.ess !== "" &&
        initialSettingsObj.hasCredentials?.[initialSettingsObj.ess]
    );

    const showWizard = !!(settings && isInWizard && !forceFullSettings);
    const showChecklist = !!(settings && !showWizard && (!isUtilityConfigured || !isESSConfigured) && !forceFullSettings);

    const locationHighlightClass = showChecklist && !isLocationConfigured ? "highlighted-section" : "";
    const utilityHighlightClass = (highlightUtility || (showChecklist && !isUtilityConfigured && !isUtilityDirty)) ? "highlighted-section" : "";
    const essHighlightClass = (highlightESS || (showChecklist && !isESSConfigured && !isESSDirty)) ? "highlighted-section" : "";

    const renderGridSettingsModal = () => (
        <Dialog.Root open={showGridSettingsModal} onOpenChange={(open) => {
            if (!open) {
                handleConfirmGridSettings();
            }
        }}>
            <Dialog.Portal>
                <Dialog.Backdrop className="dialog-backdrop" />
                <Dialog.Popup className="dialog-popup" data-testid="grid-settings-modal">
                    <Dialog.Title className="dialog-title">Confirm Grid Settings</Dialog.Title>
                    <Dialog.Description className="dialog-description">
                        Based on your {settings?.ess === 'franklin' ? 'FranklinWH' : settings?.ess === 'enphase' ? 'Enphase' : 'Tesla Powerwall'} configuration, we've detected the following grid settings. Please confirm or adjust them:
                    </Dialog.Description>
                    {settings && (
                        <>
                            <div className="grid-strategy-grid" style={{ marginTop: '0.5rem', marginBottom: 0 }}>
                                <Field.Root className="form-group switch-group compact">
                                    <div className="switch-row">
                                        <Switch.Root
                                            id="modal-gridChargeBatteries"
                                            checked={settings.gridChargeBatteries ?? true}
                                            onCheckedChange={(checked) => {
                                                handleChange('gridChargeBatteries', checked);
                                                setGridSettingsDirty(true);
                                            }}
                                            className="switch-root"
                                        >
                                            <Switch.Thumb className="switch-thumb" />
                                        </Switch.Root>
                                        <Field.Label htmlFor="modal-gridChargeBatteries">Grid Can Charge Battery</Field.Label>
                                    </div>
                                </Field.Root>

                                <Field.Root className="form-group switch-group compact">
                                    <div className="switch-row">
                                        <Switch.Root
                                            id="modal-gridExportSolar"
                                            checked={settings.gridExportSolar ?? false}
                                            onCheckedChange={(checked) => {
                                                if (checked && !settings.gridExportSolar && !settings.gridExportBatteries && isTOUSupportedESS(settings.ess)) {
                                                    handleChange('manageTOUSchedules', true);
                                                } else if (!checked && !settings.gridExportBatteries && settings.manageTOUSchedules) {
                                                    handleChange('manageTOUSchedules', false);
                                                }
                                                handleChange('gridExportSolar', checked);
                                                setGridSettingsDirty(true);
                                            }}
                                            className="switch-root"
                                        >
                                            <Switch.Thumb className="switch-thumb" />
                                        </Switch.Root>
                                        <Field.Label htmlFor="modal-gridExportSolar">Export Solar to Grid</Field.Label>
                                    </div>
                                </Field.Root>

                                <Field.Root className="form-group switch-group compact">
                                    <div className="switch-row">
                                        <Switch.Root
                                            id="modal-gridExportBatteries"
                                            checked={settings.gridExportBatteries ?? false}
                                            onCheckedChange={(checked) => {
                                                if (checked && !settings.gridExportSolar && !settings.gridExportBatteries && isTOUSupportedESS(settings.ess)) {
                                                    handleChange('manageTOUSchedules', true);
                                                } else if (!checked && !settings.gridExportSolar && settings.manageTOUSchedules) {
                                                    handleChange('manageTOUSchedules', false);
                                                }
                                                handleChange('gridExportBatteries', checked);
                                                setGridSettingsDirty(true);
                                            }}
                                            className="switch-root"
                                        >
                                            <Switch.Thumb className="switch-thumb" />
                                        </Switch.Root>
                                        <Field.Label htmlFor="modal-gridExportBatteries">Export Battery to Grid</Field.Label>
                                    </div>
                                </Field.Root>

                                {!settings.gridChargeBatteries && !settings.gridExportSolar && !settings.gridExportBatteries && (
                                    <div className="warning-notice" style={{ gridColumn: '1 / -1', marginTop: 0 }} data-testid="grid-settings-modal-warning">
                                        Warning: All grid interactions are disabled. The system will only charge from solar and will not charge from the grid or export any energy.
                                    </div>
                                )}
                            </div>

                            {isTOUSupportedESS(settings.ess) && (settings.gridExportSolar || settings.gridExportBatteries) && (
                                <div className="grid-strategy-grid tou-management-grid" style={{ marginBottom: '0.5rem' }}>
                                    <Field.Root className="form-group switch-group compact" style={{ gridColumn: '1 / -1' }}>
                                        <div className="switch-row">
                                            <Switch.Root
                                                id="modal-manageTOUSchedules"
                                                checked={settings.manageTOUSchedules ?? false}
                                                onCheckedChange={(checked) => {
                                                    handleChange('manageTOUSchedules', checked);
                                                    setGridSettingsDirty(true);
                                                }}
                                                className="switch-root"
                                            >
                                                <Switch.Thumb className="switch-thumb" />
                                            </Switch.Root>
                                            <Field.Label htmlFor="modal-manageTOUSchedules">Direct Solar and Battery Export Management</Field.Label>
                                        </div>
                                        <Field.Description>
                                            Allows excess solar power and battery energy to export directly to the grid without charging the battery to 100% first.
                                        </Field.Description>
                                        {settings.manageTOUSchedules && (
                                            <div className="warning-notice" style={{ marginTop: '0.5rem' }}>
                                                {settings.ess === 'enphase'
                                                    ? "Notice: This feature requires RateRudder to sync your Enphase Electricity Rate (TOU) tariff to your utility plan and manage Savings profile switching and Discharge to Grid schedules, overwriting manual TOU or discharge schedules in the Enphase App."
                                                    : "Notice: This feature requires RateRudder to manage your battery's Time-Of-Use (TOU) settings, which will overwrite any existing TOU or tariff schedules configured in your manufacturer app."}
                                            </div>
                                        )}
                                    </Field.Root>
                                </div>
                            )}
                        </>
                    )}
                    <div style={{ display: 'flex', gap: '0.75rem', justifyContent: 'flex-end' }}>
                        <button
                            type="button"
                            className="btn btn-primary"
                            onClick={handleConfirmGridSettings}
                            disabled={isSaving}
                        >
                            {isSaving ? 'Saving...' : 'Confirm & Finish'}
                        </button>
                    </div>
                </Dialog.Popup>
            </Dialog.Portal>
        </Dialog.Root>
    );

    if (showWizard) {
        return (
            <div className="content-container settings-container wizard-container">
                <div className="wizard-card">
                    <div className="wizard-step-indicators">
                        <div className={`wizard-step-bubble ${wizardStep >= 1 ? 'active' : ''} ${wizardStep > 1 ? 'completed' : ''}`}>
                            {wizardStep > 1 ? '✓' : '1'}
                        </div>
                        <div className="wizard-step-line" />
                        <div className={`wizard-step-bubble ${wizardStep >= 2 ? 'active' : ''} ${wizardStep > 2 ? 'completed' : ''}`}>
                            {wizardStep > 2 ? '✓' : '2'}
                        </div>
                        <div className="wizard-step-line" />
                        <div className={`wizard-step-bubble ${wizardStep >= 3 ? 'active' : ''} ${wizardStep > 3 ? 'completed' : ''}`}>
                            {wizardStep > 3 ? '✓' : '3'}
                        </div>
                    </div>

                    <div className="wizard-header">
                        <h2>
                            {wizardStep === 1 && "Step 1: Set Location"}
                            {wizardStep === 2 && "Step 2: Choose Utility"}
                            {wizardStep === 3 && "Step 3: Connect Battery"}
                        </h2>
                        <p className="wizard-subtitle">
                            {wizardStep === 1 && "Location helps us fetch the correct weather forecast for solar output predictions."}
                            {wizardStep === 2 && "Configure your electricity utility rate plan to optimize battery charging and grid exports."}
                            {wizardStep === 3 && "Connect your Energy Storage System (ESS) to enable automated charging and discharging."}
                        </p>
                    </div>

                    <form onSubmit={(e) => handleWizardSave(e, wizardStep)}>
                        {error && <div className="error-message">{error}</div>}
                        {successMessage && <div className="success-message">{successMessage}</div>}

                        {wizardStep === 1 && (
                            <div className="wizard-step-fields">
                                <LocationForm settings={settings} onChange={handleChange} />
                            </div>
                        )}

                        {wizardStep === 2 && (
                            <div className="wizard-step-fields">
                                <UtilityForm
                                    settings={settings}
                                    onChange={handleChange}
                                    utilities={utilities}
                                    isWizard={true}
                                    isUtilityDirty={isUtilityDirty}
                                    setIsUtilityDirty={setIsUtilityDirty}
                                    onUtilityChange={validateUtilityAndPeriods}
                                />
                            </div>
                        )}

                        {wizardStep === 3 && (
                            <div className="wizard-step-fields">
                                <ESSForm
                                    settings={settings}
                                    onChange={handleChange}
                                    essProviders={essProviders}
                                    essCredentials={essCredentials}
                                    setEssCredentials={setEssCredentials}
                                    isESSDirty={isESSDirty}
                                    setIsESSDirty={setIsESSDirty}
                                    isSaving={isSaving}
                                    isStaging={isStaging}
                                    oauthStatus={oauthStatus}
                                    setOauthStatus={setOauthStatus}
                                    currentStage={currentStage}
                                    setCurrentStage={setCurrentStage}
                                    handleOAuthLogin={handleOAuthLogin}
                                    handleESSContinue={handleESSContinue}
                                    handleESSResendStage={handleESSResendStage}
                                    resendCooldownSeconds={resendCooldownSeconds}
                                    onStage0FieldChange={handleStage0FieldChange}
                                    stageMessage={stageMessage}
                                    isWizard={true}
                                    editESS={editESS}
                                    setEditESS={setEditESS}
                                    essAuthStatus={localEssAuthStatus ?? settings.essAuthStatus}
                                    hasSavedCredentialsForRetry={Boolean(settings.ess && savedCredentialsProviders[settings.ess])}
                                />
                            </div>
                        )}

                        <div className="wizard-actions">
                            {wizardStep > 1 && (
                                <button
                                    type="button"
                                    className="btn btn-secondary"
                                    onClick={() => setWizardStep(prev => prev - 1)}
                                    disabled={isSaving || isStaging}
                                >
                                    Back
                                </button>
                            )}
                            <button
                                type="submit"
                                className="btn btn-primary"
                                disabled={isSaving || isStaging || (wizardStep === 2 && !settings.utilityProvider) || (wizardStep === 3 && !settings.ess)}
                            >
                                {isSaving || isStaging ? (
                                    <>
                                        <span className="loading-spinner" aria-hidden="true" style={{ marginRight: '0.5rem' }}></span>
                                        Saving...
                                    </>
                                ) : (
                                    wizardStep === 3 ? (maxStage > currentStage ? 'Continue' : 'Complete Setup') : 'Save & Continue'
                                )}
                            </button>
                        </div>
                    </form>

                    <div className="wizard-footer">
                        <button
                            type="button"
                            className="text-button wizard-skip-link"
                            onClick={() => {
                                setForceFullSettings(true);
                                setIsInWizard(false);
                            }}
                        >
                            Skip setup wizard and view all settings
                        </button>
                    </div>
                </div>
                {renderGridSettingsModal()}
            </div>
        );
    }

    return (
        <div className={`content-container settings-container${isDirty && !isInWizard ? ' has-unsaved-bar' : ''}`}>
            {showChecklist && (
                <div className="checklist-banner font-sans" data-testid="checklist-banner">
                    <h4>Getting Started Checklist</h4>
                    <p>Configure the following settings to enable RateRudder's automation:</p>
                    <div className="checklist-items">
                        <div
                            className={`checklist-item ${isLocationConfigured ? 'checked' : 'pending'}`}
                            onClick={() => scrollToSection('location-section')}
                        >
                            <span className="checklist-icon">{isLocationConfigured ? '✓' : '○'}</span>
                            <span className="checklist-text">Set Location</span>
                        </div>
                        <div
                            className={`checklist-item ${isUtilityConfigured ? 'checked' : 'pending'}`}
                            onClick={() => scrollToSection('utility-section')}
                        >
                            <span className="checklist-icon">{isUtilityConfigured ? '✓' : '○'}</span>
                            <span className="checklist-text">Choose Utility</span>
                        </div>
                        <div
                            className={`checklist-item ${isESSConfigured ? 'checked' : 'pending'}`}
                            onClick={() => scrollToSection('ess-section')}
                        >
                            <span className="checklist-icon">{isESSConfigured ? '✓' : '○'}</span>
                            <span className="checklist-text">Connect Battery (ESS)</span>
                        </div>
                    </div>
                </div>
            )}
            <h2>Settings</h2>
            <form id="settings-form" onSubmit={handleSubmit}>
                {/* Battery section at the top */}
                <div className="settings-section" data-testid="battery-section">
                    <div className="section-header">
                        <h3>Battery</h3>
                        {!editBattery && (
                            (!settings.minBatterySOCPeriods || settings.minBatterySOCPeriods.length === 0) ? (
                                <button
                                    type="button"
                                    className="text-button"
                                    id="configureReserveScheduleBtn"
                                    onClick={() => {
                                        setEditBattery(true);
                                        handleOpenReserveSchedule();
                                    }}
                                    disabled={loadingPeriods}
                                >
                                    {loadingPeriods ? 'Loading...' : 'Advanced'}
                                </button>
                            ) : (
                                <button
                                    type="button"
                                    className="text-button"
                                    onClick={() => setEditBattery(true)}
                                >
                                    Change
                                </button>
                            )
                        )}
                    </div>

                    {!editBattery && settings.minBatterySOCPeriods && settings.minBatterySOCPeriods.length > 0 ? (
                        (() => {
                            const collapsedCoverageError = validate24HourCoverage(settings.minBatterySOCPeriods);
                            return (
                                <button type="button" className="configured-summary" onClick={() => setEditBattery(true)} aria-label="Edit Battery settings">
                                    <div className="summary-info">
                                        <span className="summary-label">Variable Reserve Schedule ({scheduleMode === 'named' ? 'Rate Periods' : 'Custom Hours'})</span>
                                        <span className="summary-sublabel">
                                            {settings.minBatterySOCPeriods.map(p =>
                                                p.utilityPeriodName ? `${p.utilityPeriodName}: ${p.minBatterySOC}%` : `${p.hours?.[0]?.hourStart ?? 0}:00-${p.hours?.[0]?.hourEnd ?? 24}:00: ${p.minBatterySOC}%`
                                            ).join(' | ')}
                                        </span>
                                    </div>
                                    {collapsedCoverageError && (
                                        <div className="summary-status error" data-testid="battery-summary-error-badge">
                                            Invalid Schedule
                                        </div>
                                    )}
                                </button>
                            );
                        })()
                    ) : (
                        <div className="form-grid compact-grid" data-testid="variable-reserve-section">
                            {batteryError && (
                                <div style={{ gridColumn: '1 / -1', color: 'var(--error, #ef4444)', fontSize: '0.85rem', marginBottom: '0.75rem', fontWeight: 600 }} data-testid="battery-period-error">
                                    ⚠️ {batteryError}
                                </div>
                            )}
                            {(!settings.minBatterySOCPeriods || settings.minBatterySOCPeriods.length === 0) && (
                                <Field.Root className="form-group compact">
                                    <Field.Label htmlFor="minBatterySOC">
                                        Minimum Battery %
                                        <HelpButton
                                            title="Minimum Battery Reserve %"
                                            description="Sets the minimum state-of-charge (SOC) level that RateRudder must preserve in your battery. RateRudder will avoid discharging the battery below this reserve to protect against power outages and grid disruptions."
                                        />
                                    </Field.Label>
                                    <Input
                                        id="minBatterySOC"
                                        type="number"
                                        step="1"
                                        min="0"
                                        max="100"
                                        value={settings.minBatterySOC ?? ''}
                                        onChange={(e) => handleChange('minBatterySOC', e.target.value === '' ? ('' as unknown as number) : parseFloat(e.target.value))}
                                    />
                                    <Field.Description>Maintain battery charge at or above this level at all costs.</Field.Description>
                                </Field.Root>
                            )}

                            {settings.minBatterySOCPeriods && settings.minBatterySOCPeriods.length > 0 && (
                                <>
                                    <div style={{ gridColumn: '1 / -1', display: 'flex', alignItems: 'center', gap: '0.25rem', marginBottom: '0.5rem' }}>
                                        <span style={{ fontWeight: 700, fontSize: '0.95rem', color: 'var(--on-surface)' }}>
                                            Variable Reserve Schedule ({scheduleMode === 'named' ? 'Rate Periods' : 'Custom Hours'})
                                        </span>
                                        {scheduleMode === 'named' ? (
                                            <HelpButton
                                                title="Rate Period Reserve Schedule"
                                                description="Configures specific minimum battery reserve percentages for each utility rate period (e.g. On-Peak, Off-Peak). Setting a lower reserve floor during expensive On-Peak periods allows the battery to discharge and offset high rates, while a higher floor during cheaper Off-Peak periods preserves backup capacity."
                                            />
                                        ) : (
                                            <HelpButton
                                                title="Custom Hourly Reserve Schedule"
                                                description="Allows you to define custom 24-hour time windows and assign individual minimum battery reserve percentages to each window. RateRudder enforces these SOC thresholds strictly throughout the day according to your custom schedule."
                                            />
                                        )}
                                    </div>
                                    {scheduleMode === 'named' ? (
                                        <>
                                            {settings.minBatterySOCPeriods.map((p, idx) => (
                                                <Field.Root key={p.utilityPeriodName || idx} className="form-group compact">
                                                    <Field.Label htmlFor={`period-${p.utilityPeriodName}`}>
                                                        {p.utilityPeriodName} Reserve %
                                                    </Field.Label>
                                                    <Input
                                                        id={`period-${p.utilityPeriodName}`}
                                                        type="number"
                                                        step="1"
                                                        min="0"
                                                        max="100"
                                                        value={p.minBatterySOC ?? ''}
                                                        onChange={(e) => {
                                                            const val = e.target.value === '' ? ('' as unknown as number) : parseFloat(e.target.value);
                                                            const next = [...settings.minBatterySOCPeriods!];
                                                            next[idx] = { ...next[idx], minBatterySOC: val };
                                                            updateMinBatterySOCPeriods(next);
                                                        }}
                                                    />
                                                </Field.Root>
                                            ))}
                                        </>
                                    ) : (
                                        <div style={{ gridColumn: '1 / -1' }}>
                                            {(() => {
                                                const coverageError = validate24HourCoverage(settings.minBatterySOCPeriods);
                                                return (
                                                    <>
                                                        {coverageError && (
                                                            <div style={{ color: 'var(--error, #ef4444)', fontSize: '0.85rem', marginBottom: '0.75rem', fontWeight: 600 }}>
                                                                {coverageError}
                                                            </div>
                                                        )}
                                                        {settings.minBatterySOCPeriods.map((p, idx) => {
                                                            const hp = p.hours?.[0] || { hourStart: 0, hourEnd: 24 };
                                                            return (
                                                                <div key={idx} style={{ display: 'flex', gap: '0.75rem', alignItems: 'center', marginBottom: '0.75rem', flexWrap: 'wrap' }}>
                                                                    <div style={{ display: 'flex', alignItems: 'center', gap: '0.25rem' }}>
                                                                        <span style={{ fontSize: '0.85rem', color: 'var(--text-muted)' }}>From:</span>
                                                                        <Select.Root
                                                                            value={String(hp.hourStart)}
                                                                            onValueChange={(val) => {
                                                                                const start = parseInt(val as string, 10);
                                                                                const next = [...settings.minBatterySOCPeriods!];
                                                                                next[idx] = {
                                                                                    ...next[idx],
                                                                                    hours: [{ hourStart: start, minuteStart: 0, hourEnd: hp.hourEnd, minuteEnd: 0 }],
                                                                                };
                                                                                updateMinBatterySOCPeriods(next);
                                                                            }}
                                                                        >
                                                                            <Select.Trigger
                                                                                className="select-trigger"
                                                                                aria-label="Start Hour"
                                                                                style={{ padding: '0.4rem 0.625rem', height: '36px', borderRadius: 'var(--radius-md)', boxSizing: 'border-box', gap: '0.5rem', width: 'auto' }}
                                                                            >
                                                                                <Select.Value>
                                                                                    {String(hp.hourStart).padStart(2, '0')}:00
                                                                                </Select.Value>
                                                                                <Select.Icon style={{ display: 'flex', alignItems: 'center' }}>
                                                                                    <svg width="12" height="12" viewBox="0 0 12 12" fill="none" xmlns="http://www.w3.org/2000/svg" aria-hidden="true">
                                                                                        <path d="M2.5 4.5L6 8L9.5 4.5" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round"/>
                                                                                    </svg>
                                                                                </Select.Icon>
                                                                            </Select.Trigger>
                                                                            <Select.Portal>
                                                                                <Select.Positioner className="select-positioner">
                                                                                    <Select.Popup className="select-popup">
                                                                                        {Array.from({ length: 24 }, (_, i) => (
                                                                                            <Select.Item key={i} className="select-item" value={String(i)}>
                                                                                                <Select.ItemText>{String(i).padStart(2, '0')}:00</Select.ItemText>
                                                                                            </Select.Item>
                                                                                        ))}
                                                                                    </Select.Popup>
                                                                                </Select.Positioner>
                                                                            </Select.Portal>
                                                                        </Select.Root>
                                                                    </div>
                                                                    <div style={{ display: 'flex', alignItems: 'center', gap: '0.25rem' }}>
                                                                        <span style={{ fontSize: '0.85rem', color: 'var(--text-muted)' }}>To:</span>
                                                                        <Select.Root
                                                                            value={String(hp.hourEnd)}
                                                                            onValueChange={(val) => {
                                                                                const end = parseInt(val as string, 10);
                                                                                const next = [...settings.minBatterySOCPeriods!];
                                                                                next[idx] = {
                                                                                    ...next[idx],
                                                                                    hours: [{ hourStart: hp.hourStart, minuteStart: 0, hourEnd: end, minuteEnd: 0 }],
                                                                                };
                                                                                updateMinBatterySOCPeriods(next);
                                                                            }}
                                                                        >
                                                                            <Select.Trigger
                                                                                className="select-trigger"
                                                                                aria-label="End Hour"
                                                                                style={{ padding: '0.4rem 0.625rem', height: '36px', borderRadius: 'var(--radius-md)', boxSizing: 'border-box', gap: '0.5rem', width: 'auto' }}
                                                                            >
                                                                                <Select.Value>
                                                                                    {String(hp.hourEnd === 24 ? 24 : hp.hourEnd).padStart(2, '0')}:00
                                                                                </Select.Value>
                                                                                <Select.Icon style={{ display: 'flex', alignItems: 'center' }}>
                                                                                    <svg width="12" height="12" viewBox="0 0 12 12" fill="none" xmlns="http://www.w3.org/2000/svg" aria-hidden="true">
                                                                                        <path d="M2.5 4.5L6 8L9.5 4.5" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round"/>
                                                                                    </svg>
                                                                                </Select.Icon>
                                                                            </Select.Trigger>
                                                                            <Select.Portal>
                                                                                <Select.Positioner className="select-positioner">
                                                                                    <Select.Popup className="select-popup">
                                                                                        {Array.from({ length: 25 }, (_, i) => (
                                                                                            <Select.Item key={i} className="select-item" value={String(i)}>
                                                                                                <Select.ItemText>{String(i === 24 ? 24 : i).padStart(2, '0')}:00</Select.ItemText>
                                                                                            </Select.Item>
                                                                                        ))}
                                                                                    </Select.Popup>
                                                                                </Select.Positioner>
                                                                            </Select.Portal>
                                                                        </Select.Root>
                                                                    </div>
                                                                    <div style={{ display: 'flex', alignItems: 'center', gap: '0.25rem' }}>
                                                                        <span style={{ fontSize: '0.85rem', color: 'var(--text-muted)' }}>SOC %:</span>
                                                                        <Input
                                                                            type="number"
                                                                            step="1"
                                                                            min="0"
                                                                            max="100"
                                                                            className="input"
                                                                            style={{ width: '80px', height: '36px', padding: '0.4rem 0.625rem', boxSizing: 'border-box' }}
                                                                            value={p.minBatterySOC ?? ''}
                                                                            onChange={(e) => {
                                                                                const val = e.target.value === '' ? ('' as unknown as number) : parseFloat(e.target.value);
                                                                                const next = [...settings.minBatterySOCPeriods!];
                                                                                next[idx] = { ...next[idx], minBatterySOC: val };
                                                                                updateMinBatterySOCPeriods(next);
                                                                            }}
                                                                        />
                                                                    </div>
                                                                    {(settings.minBatterySOCPeriods?.length ?? 0) > 1 && (
                                                                        <button
                                                                            type="button"
                                                                            className="text-button danger"
                                                                            onClick={() => {
                                                                                const next = settings.minBatterySOCPeriods!.filter((_, i) => i !== idx);
                                                                                updateMinBatterySOCPeriods(next);
                                                                            }}
                                                                        >
                                                                            Remove
                                                                        </button>
                                                                    )}
                                                                </div>
                                                            );
                                                        })}
                                                        <button
                                                            type="button"
                                                            className="text-button"
                                                            onClick={() => {
                                                                const lastEnd = settings.minBatterySOCPeriods![settings.minBatterySOCPeriods!.length - 1]?.hours?.[0]?.hourEnd || 0;
                                                                const next = [
                                                                    ...settings.minBatterySOCPeriods!,
                                                                    { hours: [{ hourStart: lastEnd < 24 ? lastEnd : 0, minuteStart: 0, hourEnd: 24, minuteEnd: 0 }], minBatterySOC: settings.minBatterySOC ?? 20 }
                                                                ];
                                                                updateMinBatterySOCPeriods(next);
                                                            }}
                                                        >
                                                            + Add Period
                                                        </button>
                                                    </>
                                                );
                                            })()}
                                        </div>
                                    )}

                                    <p className="section-description" style={{ gridColumn: '1 / -1', marginTop: '0.75rem', marginBottom: 0 }}>
                                        {scheduleMode === 'named'
                                            ? "Maintain battery charge at or above the level for each rate period at all costs."
                                            : "Maintain battery charge at or above the level for each time period at all costs."}
                                    </p>
                                </>
                            )}

                            {editBattery && (
                                <div style={{ gridColumn: '1 / -1', marginTop: '1rem', display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: '0.5rem' }}>
                                    <button
                                        type="button"
                                        className="text-button cancel-button"
                                        onClick={() => {
                                            if (settings.minBatterySOCPeriods && settings.minBatterySOCPeriods.length > 0) {
                                                const coverageErr = validate24HourCoverage(settings.minBatterySOCPeriods);
                                                if (coverageErr) {
                                                    setError(coverageErr);
                                                    return;
                                                }
                                            }
                                            setEditBattery(false);
                                        }}
                                    >
                                        Done
                                    </button>

                                    <div style={{ display: 'flex', gap: '0.75rem', alignItems: 'center' }}>
                                        {(!settings.minBatterySOCPeriods || settings.minBatterySOCPeriods.length === 0) ? (
                                            <>
                                                {hasNamedRatePeriods && (
                                                    <button
                                                        type="button"
                                                        className="text-button"
                                                        onClick={async () => {
                                                            let periods = utilityPeriods;
                                                            if (!periods) {
                                                                try {
                                                                    periods = await fetchUtilityPeriods(
                                                                        siteID,
                                                                        settings.utilityProvider,
                                                                        settings.utilityRate,
                                                                        settings.utilityRateOptions
                                                                    );
                                                                } catch {
                                                                    periods = [];
                                                                }
                                                                setUtilityPeriods(periods || []);
                                                            }
                                                            const fetchedNames = periods ? periods.filter(p => p.name && p.name !== '').map(p => p.name!) : [];
                                                            if (fetchedNames.length === 0) {
                                                                setBatteryError(null);
                                                                setScheduleMode('custom');
                                                                const custom: MinBatterySOCPeriod[] = [
                                                                    { hours: [{ hourStart: 0, minuteStart: 0, hourEnd: 24, minuteEnd: 0 }], minBatterySOC: settings.minBatterySOC ?? 20 }
                                                                ];
                                                                updateMinBatterySOCPeriods(custom);
                                                                return;
                                                            }
                                                            const uniqueNames = Array.from(new Set(fetchedNames));
                                                            const initialPeriods: MinBatterySOCPeriod[] = uniqueNames.map(name => ({
                                                                utilityPeriodName: name,
                                                                minBatterySOC: settings.minBatterySOC ?? 20,
                                                            }));
                                                            updateMinBatterySOCPeriods(initialPeriods);
                                                            setScheduleMode('named');
                                                            setBatteryError(null);
                                                        }}
                                                    >
                                                        Rates Mode
                                                    </button>
                                                )}
                                                <button
                                                    type="button"
                                                    className="text-button"
                                                    onClick={() => {
                                                        setScheduleMode('custom');
                                                        const custom: MinBatterySOCPeriod[] = [
                                                            { hours: [{ hourStart: 0, minuteStart: 0, hourEnd: 24, minuteEnd: 0 }], minBatterySOC: settings.minBatterySOC ?? 20 }
                                                        ];
                                                        updateMinBatterySOCPeriods(custom);
                                                    }}
                                                >
                                                    Custom Mode
                                                </button>
                                            </>
                                        ) : (
                                            <>
                                                {scheduleMode === 'named' ? (
                                                    <button
                                                        type="button"
                                                        className="text-button"
                                                        onClick={() => {
                                                            setScheduleMode('custom');
                                                            const custom: MinBatterySOCPeriod[] = [
                                                                { hours: [{ hourStart: 0, minuteStart: 0, hourEnd: 24, minuteEnd: 0 }], minBatterySOC: settings.minBatterySOC ?? 20 }
                                                            ];
                                                            updateMinBatterySOCPeriods(custom);
                                                        }}
                                                    >
                                                        Custom Mode
                                                    </button>
                                                ) : (
                                                    hasNamedRatePeriods && (
                                                        <button
                                                            type="button"
                                                            className="text-button"
                                                            onClick={async () => {
                                                                let periods = utilityPeriods;
                                                                if (!periods) {
                                                                    try {
                                                                        periods = await fetchUtilityPeriods(
                                                                            siteID,
                                                                            settings.utilityProvider,
                                                                            settings.utilityRate,
                                                                            settings.utilityRateOptions
                                                                        );
                                                                    } catch {
                                                                        periods = [];
                                                                    }
                                                                    setUtilityPeriods(periods || []);
                                                                }
                                                                const fetchedNames = periods ? periods.filter(p => p.name && p.name !== '').map(p => p.name!) : [];
                                                                if (fetchedNames.length === 0) {
                                                                    setBatteryError(null);
                                                                    setScheduleMode('custom');
                                                                    const custom: MinBatterySOCPeriod[] = [
                                                                        { hours: [{ hourStart: 0, minuteStart: 0, hourEnd: 24, minuteEnd: 0 }], minBatterySOC: settings.minBatterySOC ?? 20 }
                                                                    ];
                                                                    updateMinBatterySOCPeriods(custom);
                                                                    return;
                                                                }
                                                                const uniqueNames = Array.from(new Set(fetchedNames));
                                                                const initialPeriods: MinBatterySOCPeriod[] = uniqueNames.map(name => ({
                                                                    utilityPeriodName: name,
                                                                    minBatterySOC: settings.minBatterySOC ?? 20,
                                                                }));
                                                                updateMinBatterySOCPeriods(initialPeriods);
                                                                setScheduleMode('named');
                                                                setBatteryError(null);
                                                            }}
                                                        >
                                                            Rates Mode
                                                        </button>
                                                    )
                                                )}

                                                <button
                                                    type="button"
                                                    className="text-button danger"
                                                    onClick={() => {
                                                        updateMinBatterySOCPeriods(undefined);
                                                    }}
                                                >
                                                    Revert to Simple
                                                </button>
                                            </>
                                        )}
                                    </div>
                                </div>
                            )}
                        </div>
                    )}
                </div>

                {/* Location directly under Quick Settings */}
                <div className={`settings-section ${locationHighlightClass}`} data-testid="location-section">
                    <div className="section-header">
                        <h3>Location</h3>
                    </div>
                    <div className="grid-strategy-grid">
                        <LocationForm settings={settings} onChange={handleChange} />
                    </div>
                </div>

                {/* Utility Service Section */}
                <div className={`settings-section ${utilityHighlightClass}`} data-testid="utility-section">
                    <div className="section-header">
                        <h3>Utility Service</h3>
                        {settings.utilityProvider && settings.utilityRate && !editUtility && (
                        <button type="button" className="text-button" onClick={() => setEditUtility(true)} aria-label="Change Utility Service">Change</button>
                    )}
                </div>

                <UtilityForm
                    settings={settings}
                    onChange={handleChange}
                    utilities={utilities}
                    editUtility={editUtility}
                    setEditUtility={setEditUtility}
                    isUtilityDirty={isUtilityDirty}
                    setIsUtilityDirty={setIsUtilityDirty}
                    onUtilityChange={validateUtilityAndPeriods}
                />
                </div>

                {/* ESS Configuration Section */}
                <div className={`settings-section ${essHighlightClass}`} data-testid="ess-section">
                    <div className="section-header">
                        <h3 id="ess-credentials">Energy Storage System</h3>
                        {settings.ess && settings.hasCredentials?.[settings.ess] && !editESS && (
                        <button type="button" className="text-button" onClick={() => setEditESS(true)} aria-label="Update Energy Storage System">Update</button>
                    )}
                </div>

                <ESSForm
                    settings={settings}
                    onChange={handleChange}
                    essProviders={essProviders}
                    essCredentials={essCredentials}
                    setEssCredentials={setEssCredentials}
                    isESSDirty={isESSDirty}
                    setIsESSDirty={setIsESSDirty}
                    isSaving={isSaving}
                    isStaging={isStaging}
                    oauthStatus={oauthStatus}
                    setOauthStatus={setOauthStatus}
                    currentStage={currentStage}
                    setCurrentStage={setCurrentStage}
                    handleOAuthLogin={handleOAuthLogin}
                    handleESSContinue={handleESSContinue}
                    handleESSResendStage={handleESSResendStage}
                    resendCooldownSeconds={resendCooldownSeconds}
                    onStage0FieldChange={handleStage0FieldChange}
                    stageMessage={stageMessage}
                    isWizard={false}
                    editESS={editESS}
                    setEditESS={setEditESS}
                    essAuthStatus={localEssAuthStatus ?? settings.essAuthStatus}
                    highlightTOU={highlightTOU}
                    hasSavedCredentialsForRetry={Boolean(settings.ess && savedCredentialsProviders[settings.ess])}
                />
                </div>

                <div className={`settings-section${highlightEV ? ' highlighted-section' : ''}`} data-testid="ev-charging-section">
                    <div className="section-header">
                        <h3>EV Charging</h3>
                    </div>
                    <div className="grid-strategy-grid">
                        <Field.Root className="form-group switch-group compact" style={{ gridColumn: '1 / -1' }}>
                            <div className="switch-row">
                                <Switch.Root
                                    id="avoidBatteryForEV"
                                    className="switch-root"
                                    checked={!!settings.evChargingStandby}
                                    onCheckedChange={(checked) => {
                                        handleChange('evChargingStandby', checked);
                                    }}
                                    aria-label="Avoid Battery for EV Charging"
                                >
                                    <Switch.Thumb className="switch-thumb" />
                                </Switch.Root>
                                <Field.Label htmlFor="avoidBatteryForEV">Avoid Battery for EV Charging</Field.Label>
                            </div>
                            <Field.Description>
                                Automatically places your home battery into standby when Level 2 EV charging is detected at night (8:00 PM – 7:00 AM). EV charging can only be reliably isolated from other large household loads overnight, and this will not trigger during the day when using solar to charge your EV is desired.
                            </Field.Description>
                        </Field.Root>
                    </div>
                </div>

                {!showAdvanced ? (
                    <div className="advanced-trigger-section">
                        <hr className="settings-separator" />
                        <button
                            type="button"
                            className="btn btn-secondary show-advanced-btn"
                            onClick={() => setShowAdvanced(true)}
                        >
                            Show Advanced Settings
                        </button>
                    </div>
                ) : (
                    <>
                        <div className="section-header">
                            <h3>Advanced Automation Overrides</h3>
                        </div>

                        <div className="grid-strategy-grid">
                            <Field.Root className="form-group">
                                <Field.Label htmlFor="optimizationProfile">
                                    Optimization Profile
                                    <HelpButton
                                        title="Optimization Profile"
                                        description={
                                            <>
                                                <p>Controls the risk profile, reserve safety buffers, and solar forecasting assumptions used by the planning algorithm:</p>
                                                <ul>
                                                    <li><strong>Aggressive:</strong> Maximizes financial savings with tighter planning buffers, minimal solar derating, and lower profit hurdles.</li>
                                                    <li><strong>Balanced:</strong> Recommended default balancing financial savings with moderate safety buffers and solar derating.</li>
                                                    <li><strong>Conservative:</strong> Adds planning safety buffers, stronger overcast solar derating, and higher profit hurdles to protect against usage spikes or cloudy weather, while still discharging down to your configured minimum reserve to cover home load.</li>
                                                </ul>
                                            </>
                                        }
                                    />
                                </Field.Label>
                                <Select.Root
                                    value={settings.optimizationProfile === 'conservative' ? 'conservative' : settings.optimizationProfile === 'aggressive' ? 'aggressive' : 'balanced'}
                                    onValueChange={(val) => {
                                        handleChange('optimizationProfile', val || 'balanced');
                                    }}
                                >
                                    <Select.Trigger className="select-trigger" id="optimizationProfile" aria-label="Optimization Profile">
                                        <Select.Value>
                                            {settings.optimizationProfile === 'conservative' ? 'Conservative' : settings.optimizationProfile === 'aggressive' ? 'Aggressive' : 'Balanced'}
                                        </Select.Value>
                                        <Select.Icon style={{ display: 'flex', alignItems: 'center' }}>
                                            <svg width="12" height="12" viewBox="0 0 12 12" fill="none" xmlns="http://www.w3.org/2000/svg" aria-hidden="true">
                                                <path d="M2.5 4.5L6 8L9.5 4.5" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round"/>
                                            </svg>
                                        </Select.Icon>
                                    </Select.Trigger>
                                    <Select.Portal>
                                        <Select.Positioner className="select-positioner">
                                            <Select.Popup className="select-popup">
                                                <Select.Item className="select-item" value="aggressive">
                                                    <Select.ItemText>Aggressive</Select.ItemText>
                                                </Select.Item>
                                                <Select.Item className="select-item" value="balanced">
                                                    <Select.ItemText>Balanced</Select.ItemText>
                                                </Select.Item>
                                                <Select.Item className="select-item" value="conservative">
                                                    <Select.ItemText>Conservative</Select.ItemText>
                                                </Select.Item>
                                            </Select.Popup>
                                        </Select.Positioner>
                                    </Select.Portal>
                                </Select.Root>
                                <Field.Description>
                                    Controls risk profile, reserve safety buffers, and solar derating for planning.
                                </Field.Description>
                                {settings.optimizationProfile === 'aggressive' && (
                                    <div className="warning-text" style={{ color: 'orange', marginTop: '4px', fontSize: '0.9em' }}>
                                        Warning: An aggressive profile minimizes safety buffers to maximize financial return, which may risk battery depletion during unexpected usage spikes.
                                    </div>
                                )}
                                {settings.optimizationProfile === 'conservative' && (
                                    <div className="warning-text" style={{ color: 'orange', marginTop: '4px', fontSize: '0.9em' }}>
                                        Warning: A conservative profile uses wider planning buffers and higher profit hurdles, which may reduce financial savings.
                                    </div>
                                )}
                            </Field.Root>

                            <Field.Root className="form-group">
                                <Field.Label htmlFor="minArbitrage">
                                    Minimum Arbitrage Profit ($/kWh)
                                    <HelpButton
                                        title="Minimum Arbitrage Profit"
                                        description="The minimum price difference ($/kWh) required between charging hours and later export hours to justify charging the battery from the grid for arbitrage. When left blank (Default), the threshold from your selected Optimization Profile is used."
                                    />
                                </Field.Label>
                                <Input
                                    id="minArbitrage"
                                    type="number"
                                    step="0.01"
                                    min="0"
                                    placeholder="Default"
                                    value={minArbitrageInput}
                                    onChange={(e) => {
                                        const raw = e.target.value;
                                        setMinArbitrageInput(raw);
                                        const val = raw === '' ? 0 : parseFloat(raw);
                                        handleChange('minArbitrageDifferenceDollarsPerKWH', isNaN(val) ? 0 : val);
                                    }}
                                    onBlur={() => {
                                        if (!settings.minArbitrageDifferenceDollarsPerKWH) {
                                            setMinArbitrageInput('');
                                        }
                                    }}
                                />
                                <Field.Description>Required profit margin to trigger immediate charging to later use/export at higher prices. Leave blank to use the Optimization Profile default.</Field.Description>
                                {(settings.minArbitrageDifferenceDollarsPerKWH ?? 0) > 0 && settings.minArbitrageDifferenceDollarsPerKWH < minArbitrageWarningDollarsPerKWH && (
                                    <div className="warning-text" style={{ color: 'orange', marginTop: '4px', fontSize: '0.9em' }} data-testid="min-arbitrage-warning">
                                        Warning: Setting a very low arbitrage margin may not cover battery degradation, making grid charging unprofitable.
                                    </div>
                                )}
                            </Field.Root>

                            {settings.gridExportBatteries && (
                                <Field.Root className="form-group">
                                    <Field.Label htmlFor="minBatteryExportDifference">
                                        Battery Export Margin ($/kWh)
                                        <HelpButton
                                            title="Battery Export Margin"
                                            description="The minimum profit difference ($/kWh) required between the export credit and the recharging/replacement cost to justify discharging the battery directly to the grid. When left blank (Default), the threshold from your selected Optimization Profile is used."
                                        />
                                    </Field.Label>
                                    <Input
                                        id="minBatteryExportDifference"
                                        type="number"
                                        step="0.01"
                                        min="0"
                                        placeholder="Default"
                                        value={minBatteryExportInput}
                                        onChange={(e) => {
                                            const raw = e.target.value;
                                            setMinBatteryExportInput(raw);
                                            const val = raw === '' ? 0 : parseFloat(raw);
                                            handleChange('minBatteryExportDifferenceDollarsPerKWH', isNaN(val) ? 0 : val);
                                        }}
                                        onBlur={() => {
                                            if (!settings.minBatteryExportDifferenceDollarsPerKWH) {
                                                setMinBatteryExportInput('');
                                            }
                                        }}
                                    />
                                    <Field.Description>Minimum profit spread required to export battery energy directly to the grid. Leave blank to use the Optimization Profile default.</Field.Description>
                                    {(settings.minBatteryExportDifferenceDollarsPerKWH ?? 0) > 0 && (settings.minBatteryExportDifferenceDollarsPerKWH ?? 0) < minBatteryExportWarningDollarsPerKWH && (
                                        <div className="warning-text" style={{ color: 'orange', marginTop: '4px', fontSize: '0.9em' }} data-testid="min-battery-export-warning">
                                            Warning: Setting a very low export margin may not cover battery degradation, making battery exports unprofitable.
                                        </div>
                                    )}
                                </Field.Root>
                            )}

                            {(initialSettingsObj?.dryRun || settings.dryRun) && (
                                <Field.Root className="form-group switch-group compact">
                                    <div className="switch-row">
                                        <Switch.Root
                                            id="dryRun"
                                            checked={settings.dryRun}
                                            onCheckedChange={(checked) => handleChange('dryRun', checked)}
                                            className="switch-root"
                                        >
                                            <Switch.Thumb className="switch-thumb" />
                                        </Switch.Root>
                                        <Field.Label htmlFor="dryRun">Dry Run Mode</Field.Label>
                                    </div>
                                    <Field.Description>Simulate actions without executing them (useful for testing).</Field.Description>
                                </Field.Root>
                            )}
                        </div>

                        {(!settings.postalCode?.trim() || settings.utilityRateOptions?.netMeteringCredits || settings.utilityRateOptions?.netMeteringScheme === 'net') && (
                            <>
                                <div className="section-header">
                                    <h3>Advanced Solar Settings</h3>
                                </div>
                                <div className="grid-strategy-grid">
                                    {!settings.postalCode?.trim() && (
                                        <>
                                            <Field.Root className="form-group">
                                                <Field.Label htmlFor="solarTrendRatioMax">
                                                    Solar Trend Ratio Max
                                                    <HelpButton
                                                        title="Solar Trend Ratio Max"
                                                        description="Limits the maximum scaling factor applied when real-time solar generation exceeds baseline model expectations. Higher values allow more aggressive upward solar predictions on clear, high-performing days."
                                                    />
                                                </Field.Label>
                                                <Input
                                                    id="solarTrendRatioMax"
                                                    type="number"
                                                    step="0.1"
                                                    min="1"
                                                    value={settings.solarTrendRatioMax}
                                                    onChange={(e) => handleChange('solarTrendRatioMax', parseFloat(e.target.value))}
                                                />
                                                <Field.Description>Maximum ratio for solar trend adjustment. Higher values allow more aggressive upward solar predictions.</Field.Description>
                                            </Field.Root>
                                            <Field.Root className="form-group">
                                                <Field.Label htmlFor="solarBellCurveMultiplier">
                                                    Solar Bell Curve Multiplier
                                                    <HelpButton
                                                        title="Solar Bell Curve Multiplier"
                                                        description="Controls the bell-curve smoothing factor for solar generation modeling across daylight hours. A value of 1 provides full bell-curve smoothing, while 0 disables model smoothing."
                                                    />
                                                </Field.Label>
                                                <Input
                                                    id="solarBellCurveMultiplier"
                                                    type="number"
                                                    step="0.1"
                                                    min="0"
                                                    max="1"
                                                    value={settings.solarBellCurveMultiplier}
                                                    onChange={(e) => handleChange('solarBellCurveMultiplier', parseFloat(e.target.value))}
                                                />
                                                <Field.Description>Multiplier for bell curve solar smoothing. 0 disables smoothing entirely</Field.Description>
                                            </Field.Root>
                                        </>
                                    )}

                                    {(settings.utilityRateOptions?.netMeteringCredits || settings.utilityRateOptions?.netMeteringScheme === 'net') && (
                                        <Field.Root className="form-group">
                                            <Field.Label htmlFor="solarNetMeteringCreditsValue">
                                                Solar Net Metering Credits Value
                                                <HelpButton
                                                    title="Solar Net Metering Credits Value"
                                                    description={
                                                        <>
                                                            <p>Specifies how your utility values exported solar energy credits:</p>
                                                            <ul>
                                                                <li><strong>Lowest / Default:</strong> Values exported energy at the lowest rate of the day.</li>
                                                                <li><strong>Highest:</strong> Values credits at peak rates of the day.</li>
                                                                <li><strong>None:</strong> Treats exported solar energy as uncredited.</li>
                                                            </ul>
                                                        </>
                                                    }
                                                />
                                            </Field.Label>
                                            <Select.Root
                                                value={settings.solarNetMeteringCreditsValue || ""}
                                                onValueChange={(value) => handleChange('solarNetMeteringCreditsValue', value || '')}
                                            >
                                                <Select.Trigger className="select-trigger" id="solarNetMeteringCreditsValue">
                                                    <Select.Value>
                                                        {
                                                            settings.solarNetMeteringCreditsValue === 'highest' ? 'Highest Price' :
                                                            settings.solarNetMeteringCreditsValue === 'none' ? 'None' :
                                                            settings.solarNetMeteringCreditsValue === 'lowest' ? 'Lowest Price' :
                                                            'Lowest / Default'
                                                        }
                                                    </Select.Value>
                                                    <Select.Icon style={{ display: 'flex', alignItems: 'center' }}>
                                                        <svg width="12" height="12" viewBox="0 0 12 12" fill="none" xmlns="http://www.w3.org/2000/svg" aria-hidden="true">
                                                            <path d="M2.5 4.5L6 8L9.5 4.5" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round"/>
                                                        </svg>
                                                    </Select.Icon>
                                                </Select.Trigger>
                                                <Select.Portal>
                                                    <Select.Positioner className="select-positioner">
                                                        <Select.Popup className="select-popup">
                                                            <Select.Item className="select-item" value="">
                                                                <Select.ItemText>Lowest / Default</Select.ItemText>
                                                            </Select.Item>
                                                            <Select.Item className="select-item" value="lowest">
                                                                <Select.ItemText>Lowest Price</Select.ItemText>
                                                            </Select.Item>
                                                            <Select.Item className="select-item" value="highest">
                                                                <Select.ItemText>Highest Price</Select.ItemText>
                                                            </Select.Item>
                                                            <Select.Item className="select-item" value="none">
                                                                <Select.ItemText>None</Select.ItemText>
                                                            </Select.Item>
                                                        </Select.Popup>
                                                    </Select.Positioner>
                                                </Select.Portal>
                                            </Select.Root>
                                            <Field.Description>
                                                How to value exported solar credits. "Lowest" price of the day, "Highest" price of the day, or value them as nothing.
                                            </Field.Description>
                                        </Field.Root>
                                    )}
                                </div>
                            </>
                        )}

                        <div className="section-header">
                            <h3>Advanced Home Usage Settings</h3>
                        </div>
                        <div className="grid-strategy-grid">
                            <Field.Root className="form-group">
                                <Field.Label htmlFor="homeLoadPredictionStrategy">
                                    Home Load Prediction Strategy
                                    <HelpButton
                                        title="Home Load Prediction Strategy"
                                        description={
                                            <>
                                                <p>Controls how conservative RateRudder is when forecasting future household electricity consumption:</p>
                                                <ul>
                                                    <li><strong>Default (Responsive/Optimized):</strong> Optimizes for maximum financial savings based on historical averages.</li>
                                                    <li><strong>Conservative (High Protection):</strong> Over-predicts consumption to ensure higher battery reserves during heavy household usage.</li>
                                                </ul>
                                            </>
                                        }
                                    />
                                </Field.Label>
                                <Select.Root
                                    value={settings.homeLoadPredictionStrategy || 'default'}
                                    onValueChange={(value) => handleChange('homeLoadPredictionStrategy', value || 'default')}
                                >
                                    <Select.Trigger className="select-trigger" id="homeLoadPredictionStrategy" aria-label="Home Load Prediction Strategy">
                                        <Select.Value>
                                            {settings.homeLoadPredictionStrategy === 'conservative'
                                                ? 'Conservative (High Protection)'
                                                : 'Default (Responsive/Optimized)'}
                                        </Select.Value>
                                        <Select.Icon style={{ display: 'flex', alignItems: 'center' }}>
                                            <svg width="12" height="12" viewBox="0 0 12 12" fill="none" xmlns="http://www.w3.org/2000/svg" aria-hidden="true">
                                                <path d="M2.5 4.5L6 8L9.5 4.5" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round"/>
                                            </svg>
                                        </Select.Icon>
                                    </Select.Trigger>
                                    <Select.Portal>
                                        <Select.Positioner className="select-positioner">
                                            <Select.Popup className="select-popup">
                                                <Select.Item className="select-item" value="default">
                                                    <Select.ItemText>Default (Responsive/Optimized)</Select.ItemText>
                                                </Select.Item>
                                                <Select.Item className="select-item" value="conservative">
                                                    <Select.ItemText>Conservative (High Protection)</Select.ItemText>
                                                </Select.Item>
                                            </Select.Popup>
                                        </Select.Positioner>
                                    </Select.Portal>
                                </Select.Root>
                                <Field.Description>How conservative the system is when predicting future home load.</Field.Description>
                                {settings.homeLoadPredictionStrategy === 'conservative' && (
                                    <div className="warning-notice" style={{ marginTop: '0.5rem' }} data-testid="conservative-strategy-warning">
                                        Caution: Conservative mode will result in more grid charging and higher electricity costs, but reduces the chance of running out of battery during periodic higher usage.
                                    </div>
                                )}
                            </Field.Root>
                        </div>
                    </>
                )}

                <div className="submit-section">
                    {error && <div ref={submitErrorRef} className="error-message">{error}</div>}
                    {successMessage && <div className="success-message">{successMessage}</div>}
                    {!(editESS && maxStage > currentStage) && (
                        <button type="submit" className="save-button" disabled={isSaving}>
                            {isSaving && <span className="loading-spinner" aria-hidden="true"></span>}
                            {isSaving ? 'Saving...' : 'Save Settings'}
                        </button>
                    )}
                </div>
            </form>

            {isAppsFeatureEnabled && (
                <div className="settings-section" data-testid="connected-apps-section" style={{ marginTop: '2rem' }}>
                    <div className="section-header">
                        <h3>Connected Apps</h3>
                    </div>
                    <p className="section-description" style={{ marginBottom: '1rem' }}>
                        Give AI assistants read-only access to your battery, solar, rates, and savings.
                    </p>

                    <div className="connect-ai-cta-card">
                        <div className="connect-ai-cta-copy">
                            <div className="connect-ai-cta-title">Connect an AI Assistant</div>
                            <div className="connect-ai-cta-hint">
                                Get a ready-to-paste setup prompt for Claude, ChatGPT, Antigravity, Muse, Gemini, or other agents.
                            </div>
                        </div>
                        <Button
                            type="button"
                            className="btn btn-primary"
                            data-testid="open-connect-ai-btn"
                            onClick={() => setIsConnectAIDialogOpen(true)}
                        >
                            Connect AI &rarr;
                        </Button>
                    </div>

                    {appError && <div className="error-message" style={{ marginBottom: '1rem' }}>{appError}</div>}

                    {apps.length > 0 && (
                        <div className="connected-apps-group">
                            <div className="connected-apps-group-label">Active Connections</div>
                            <div className="connected-apps-list">
                                {apps.map(app => (
                                    <div
                                        key={app.id}
                                        data-testid={`app-row-${app.id}`}
                                        className="connected-app-row"
                                    >
                                        <div className="connected-app-meta">
                                            <div className="connected-app-header">
                                                <span className="connected-app-name">{app.name}</span>
                                                <span className="connected-app-badge">
                                                    {app.type === AppType.OAuth ? 'OAuth' : 'API Key'}
                                                </span>
                                                {app.clientDomain && (
                                                    <span className="connected-app-subtext">
                                                        {app.clientDomain}
                                                    </span>
                                                )}
                                            </div>
                                            {app.tsCreated && (
                                                <span className="connected-app-subtext">
                                                    Added {new Date(app.tsCreated).toLocaleDateString()}
                                                </span>
                                            )}
                                        </div>
                                        <Button
                                            type="button"
                                            className="text-button danger"
                                            onClick={() => handleRevokeApp(app.id)}
                                            aria-label={`Revoke ${app.name}`}
                                        >
                                            Revoke
                                        </Button>
                                    </div>
                                ))}
                            </div>
                        </div>
                    )}

                    <Collapsible.Root
                        open={isManualAppsOpen}
                        onOpenChange={setIsManualAppsOpen}
                        className="manual-apps-collapsible"
                        data-testid="manual-apps-collapsible"
                    >
                        <Collapsible.Trigger
                            type="button"
                            className="manual-apps-trigger"
                            data-testid="manual-apps-trigger"
                        >
                            <span className="manual-apps-chevron" aria-hidden="true">
                                {isManualAppsOpen ? '▾' : '▸'}
                            </span>
                            <span>Manual MCP URL &amp; API Keys</span>
                        </Collapsible.Trigger>
                        <Collapsible.Panel className="manual-apps-panel">
                            <div className="mcp-endpoint-box">
                                <div className="mcp-endpoint-label">Remote MCP Server URL</div>
                                <div className="mcp-endpoint-hint">
                                    Paste this URL into MCP-compatible AI assistants (such as Claude or ChatGPT) to connect via OAuth.
                                </div>
                                <div className="mcp-endpoint-row">
                                    <code data-testid="mcp-server-url" className="mcp-endpoint-code">
                                        {`${window.location.origin}/mcp`}
                                    </code>
                                    <Button
                                        type="button"
                                        className="btn btn-secondary"
                                        onClick={() => {
                                            void handleCopyText(`${window.location.origin}/mcp`, setCopiedMcpUrl);
                                        }}
                                    >
                                        {copiedMcpUrl ? 'Copied!' : 'Copy MCP URL'}
                                    </Button>
                                </div>
                            </div>

                            {createdToken && (
                                <div className="warning-notice" data-testid="created-app-token-banner" style={{ marginBottom: '1.25rem' }}>
                                    <div style={{ marginBottom: '0.75rem' }}>
                                        <strong>Save your new API key or summary URL now.</strong> You will only see them once and RateRudder cannot show them again. If you lose them, you will need to revoke this key and create a new one.
                                    </div>
                                    <div style={{ fontSize: '0.8rem', fontWeight: 600, marginBottom: '0.25rem' }}>API Key (Bearer token):</div>
                                    <div className="mcp-endpoint-row" style={{ marginBottom: '0.75rem' }}>
                                        <code
                                            data-testid="created-app-token"
                                            className="mcp-endpoint-code"
                                        >
                                            {createdToken}
                                        </code>
                                        <Button
                                            type="button"
                                            className="btn btn-secondary"
                                            onClick={() => {
                                                void handleCopyText(createdToken, setCopiedToken);
                                            }}
                                        >
                                            {copiedToken ? 'Copied!' : 'Copy'}
                                        </Button>
                                    </div>
                                    <div style={{ fontSize: '0.8rem', fontWeight: 600, marginBottom: '0.25rem' }}>Read-Only Summary URL (for web-fetch agents):</div>
                                    <div className="mcp-endpoint-row">
                                        <code
                                            data-testid="created-app-summary-url"
                                            className="mcp-endpoint-code"
                                        >
                                            {`${window.location.origin}/api/agent/summary?token=${encodeURIComponent(createdToken)}`}
                                        </code>
                                        <Button
                                            type="button"
                                            className="btn btn-secondary"
                                            onClick={() => {
                                                const summaryUrl = `${window.location.origin}/api/agent/summary?token=${encodeURIComponent(createdToken)}`;
                                                void handleCopyText(summaryUrl, setCopiedSummaryUrl);
                                            }}
                                        >
                                            {copiedSummaryUrl ? 'Copied!' : 'Copy URL'}
                                        </Button>
                                    </div>
                                </div>
                            )}

                            <div className="manual-app-create-row">
                                <Field.Root className="form-group compact manual-app-name-field">
                                    <Field.Label htmlFor="newAppName">New API Key Name</Field.Label>
                                    <Input
                                        id="newAppName"
                                        type="text"
                                        placeholder="e.g. Custom Script"
                                        maxLength={50}
                                        value={newAppName}
                                        onChange={(e) => setNewAppName(e.target.value)}
                                    />
                                </Field.Root>
                                <Button
                                    type="button"
                                    className="btn btn-secondary"
                                    disabled={isCreatingApp || !newAppName.trim()}
                                    onClick={handleCreateApp}
                                >
                                    {isCreatingApp ? 'Creating...' : 'Create API Key'}
                                </Button>
                            </div>
                        </Collapsible.Panel>
                    </Collapsible.Root>

                    {isConnectAIDialogOpen && (
                        <Suspense fallback={null}>
                            <ConnectAIDialog
                                open={isConnectAIDialogOpen}
                                onOpenChange={setIsConnectAIDialogOpen}
                                apps={apps}
                                onCreateApp={handleCreateAppWithName}
                            />
                        </Suspense>
                    )}
                </div>
            )}

            {/* Pause Automation Section right above Danger Zone */}
            <div className="settings-section" data-testid="pause-section" style={{ marginTop: '2rem' }}>
                <div className="section-header">
                    <h3>Pause Automation</h3>
                </div>
                <div className="pause-section-content" style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '1rem', flexWrap: 'wrap' }}>
                    <p className="section-description" style={{ margin: 0, flex: 1 }}>
                        {settings.pause
                            ? "Automation is currently paused. The system will continue monitoring but will not change battery or solar modes."
                            : "If enabled, stop changing states but continue monitoring."}
                    </p>
                    <button
                        type="button"
                        className={`btn ${settings.pause ? 'btn-primary' : 'btn-secondary'}`}
                        id="pauseAutomationBtn"
                        onClick={handleTogglePause}
                        disabled={isSaving}
                        style={{ minWidth: '100px' }}
                    >
                        {settings.pause ? 'Resume' : 'Pause'}
                    </button>
                </div>
            </div>

            <div className="settings-section delete-site-section" data-testid="delete-section">
                <div className="section-header">
                    <h3>Danger Zone</h3>
                </div>
                <div className="danger-zone-content">
                    <p className="section-description">Deleting this site will stop all automation and delete all associated data permanently.</p>
                    <Dialog.Root open={isDeleteDialogOpen} onOpenChange={setIsDeleteDialogOpen}>
                        <Dialog.Trigger className="btn btn-danger" type="button">
                            Delete Site
                        </Dialog.Trigger>
                        <Dialog.Portal>
                            <Dialog.Backdrop className="dialog-backdrop" />
                            <Dialog.Popup className="dialog-popup">
                                <Dialog.Title className="dialog-title">Delete Site</Dialog.Title>
                                <Dialog.Description className="dialog-description">
                                    Are you sure you want to delete this site? All of the data is irrecoverable and your automation will stop.
                                </Dialog.Description>

                                <div className="delete-account-wrapper">
                                    <Field.Root className={`form-group switch-group compact ${!isLastSite ? 'disabled' : ''}`}>
                                        <div className="switch-row" title={!isLastSite ? "All sites must be deleted first" : undefined}>
                                            <Switch.Root
                                                id="deleteAccount"
                                                checked={deleteAccountChecked}
                                                onCheckedChange={setDeleteAccountChecked}
                                                disabled={!isLastSite}
                                                className="switch-root"
                                            >
                                                <Switch.Thumb className="switch-thumb" />
                                            </Switch.Root>
                                            <Field.Label htmlFor="deleteAccount" style={{ cursor: isLastSite ? 'pointer' : 'not-allowed' }}>
                                                Delete Account
                                            </Field.Label>
                                        </div>
                                        <Field.Description>
                                            {!isLastSite
                                                ? "All sites must be deleted first."
                                                : "Also completely delete your user account."}
                                        </Field.Description>
                                    </Field.Root>
                                </div>

                                {deleteError && <div className="delete-dialog-error">{deleteError}</div>}

                                <div className="delete-dialog-buttons">
                                    <Dialog.Close className="btn btn-secondary" type="button" disabled={isDeleting}>
                                        Cancel
                                    </Dialog.Close>
                                    <button
                                        type="button"
                                        className="btn btn-danger"
                                        onClick={handleConfirmDelete}
                                        disabled={isDeleting}
                                    >
                                        {isDeleting && <span className="loading-spinner" aria-hidden="true" style={{ marginRight: '0.5rem' }}></span>}
                                        {isDeleting ? 'Deleting...' : 'Delete'}
                                    </button>
                                </div>
                            </Dialog.Popup>
                        </Dialog.Portal>
                    </Dialog.Root>
                </div>
            </div>

            {isDirty && !isInWizard && (
                <div
                    ref={unsavedBarRef}
                    className={`unsaved-changes-bar${error ? ' has-error' : ''}`}
                    data-testid="unsaved-changes-bar"
                >
                    <div className="unsaved-changes-content">
                        <div className="unsaved-changes-status">
                            <div className="unsaved-changes-text">
                                <span className="unsaved-dot" aria-hidden="true" />
                                <span>You have unsaved changes</span>
                            </div>
                            {error && (
                                <div className="unsaved-changes-error" role="alert" data-testid="unsaved-bar-error">
                                    {error}
                                </div>
                            )}
                        </div>
                        <div className="unsaved-changes-actions">
                            <button
                                type="button"
                                className="btn btn-secondary"
                                disabled={isSaving}
                                onClick={handleDiscard}
                            >
                                Discard
                            </button>
                            <button
                                type="submit"
                                form="settings-form"
                                className="btn btn-primary"
                                disabled={isSaving}
                            >
                                {isSaving && <span className="loading-spinner" aria-hidden="true" style={{ marginRight: '0.5rem' }}></span>}
                                {isSaving ? 'Saving...' : 'Save Changes'}
                            </button>
                        </div>
                    </div>
                </div>
            )}

            {renderGridSettingsModal()}
        </div>
    );
};
export default Settings;
