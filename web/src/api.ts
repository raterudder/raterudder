import { extractError, extractErrorWithBody, fetchSettings, fetchAuthStatus, login, logout } from './apiCore';
export { fetchSettings, fetchAuthStatus, login, logout };

export interface SystemAlarm {
    name: string;
    description: string;
    timestamp: string;
    code: string;
}

export interface SystemStorm {
    description: string;
    tsStart: string;
    tsEnd: string;
}

export interface VPPEvent {
    description: string;
    tsStart: string;
    tsEnd: string;
    vppSoc: number;
    optOut: boolean;
    mandatory: boolean;
    dollarsPerKWH?: number;
}

export interface SystemStatus {
    timestamp?: string;
    timeLocation?: string;
    batterySOC?: number;
    batteryKW?: number;
    batteryCapacityKWH?: number;
    maxBatteryChargeKW?: number;
    maxBatteryDischargeKW?: number;
    maxGridImportKW?: number;
    maxGridExportKW?: number;
    solarKW?: number;
    gridKW?: number;
    homeKW?: number;
    elevatedMinBatterySOC?: boolean;
    batteryAboveMinSOC?: boolean;
    emergencyMode?: boolean;
    gridUnavailable?: boolean;
    batteryChargingDisabled?: boolean;
    alarms?: SystemAlarm[];
    storms?: SystemStorm[];
    vppActive?: boolean;
    vppKW?: number;
    vppSOC?: number;
    vppEvents?: VPPEvent[];
    managedTouMode?: boolean;
    batteryHeating?: boolean;
    batteryUnderTemp?: boolean;
    dcCoupled?: boolean;
}

export const ActionReason = {
    AlwaysChargeBelowThreshold: 'alwaysChargeBelowThreshold',
    MissingBattery: 'missingBattery',
    DeficitCharge: 'deficitCharge',
    ArbitrageChargeExport: 'arbitrageChargeExport',
    ArbitrageChargeSave: 'arbitrageChargeSave',
    DischargeBeforeCapacity: 'dischargeBeforeCapacity',
    DeficitSaveForPeak: 'deficitSaveForPeak',
    DischargeAtPeak: 'dischargeAtPeak',
    ArbitrageSave: 'dischargeAtPeak',
    SufficientBattery: 'sufficientBattery',
    SufficientBatteryTillCharge: 'sufficientBatteryTillCharge',
    EmergencyMode: 'emergencyMode',
    HasAlarms: 'hasAlarms',
    GridUnavailable: 'gridUnavailable',
    WaitingToCharge: 'waitingToCharge',
    PreventSolarCurtailment: 'preventSolarCurtailment',
    HoldSimilarPrice: 'holdSimilarPrice',
    BatteryAtReserve: 'batteryAtReserve',
    VPPActive: 'vppActive',
    VPPPrep: 'vppPrep',
    EVChargingStandby: 'evChargingStandby',
    ArbitrageHoldExport: 'arbitrageHoldExport',
    ArbitrageHoldSave: 'arbitrageHoldSave',
    DirectExport: 'directExport',
    // deprecated - but we don't delete them because old actions still have them
    DeficitSave: 'deficitSave',
    ArbitrageCharge: 'arbitrageCharge',
    ArbitrageHold: 'arbitrageHold',
} as const;

export type ActionReason = typeof ActionReason[keyof typeof ActionReason];

export interface PriceInfo {
    provider?: string;
    tsStart: string;
    tsEnd: string;
    dollarsPerKWH: number;
    gridUseDollarsPerKWH?: number; // delivery adder; true grid charge cost = dollarsPerKWH + (gridUseDollarsPerKWH ?? 0)
    generationCreditDollarsPerKWH?: number;
    separateGenerationCredit?: boolean;
    batteryGenerationCreditDollarsPerKWH?: number;
    separateBatteryGenerationCredit?: boolean;
    buyAllSellAll?: boolean;
    generationAdjustmentDollarsPerKWH?: number;
    periodName?: string;
}

export interface SimulationParams {
    clippingCapKWH: number;
    panelAzimuth: number;
    panelTilt: number;
    averageSolarEfficiency: number;
    detectedShift?: string;
    batteryDischargeEfficiency?: number;
    batteryChargeEfficiency?: number;
    batteryDischargeFixedKW?: number;
    batteryHeaterTriggerTempC?: number;
    batteryHeaterPowerKW?: number;
}

export interface Action {
    timestamp: string;
    systemTimestamp?: string;
    location?: string;
    batteryMode: BatteryMode;
    solarMode: SolarMode;
    targetBatteryMode?: BatteryMode;
    targetSolarMode?: SolarMode;
    chargeToSoc?: number;
    reserveSOC?: number;
    reason?: ActionReason;
    description: string;
    currentPrice?: PriceInfo;
    futurePrice?: PriceInfo;
    deficitAt?: string;
    hitBufferedDeficitAt?: string;
    hitThresholdDeficitAt?: string;
    capacityAt?: string;
    strategyBenefitDollars?: number;
    systemStatus?: SystemStatus;
    dryRun?: boolean;
    fault?: boolean;
    failed?: boolean;
    paused?: boolean;
    error?: string;
    simulationParams?: SimulationParams;
    recentHomeUsageKWH?: number;
    q3HomeUsageKWH?: number;
    recentHomeUsageAbnormal?: boolean;
    plan?: Plan;
}

export const BatteryMode = {
    NoChange: 0,
    Standby: 1,
    ChargeAny: 2,
    Load: -1,
    Export: -2,
} as const;

export type BatteryMode = typeof BatteryMode[keyof typeof BatteryMode];

export const SolarMode = {
    NoChange: 0,
    NoExport: 1,
    Any: 2,
    Export: 3,
} as const;

export type SolarMode = typeof SolarMode[keyof typeof SolarMode];

export interface PlanPeriod {
    tsStart: string;
    tsEnd: string;
    durationHours: number;
    importDollars: number;
    exportDollars?: number;
    batteryMode: BatteryMode;
    solarMode: SolarMode;
    reason: ActionReason;
    startSoc: number;
    endSoc: number;
    reserveSOC?: number;
    loadKWH?: number;
    solarKWH?: number;
    gridImportKWH?: number;
    gridExportKWH?: number;
    costDollars?: number;
}

export type PlanNoteKind =
    | 'skippedPeakCharge'
    | 'solarExpectedForPeak'
    | 'skippedBatteryExport'
    | 'partialPeakCharge'
    | 'skippedSolarExport';

export type PlanNoteCause =
    | 'efficiency'
    | 'wear'
    | 'margin'
    | 'neededForLoad'
    | 'lowSolar'
    | 'deferredExport';

export interface PlanNote {
    kind: PlanNoteKind;
    cause?: PlanNoteCause;
    windowStart?: string;
    windowEnd?: string;
    targetSoc?: number;
    summary?: string;
    description?: string;
}

export interface Plan {
    tsCreated: string;
    horizonHours: number;
    totalProjectedCost?: number;
    totalExportCredits?: number;
    netEconomicBenefit?: number;
    periods?: PlanPeriod[];
    note?: PlanNote;
}

export const fetchActions = async (start: Date, end: Date, siteID?: string): Promise<Action[]|null> => {
    const startStr = start.toISOString();
    const endStr = end.toISOString();
    const query = new URLSearchParams({
        start: startStr,
        end: endStr,
    });
    if (siteID) {
        query.append('siteID', siteID);
    }
    const response = await fetch(`/api/history/actions?${query.toString()}`);
    if (!response.ok) {
        throw new Error(await extractError(response, 'Failed to fetch actions'));
    }
    return response.json();
};

export interface SavingsStats {
    timestamp: string;
    endTimestamp?: string;
    cost: number;
    credit: number;
    batterySavings: number;
    solarSavings: number;
    avoidedCost: number;
    chargingCost: number;
    solarGenerated: number;
    gridImported: number;
    gridExported: number;
    homeUsed: number;
    batteryUsed: number;
    totalSavingsDollars?: number;
    solarAndBatterySavingsDollars?: number;
    rateRudderSavingsDollars?: number;
    selfConsumptionCostDollars?: number;
    selfConsumptionCreditDollars?: number;
    gridOnlyCostDollars?: number;
    storedEnergyValueDollars?: number;
    estimated?: boolean;
}

export interface UtilityRateOptions {
    rateClass?: string;
    variableDeliveryRate?: boolean;
    netMeteringCredits?: boolean;
    netMeteringScheme?: string;
    peakPeriodOption?: string;
    generationRate?: string;
    location?: string;
    evCredit?: boolean;
    vppProgram?: string;
    applicationYear?: string;
    [key: string]: string | number | boolean | undefined;
}

export interface UtilityOptionChoice {
    value: string;
    name: string;
}

export type UtilityOptionType = 'select' | 'switch';

export interface UtilityRateOption {
    field: string;
    name: string;
    type: UtilityOptionType;
    description?: string;
    choices?: UtilityOptionChoice[];
    default?: string | number | boolean;
    hidden?: boolean;
    dependsOn?: Record<string, (string | number | boolean)[]>;
}

export interface UtilityProviderInfo {
  id: string;
  name: string;
  ratesNotice?: string;
  rates?: UtilityRateInfo[];
  hidden?: boolean;
}

export interface UtilityRateInfo {
  id: string;
  name: string;
  options?: UtilityRateOption[];
}

export interface ESSCredentialFieldChoice {
    value: string;
    name: string;
}

export type ESSCredentialFieldType = 'select' | 'string' | 'password';

export interface ESSCredentialField {
  field: string;
  name: string;
  type: ESSCredentialFieldType;
  required: boolean;
  description?: string;
  choices?: ESSCredentialFieldChoice[];
  default?: string | number | boolean;
  stage?: number;
  hidden?: boolean;
  oneTime?: boolean;
}

export interface ESSProviderInfo {
  id: string;
  name: string;
  credentials?: ESSCredentialField[];
  oAuthURLs?: Record<string, string>;
  oAuthKey?: ESSCredentialField;
  hidden?: boolean;
}

export interface SiteLocation {
    postalCode?: string;
    latitude?: number;
    longitude?: number;
    city?: string;
    countryCode?: string;
    elevation?: number;
}

export interface ESSAuthStatus {
    consecutiveFailures?: number;
    lastAttempt?: string;
    consecutiveSetFailures?: number;
    consecutiveUserFailures?: number;
    lastUserAttempt?: string;
}

export interface Settings {
    dryRun: boolean;
    pause: boolean;
    countryCode: string;
    postalCode: string;
    location?: SiteLocation;
    release: string;
    minArbitrageDifferenceDollarsPerKWH: number;
    minBatteryExportDifferenceDollarsPerKWH?: number;
    minBatterySOC: number;
    minBatterySOCPeriods?: MinBatterySOCPeriod[];
    evChargingStandby?: boolean;
    customGridSettings?: boolean;
    manageTOUSchedules?: boolean;
    gridChargeBatteries: boolean;
    gridExportSolar: boolean;
    gridExportBatteries: boolean;
    solarTrendRatioMax: number;
    solarBellCurveMultiplier: number;
    solarNetMeteringCreditsValue: string;
    utilityProvider: string;
    utilityRate: string;
    utilityRateOptions: UtilityRateOptions;
    ess: string;
    essTimeZone?: string;
    hasCredentials: {
        [key: string]: boolean;
    };
    features?: Record<string, boolean>;
    utilitySettingsWarning?: {
        message: string;
    };
    notifications?: Record<string, UserNotificationSettings>;
    essAuthStatus?: ESSAuthStatus;
    updateGroup?: number;
    homeLoadPredictionStrategy?: string;
    optimizationProfile?: string;
}

export interface UtilityHourPeriod {
    hourStart: number;
    minuteStart?: number;
    hourEnd: number;
    minuteEnd?: number;
}

export interface TimePeriod {
    name?: string;
    start?: string;
    end?: string;
    hours?: UtilityHourPeriod[];
    daysOfTheWeek?: number[];
    hoursNot?: boolean;
    specificDates?: string[];
    specificDatesNot?: boolean;
}

export interface MinBatterySOCPeriod extends TimePeriod {
    minBatterySOC: number;
    utilityPeriodName?: string;
}

export const fetchUtilityPeriods = async (
    siteID?: string,
    utilityProvider?: string,
    utilityRate?: string,
    utilityRateOptions?: Record<string, unknown>
): Promise<TimePeriod[] | null> => {
    const query = new URLSearchParams();
    if (siteID) {
        query.append('siteID', siteID);
    }
    if (utilityProvider !== undefined) {
        query.append('utilityProvider', utilityProvider);
    }
    if (utilityRate !== undefined) {
        query.append('utilityRate', utilityRate);
    }
    if (utilityRateOptions !== undefined) {
        query.append('utilityRateOptions', JSON.stringify(utilityRateOptions));
    }
    const response = await fetch(`/api/utility/periods${query.toString() ? `?${query.toString()}` : ''}`);
    if (!response.ok) {
        throw new Error(await extractError(response, 'Failed to fetch utility periods'));
    }
    return response.json();
};

export type CredentialsPayload = Record<string, Record<string, string | number | boolean | undefined>>;

export class UpdateSettingsError extends Error {
    credentialsSaved: boolean;

    constructor(message: string, credentialsSaved = false) {
        super(message);
        this.name = 'UpdateSettingsError';
        this.credentialsSaved = credentialsSaved;
    }
}

export const updateSettings = async (settings: Settings, siteID?: string, credentials?: CredentialsPayload, stageToken?: string): Promise<void> => {
    const payload: Settings & { siteID?: string; credentials?: CredentialsPayload; stageToken?: string } = {
        ...settings,
        siteID: siteID,
    };

    if (siteID) {
        payload.siteID = siteID;
    }

    if (credentials) {
        payload.credentials = credentials;
    }

    if (stageToken) {
        payload.stageToken = stageToken;
    }

    const response = await fetch('/api/settings', {
        method: 'POST',
        headers: {
            'Content-Type': 'application/json',
        },
        body: JSON.stringify(payload),
    });
    if (!response.ok) {
        const { message, body } = await extractErrorWithBody(response, 'Failed to update settings');
        throw new UpdateSettingsError(message, Boolean(body?.credentialsSaved));
    }
};

export interface Site {
    id: string;
}

export interface UserSite extends Site {
    name: string;
}

export interface AuthStatus {
    loggedIn: boolean;
    userID?: string;
    email: string;
    authRequired: boolean;
    clientIDs: Record<string, string>;
    sites?: UserSite[];
    termsAccepted?: boolean;
}

export const acceptTerms = async (): Promise<void> => {
    const response = await fetch('/api/auth/acceptTerms', {
        method: 'POST',
        headers: {
            'Content-Type': 'application/json',
        },
    });
    if (!response.ok) {
        throw new Error(await extractError(response, 'Failed to accept terms'));
    }
};

export const deleteSite = async (siteID: string): Promise<void> => {
    const response = await fetch('/api/delete/site', {
        method: 'POST',
        headers: {
            'Content-Type': 'application/json',
        },
        body: JSON.stringify({ siteID }),
    });
    if (!response.ok) {
        throw new Error(await extractError(response, 'Failed to delete site'));
    }
};

export const deleteUser = async (): Promise<void> => {
    const response = await fetch('/api/delete/user', {
        method: 'POST',
        headers: {
            'Content-Type': 'application/json',
        },
    });
    if (!response.ok) {
        throw new Error(await extractError(response, 'Failed to delete user'));
    }
};

export interface AdminSite extends Site {
    lastAction?: Action;
    alias?: string;
    features?: Record<string, boolean>;
}

export interface FeatureCriteria {
    siteIDs?: string[];
    sitePercent?: number;
    value: boolean;
}

export interface AdminFeatureFlag {
    name: string;
    defaultValue: boolean;
    criteria?: FeatureCriteria[];
}

export const listFeatures = async (): Promise<AdminFeatureFlag[]> => {
    const response = await fetch('/api/list/features', {
        method: 'GET',
    });
    if (!response.ok) {
        throw new Error(await extractError(response, 'Failed to list feature flags'));
    }
    return response.json();
};

export const updateFeatures = async (features: Record<string, FeatureCriteria[]>): Promise<void> => {
    const response = await fetch('/api/features', {
        method: 'POST',
        headers: {
            'Content-Type': 'application/json',
        },
        body: JSON.stringify({ features }),
    });
    if (!response.ok) {
        throw new Error(await extractError(response, 'Failed to update feature flags'));
    }
};

export const listSites = async (): Promise<AdminSite[]> => {
    const response = await fetch('/api/list/sites', {
        method: 'GET',
    });
    if (!response.ok) {
        throw new Error(await extractError(response, 'Failed to list sites'));
    }
    return response.json();
};

export const setSiteAlias = async (siteID: string, alias: string): Promise<void> => {
    const response = await fetch('/api/site/alias', {
        method: 'POST',
        headers: {
            'Content-Type': 'application/json',
        },
        body: JSON.stringify({ siteID, alias }),
    });
    if (!response.ok) {
        throw new Error(await extractError(response, 'Failed to update site alias'));
    }
};

export const listUserSites = async (): Promise<UserSite[]> => {
    const response = await fetch('/api/list/userSites', {
        method: 'GET',
    });
    if (!response.ok) {
        throw new Error(await extractError(response, 'Failed to list user sites'));
    }
    return response.json();
};

export const fetchModeling = async (siteID?: string, regeneratePlan?: boolean): Promise<ForecastResponse> => {
    const query = new URLSearchParams();
    if (siteID) {
        query.append('siteID', siteID);
    }
    if (regeneratePlan) {
        query.append('regeneratePlan', 'true');
    }
    const response = await fetch(`/api/forecast?${query.toString()}`);
    if (!response.ok) {
        throw new Error(await extractError(response, 'Failed to fetch modeling data'));
    }
    return response.json();
};

export const joinSite = async (joinSiteID: string, inviteCode: string, name: string): Promise<string> => {
    const response = await fetch('/api/join', {
        method: 'POST',
        headers: {
            'Content-Type': 'application/json',
        },
        body: JSON.stringify({ joinSiteID, inviteCode, name }),
    });
    if (!response.ok) {
        throw new Error(await extractError(response, 'Failed to join site'));
    }
    const data = await response.json();
    return data.siteID;
};

export const createSite = async (name: string): Promise<string> => {
    const response = await fetch('/api/join', {
        method: 'POST',
        headers: {
            'Content-Type': 'application/json',
        },
        body: JSON.stringify({ create: true, name }),
    });
    if (!response.ok) {
        throw new Error(await extractError(response, 'Failed to create site'));
    }
    const data = await response.json();
    return data.siteID;
};

export const fetchUtilities = async (siteID?: string): Promise<UtilityProviderInfo[]> => {
    const query = new URLSearchParams();
    if (siteID) {
        query.append('siteID', siteID);
    }
    const response = await fetch(`/api/list/utilities?${query.toString()}`);
    if (!response.ok) {
        throw new Error(await extractError(response, 'Failed to fetch utilities'));
    }
    return response.json();
};

export const fetchESSList = async (siteID?: string): Promise<ESSProviderInfo[]> => {
    const query = new URLSearchParams();
    if (siteID) {
        query.append('siteID', siteID);
    }
    const response = await fetch(`/api/list/ess?${query.toString()}`);
    if (!response.ok) {
        throw new Error(await extractError(response, 'Failed to fetch ESS systems'));
    }
    return response.json();
};

export interface Feedback {
    id: string;
    sentiment: string;
    comment: string;
    siteID: string;
    userID: string;
    extra: Record<string, string>;
    timestamp: string;
}

export async function submitFeedback(siteID: string, sentiment: string, comment: string, extra: Record<string, string>): Promise<void> {
    const response = await fetch('/api/feedback', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ siteID, sentiment, comment, extra })
    });
    if (!response.ok) {
        throw new Error(await extractError(response, 'Failed to submit feedback'));
    }
}

export async function listFeedback(limit?: number, lastFeedbackID?: string): Promise<Feedback[]> {
    let url = '/api/list/feedback?';
    if (limit !== undefined) {
        url += `limit=${limit}&`;
    }
    if (lastFeedbackID) {
        url += `lastFeedbackID=${lastFeedbackID}`;
    }
    const response = await fetch(url);
    if (!response.ok) {
        throw new Error(await extractError(response, 'Failed to fetch feedback'));
    }
    return response.json();
}

export interface InterestSubmission {
    email: string;
    utility: string;
    battery: string;
    utilityProviderName: string;
    state: string;
    planName: string;
    batteryName: string;
    comments: string;
    timestamp: string;
}

export async function submitInterest(submission: Omit<InterestSubmission, 'email' | 'timestamp'>): Promise<void> {
    const response = await fetch('/api/interest', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(submission)
    });
    if (!response.ok) {
        throw new Error(await extractError(response, 'Failed to submit interest'));
    }
}

export async function listInterest(limit?: number): Promise<InterestSubmission[]> {
    let url = '/api/list/interest?';
    if (limit !== undefined) {
        url += `limit=${limit}`;
    }
    const response = await fetch(url);
    if (!response.ok) {
        throw new Error(await extractError(response, 'Failed to fetch interest submissions'));
    }
    return response.json();
}

export interface EnergyHistoryRes {
    tsHourStart: string;
    avgBatterySOC: number;
    solarKWH: number;
    homeLoadKWH?: number;
}

export interface PriceHistoryRes {
    tsHourStart: string;
    dollarsPerKWH: number;
    gridUseDollarsPerKWH: number;
    exportDollarsPerKWH?: number;
}

export interface WeatherRes {
    tsHourStart: string;
    irradiance?: number;
    temperatureC?: number;
    snowfallCM?: number;
    improvedSolarGeneration?: number;
    improvedHomeLoad?: number;
    snowDepthCM?: number;
    tempFactor?: number;
    snowFactor?: number;
}

export interface ForecastResponse {
    plan?: Plan;
    latestAction?: Action;
    energyHistory?: EnergyHistoryRes[];
    priceHistory?: PriceHistoryRes[];
    futurePrices?: PriceHistoryRes[];
    updated?: string;
}
export interface EnergyStats {
    tsHourStart: string;
    timeLocation?: string;
    minBatterySOC: number;
    maxBatterySOC: number;
    batteryChargedKWH: number;
    batteryUsedKWH: number;
    solarKWH: number;
    homeKWH: number;
    gridExportKWH: number;
    gridImportKWH: number;
    vppExportKWH?: number;
    batteryToHomeKWH: number;
    solarToHomeKWH: number;
    solarToBatteryKWH: number;
    solarToGridKWH: number;
    batteryToGridKWH: number;
    alarms?: SystemAlarm[];
    hadBatteryHeating?: boolean;
    hadBatteryUnderTemp?: boolean;
    preHeatStallMinutes?: number;
    hadVppActive?: boolean;
    hadGridUnavailable?: boolean;
    hadEmergencyMode?: boolean;
    hadSolarNoExport?: boolean;
}

export interface HistoryEnergyResponse {
    energy: EnergyStats[];
    weather: WeatherRes[];
}

export const fetchHistoryEnergy = async (date: Date, siteID?: string): Promise<HistoryEnergyResponse> => {
    const year = date.getFullYear();
    const month = String(date.getMonth() + 1).padStart(2, '0');
    const day = String(date.getDate()).padStart(2, '0');
    const dateStr = `${year}-${month}-${day}`;

    const query = new URLSearchParams({
        date: dateStr,
    });
    if (siteID) {
        query.append('siteID', siteID);
    }
    const response = await fetch(`/api/history/energy?${query.toString()}`);
    if (!response.ok) {
        throw new Error(await extractError(response, 'Failed to fetch energy history'));
    }
    return response.json();
};

export interface ESSStageResponse {
    success: boolean;
    stageToken?: string;
}

export const submitESSStage = async (ess: string, credentials: Record<string, unknown>, siteID?: string, stageToken?: string): Promise<ESSStageResponse> => {
    const payload: { ess: string; credentials: Record<string, Record<string, unknown>>; siteID?: string; stageToken?: string } = {
        ess,
        credentials: {
            [ess]: credentials,
        },
    };
    if (siteID) {
        payload.siteID = siteID;
    }
    if (stageToken) {
        payload.stageToken = stageToken;
    }
    const response = await fetch('/api/ess/stage', {
        method: 'POST',
        headers: {
            'Content-Type': 'application/json',
        },
        body: JSON.stringify(payload),
    });
    if (!response.ok) {
        throw new Error(await extractError(response, 'Failed to trigger next stage'));
    }
    return response.json();
};

interface SavingsPeriod {
    start: Date;
    end: Date;
}

export interface ActionsAndSavingsResponse {
    actions: Action[];
    savings: SavingsStats;
    savingsPeriods?: SavingsStats[];
}

export const fetchActionsAndSavings = async (
    start: Date,
    end: Date,
    siteID?: string,
    options?: {
        savingsPeriods?: SavingsPeriod[];
    }
): Promise<ActionsAndSavingsResponse> => {
    const startStr = start.toISOString();
    const endStr = end.toISOString();
    const query = new URLSearchParams({
        start: startStr,
        end: endStr,
    });
    if (siteID) {
        query.append('siteID', siteID);
    }
    if (options?.savingsPeriods && options.savingsPeriods.length > 0) {
        const periodsParam = options.savingsPeriods
            .map(p => `${p.start.toISOString()},${p.end.toISOString()}`)
            .join(';');
        query.append('savingsPeriods', periodsParam);
    }
    const response = await fetch(`/api/history/actionsAndSavings?${query.toString()}`);
    if (!response.ok) {
        throw new Error(await extractError(response, 'Failed to fetch actions and savings'));
    }
    return response.json();
};

export type MorningSummaryFlavor = 'metrics_heavy' | 'home_planner' | 'executive' | 'pilot';
export type EveningSummaryFlavor = 'metrics_heavy' | 'home_planner' | 'executive' | 'pilot';
export type AnomalyAlertSensitivity = '' | 'disabled' | 'low' | 'medium' | 'high';
export type AlertSensitivity = 'disabled' | 'low' | 'medium' | 'high';

export interface UserNotificationSettings {
    allAlertSensitivity?: AlertSensitivity | '';
    morningSummaryEnabled: boolean;
    morningSummaryHour: number;
    morningSummaryFlavor: MorningSummaryFlavor;
    eveningSummaryEnabled?: boolean;
    eveningSummaryHour?: number;
    eveningSummaryFlavor?: EveningSummaryFlavor;
    gridOutageAlert?: boolean;
    priceSpikeAlert?: AnomalyAlertSensitivity;
    solarUnderproductionAlert?: AnomalyAlertSensitivity;
    highHomeLoadAlert?: AnomalyAlertSensitivity;
    vppDispatchAlert?: boolean;
    quietPeriods?: TimePeriod[];
}

export const MAX_PUSH_SUBSCRIPTIONS = 10;

export interface PushSubscriptionKeys {
    p256dh: string;
    auth: string;
}

export interface PushSubscription {
    id?: string;
    endpoint: string;
    keys: PushSubscriptionKeys;
    userAgent?: string;
    appType?: string;
    tsCreated?: string;
}

export interface NotificationSubscriptionsResponse {
    subscriptions: PushSubscription[];
    notificationsEnabled: boolean;
}

export const fetchNotificationSubscriptions = async (): Promise<NotificationSubscriptionsResponse> => {
    const response = await fetch('/api/notifications/subscriptions');
    if (!response.ok) {
        throw new Error(await extractError(response, 'Failed to fetch notification subscriptions'));
    }
    return response.json();
};

export const fetchVAPIDPublicKey = async (): Promise<ArrayBuffer> => {
    const response = await fetch('/api/notifications/vapidPublicKey');
    if (!response.ok) {
        throw new Error(await extractError(response, 'Failed to fetch VAPID public key'));
    }
    return await response.arrayBuffer();
};

export const subscribePushNotification = async (subscription: PushSubscription, sendTest: boolean = false): Promise<void> => {
    const response = await fetch('/api/notifications/subscribe', {
        method: 'POST',
        headers: {
            'Content-Type': 'application/json',
        },
        body: JSON.stringify({ subscription, sendTest }),
    });
    if (!response.ok) {
        throw new Error(await extractError(response, 'Failed to register push subscription'));
    }
};

export const unsubscribePushNotification = async (endpoint: string): Promise<void> => {
    const response = await fetch('/api/notifications/unsubscribe', {
        method: 'POST',
        headers: {
            'Content-Type': 'application/json',
        },
        body: JSON.stringify({ endpoint }),
    });
    if (!response.ok) {
        throw new Error(await extractError(response, 'Failed to remove push subscription'));
    }
};

export const updateNotificationSettings = async (siteID: string, settings: UserNotificationSettings): Promise<void> => {
    const response = await fetch('/api/settings/notifications', {
        method: 'POST',
        headers: {
            'Content-Type': 'application/json',
        },
        body: JSON.stringify({ siteID, settings }),
    });
    if (!response.ok) {
        throw new Error(await extractError(response, 'Failed to update notification settings'));
    }
};

export const AppType = {
    APIKey: 1,
    OAuth: 2,
} as const;

export type AppType = typeof AppType[keyof typeof AppType];

export interface UserApp {
    id: string;
    name: string;
    clientDomain?: string;
    type: AppType;
    siteID: string;
    tsCreated: string;
}

export interface CreateAppResponse {
    app: UserApp;
    token: string;
}

export const fetchApps = async (siteID: string): Promise<UserApp[]> => {
    const query = new URLSearchParams({ siteID });
    const response = await fetch(`/api/apps?${query.toString()}`);
    if (response.status === 501) {
        return [];
    }
    if (!response.ok) {
        throw new Error(await extractError(response, 'Failed to fetch connected apps'));
    }
    const data: { apps?: UserApp[] } = await response.json();
    return data.apps || [];
};

export const createApp = async (siteID: string, name: string): Promise<CreateAppResponse> => {
    const response = await fetch('/api/apps/new', {
        method: 'POST',
        headers: {
            'Content-Type': 'application/json',
        },
        body: JSON.stringify({ siteID, name }),
    });
    if (!response.ok) {
        throw new Error(await extractError(response, 'Failed to create API key'));
    }
    return response.json();
};

export const revokeApp = async (siteID: string, id: string): Promise<void> => {
    const response = await fetch('/api/apps/revoke', {
        method: 'POST',
        headers: {
            'Content-Type': 'application/json',
        },
        body: JSON.stringify({ siteID, id }),
    });
    if (!response.ok) {
        throw new Error(await extractError(response, 'Failed to revoke app'));
    }
};

export interface OAuthClientInfo {
    clientName: string;
    redirectURI: string;
    clientDomain?: string;
    verified: boolean;
}

export const fetchOAuthClientInfo = async (params: {
    clientID: string;
    redirectURI: string;
    responseType: string;
    codeChallenge: string;
    codeChallengeMethod: string;
    resource?: string;
}): Promise<OAuthClientInfo> => {
    const query = new URLSearchParams({
        client_id: params.clientID,
        redirect_uri: params.redirectURI,
        response_type: params.responseType,
        code_challenge: params.codeChallenge,
        code_challenge_method: params.codeChallengeMethod,
    });
    if (params.resource) {
        query.set('resource', params.resource);
    }
    const response = await fetch(`/api/oauth/client?${query.toString()}`);
    if (!response.ok) {
        throw new Error(await extractError(response, 'Invalid OAuth authorization request'));
    }
    return response.json();
};

export const approveOAuthClient = async (payload: {
    siteID: string;
    clientID: string;
    redirectURI: string;
    responseType: string;
    codeChallenge: string;
    codeChallengeMethod: string;
    state?: string;
    resource?: string;
}): Promise<{ redirectURL: string }> => {
    const response = await fetch('/api/oauth/approve', {
        method: 'POST',
        headers: {
            'Content-Type': 'application/json',
        },
        body: JSON.stringify(payload),
    });
    if (!response.ok) {
        throw new Error(await extractError(response, 'Failed to approve connected app'));
    }
    return response.json();
};
