import type {
    AuthStatus,
    ESSProviderInfo,
    ForecastResponse,
    HistoryEnergyResponse,
    SavingsStats,
    Settings,
    UtilityProviderInfo,
} from "../api";

export const defaultAuthStatus: AuthStatus = {
    loggedIn: true,
    authRequired: true,
    clientIDs: { google: 'test-client-id' },
    email: 'user@example.com',
    userID: 'test-user-123',
    sites: [{ id: 'site1', name: 'Site 1' }],
    termsAccepted: true,
};

export const defaultSavings: SavingsStats = {
    timestamp: '2026-01-01T00:00:00Z',
    batterySavings: 0,
    solarSavings: 0,
    cost: 0,
    credit: 0,
    avoidedCost: 0,
    chargingCost: 0,
    solarGenerated: 0,
    gridImported: 0,
    gridExported: 0,
    homeUsed: 0,
    batteryUsed: 0
};

export const defaultSettings: Settings = {
    dryRun: false,
    pause: false,
    release: 'production',
    minBatterySOC: 10,
    manageTOUSchedules: false,
    gridExportSolar: false,
    gridExportBatteries: false,
    gridChargeBatteries: true,
    solarTrendRatioMax: 3.0,
    solarBellCurveMultiplier: 1.0,
    solarNetMeteringCreditsValue: 'lowest',
    minArbitrageDifferenceDollarsPerKWH: 0,
    minBatteryExportDifferenceDollarsPerKWH: 0,
    countryCode: 'US',
    postalCode: '90210',
    utilityProvider: 'comed',
    utilityRate: 'comed_besh',
    utilityRateOptions: {},
    ess: 'franklin',
    hasCredentials: {
        franklin: true
    },
    features: {},
    updateGroup: 1,
    homeLoadPredictionStrategy: 'default',
    optimizationProfile: 'balanced',
    notifications: {},
};

export const defaultForecast: ForecastResponse = {
    energyHistory: [],
    priceHistory: [],
    updated: '2026-01-01T00:00:00Z',
};

export const defaultHistoryEnergy: HistoryEnergyResponse = {
    energy: [],
    weather: [],
};

export const defaultUtilities: UtilityProviderInfo[] = [
    {
        id: 'comed',
        name: 'Commonwealth Edison (ComEd)',
        rates: [
            {
                id: 'comed_besh',
                name: 'Hourly Pricing Program (BESH)',
                options: [
                    {
                        field: 'rateClass',
                        name: 'Rate Class',
                        type: 'select',
                        choices: [
                            { value: 'singleFamilyWithoutElectricHeat', name: 'Residential Single Family Without Electric Space Heat' },
                            { value: 'multiFamilyWithoutElectricHeat', name: 'Residential Multi Family Without Electric Space Heat' },
                            { value: 'singleFamilyElectricHeat', name: 'Residential Single Family With Electric Space Heat' },
                            { value: 'multiFamilyElectricHeat', name: 'Residential Multi Family With Electric Space Heat' },
                        ],
                        default: 'singleFamilyWithoutElectricHeat',
                    },
                    {
                        field: 'variableDeliveryRate',
                        name: 'Delivery Time-of-Day (DTOD)',
                        type: 'switch',
                        description: "Enable if you are enrolled in ComEd's Delivery Time-of-Day pricing. 30%-47% cheaper than fixed delivery rates in off-peak hours but 2x more expensive in on-peak hours (1pm-7pm).",
                        default: false,
                    },
                ],
            },
        ],
    },
    {
        id: 'octopus',
        name: 'Octopus Energy (UK)',
        ratesNotice: 'Intelligent Octopus Flux is not supported at this time.',
        rates: [
            {
                id: 'octopus_flux',
                name: 'Octopus Flux',
                options: [],
            },
            {
                id: 'octopus_go',
                name: 'Octopus Go',
                options: [],
            },
            {
                id: 'octopus_intelligent_go',
                name: 'Intelligent Octopus Go',
                options: [],
            },
            {
                id: 'octopus_cosy',
                name: 'Cosy Octopus',
                options: [],
            },
        ],
    },
    {
        id: 'hidden_utility',
        name: 'Secret Utility',
        hidden: true,
        rates: [
            {
                id: 'hidden_rate',
                name: 'Hidden Rate',
                options: [],
            },
        ],
    },
];

export const defaultESSProviders: ESSProviderInfo[] = [
    {
        id: 'franklin',
        name: 'FranklinWH',
        credentials: [
            { field: 'username', name: 'Email', type: 'string', required: true },
            { field: 'password', name: 'Password', type: 'password', required: true },
            { field: 'gatewayID', name: 'Target Gateway ID (Optional)', type: 'string', required: false },
        ]
    },
    {
        id: 'hidden_ess',
        name: 'Secret ESS',
        hidden: true,
        credentials: [],
    },
    {
        id: 'missing_ess',
        name: 'Missing ESS',
        credentials: [
            { field: 'username', name: 'Username', type: 'string', required: true },
        ],
    },
    {
        id: 'multi_region_ess',
        name: 'Multi Region ESS',
        oAuthURLs: {
            "NA": "https://na.example.com",
            "EU": "https://eu.example.com"
        },
        oAuthKey: {
            field: 'region',
            name: 'Region',
            type: 'select',
            required: true,
            choices: [
                { value: 'NA', name: 'North America' },
                { value: 'EU', name: 'Europe' },
            ],
            default: "NA"
        },
        credentials: [
            { field: 'authCode', name: 'Authorization Code', type: 'password', required: true, oneTime: true },
        ]
    },
    {
        id: 'tesla',
        name: 'Tesla',
        oAuthURLs: {
            "default": "https://auth.tesla.com"
        },
        credentials: [
            { field: 'authCode', name: 'Authorization Code', type: 'password', required: true, hidden: true, oneTime: true },
            { field: 'energySiteID', name: 'Energy Site ID (Optional)', type: 'string', required: false }
        ]
    }
];

type MockFnLike = { mockResolvedValue?: (val: unknown) => unknown };

export const setupDefaultApiMocks = (api: Record<string, unknown>) => {
    const setMock = (name: string, val: unknown) => {
        const fn = api[name] as MockFnLike | undefined;
        if (typeof fn?.mockResolvedValue === 'function') {
            fn.mockResolvedValue(val);
        }
    };
    setMock('fetchActions', []);
    setMock('fetchActionsAndSavings', {
        actions: [],
        savings: defaultSavings
    });
    setMock('fetchAuthStatus', defaultAuthStatus);
    setMock('fetchSettings', defaultSettings);
    setMock('fetchUtilities', defaultUtilities);
    setMock('fetchESSList', defaultESSProviders);
    setMock('updateSettings', undefined);
    setMock('submitESSStage', undefined);
    setMock('login', undefined);
    setMock('logout', undefined);
    setMock('acceptTerms', undefined);
    setMock('fetchModeling', defaultForecast);
    setMock('fetchHistoryEnergy', defaultHistoryEnergy);
    setMock('fetchUtilityPeriods', []);
    setMock('updateNotificationSettings', undefined);
    setMock('fetchNotificationSubscriptions', {
        subscriptions: [],
        notificationsEnabled: true,
    });
    setMock('fetchVAPIDPublicKey', new ArrayBuffer(65));
    setMock('subscribePushNotification', undefined);
    setMock('unsubscribePushNotification', undefined);
    setMock('fetchApps', []);
    setMock('createApp', { app: { id: 'app1', name: 'Test App', type: 1, siteID: 'site1', tsCreated: '2026-10-19T12:00:00Z' }, token: 'rr_test_token' });
    setMock('revokeApp', undefined);
    setMock('fetchOAuthClientInfo', { clientName: 'Claude', redirectURI: 'https://claude.ai/api/mcp/auth_callback', verified: false });
    setMock('approveOAuthClient', { redirectURL: 'https://claude.ai/api/mcp/auth_callback?code=rro_test' });
};
