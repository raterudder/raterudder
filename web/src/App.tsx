
import React, { Suspense, useEffect, useState } from 'react';
import { Route, Switch, Redirect, useLocation, Router, useSearch } from 'wouter';
import { useBrowserLocation } from 'wouter/use-browser-location';
import Header from './components/Header';
import Footer from './components/Footer';
import ChunkErrorBoundary from './components/ChunkErrorBoundary';
import './App.css';
import { fetchAuthStatus, login, logout, fetchSettings, unsubscribePushNotification, type AuthStatus, type UserSite, type Settings as SettingsType } from './api';
import { routeImporters } from './utils/routePreload';
import { checkAndStoreEnabledParam } from './utils/enabledProviders';
import { FeaturesProvider } from './utils/features';
import './utils/pwaUtils';

const LandingPage = React.lazy(routeImporters['/']);
const Dashboard = React.lazy(routeImporters['/dashboard']);
const Settings = React.lazy(routeImporters['/settings']);
const Forecast = React.lazy(routeImporters['/forecast']);
const History = React.lazy(routeImporters['/history']);
const LoginPage = React.lazy(routeImporters['/login']);
const JoinSitePage = React.lazy(routeImporters['/join-site']);
const NewSitePage = React.lazy(routeImporters['/new-site']);
const BetaInterstitialPage = React.lazy(routeImporters['/welcome']);
const AdminPage = React.lazy(routeImporters['/admin']);
const PrivacyPolicy = React.lazy(routeImporters['/privacy']);
const TermsOfService = React.lazy(routeImporters['/terms']);
const HowItWorksPage = React.lazy(routeImporters['/how-it-works']);
const GettingStartedPage = React.lazy(routeImporters['/getting-started']);
const ChangelogPage = React.lazy(routeImporters['/changelog']);
const SupportedUtilitiesPage = React.lazy(routeImporters['/utilities']);
const TeslaCallback = React.lazy(routeImporters['/callback/tesla']);
const OAuthAuthorizePage = React.lazy(routeImporters['/oauth/authorize']);

const FeedbackWidget = React.lazy(() => import('./components/FeedbackWidget'));
const TutorialDialog = React.lazy(() =>
    import('./components/TutorialDialog').then((m) => ({ default: m.TutorialDialog }))
);
const NotificationModal = React.lazy(() =>
    import('./components/NotificationModal').then((m) => ({ default: m.NotificationModal }))
);
const TermsAcceptanceModal = React.lazy(() =>
    import('./components/TermsAcceptanceModal').then((m) => ({ default: m.TermsAcceptanceModal }))
);

const isMarketingRoute = (path: string) =>
    path === '/' ||
    path === '/how-it-works' ||
    path === '/getting-started' ||
    path === '/utilities' ||
    path === '/changelog' ||
    path === '/privacy' ||
    path === '/terms';

// Custom location hook that preserves the ?viewSite query parameter
const useLocationWithViewSite = () => {
    const [path, navigate] = useBrowserLocation();

    const customNavigate = React.useCallback((
        to: string | URL,
        options?: { replace?: boolean; state?: unknown; preserveViewSite?: boolean }
    ) => {
        const queryParams = new URLSearchParams(window.location.search);
        const viewSite = queryParams.get('viewSite');
        const shouldPreserve = options?.preserveViewSite ?? true;

        if (viewSite && shouldPreserve) {
            let target = typeof to === 'string' ? to : to.toString();
            try {
                const url = new URL(target, window.location.origin);
                if (url.origin === window.location.origin && !url.searchParams.has('viewSite')) {
                    url.searchParams.set('viewSite', viewSite);
                    if (target.startsWith('/')) {
                        target = url.pathname + url.search;
                    } else {
                        target = url.toString();
                    }
                }
            } catch {
                // Ignore parsing errors for relative/invalid paths
            }
            navigate(target, options);
        } else {
            navigate(to, options);
        }
    }, [navigate]);

    return [path, customNavigate] as [string, typeof customNavigate];
};

// Protected Route Wrapper
const ProtectedRoute = ({ children, loggedIn, loading }: { children: React.ReactElement, loggedIn: boolean, loading: boolean }) => {
    const [location] = useLocation();

    if (loading) {
        return (
            <div className="loading-screen">
                <span className="loading-spinner loading-spinner-large" aria-hidden="true"></span>
                <span>Loading...</span>
            </div>
        ); // Could be a nicer spinner
    }

    if (!loggedIn) {
         // Redirect them to the login page, but save the current location they were trying to go to
        return <Redirect to={`/login?from=${encodeURIComponent(location + window.location.search)}`} replace />;
    }

    return children;
};

function AppContent() {
    const [authRequired, setAuthRequired] = useState(false);
    const [loggedIn, setLoggedIn] = useState(false);
    const [clientIDs, setClientIDs] = useState<Record<string, string>>({});
    const [sites, setSites] = useState<UserSite[]>([]);
    const [selectedSiteID, setSelectedSiteID] = useState<string>("");
    const search = useSearch();

    useEffect(() => {
        checkAndStoreEnabledParam(search);
    }, [search]);

    const viewSiteOverride = React.useMemo(() => {
        const queryParams = new URLSearchParams(search);
        return queryParams.get('viewSite');
    }, [search]);
    const requestedSiteID = React.useMemo(() => {
        const queryParams = new URLSearchParams(search);
        return queryParams.get('siteID');
    }, [search]);
    const [loading, setLoading] = useState(() => !isMarketingRoute(window.location.pathname));
    const [hasAttemptedFetch, setHasAttemptedFetch] = useState(false);

    const [settings, setSettings] = useState<SettingsType | null>(null);
    const [lastFeatures, setLastFeatures] = useState<Record<string, boolean> | undefined>(undefined);
    const [settingsSiteID, setSettingsSiteID] = useState<string>("");
    const [showTutorial, setShowTutorial] = useState(false);
    const [isNotificationModalOpen, setIsNotificationModalOpen] = useState(false);
    const [currentUserID, setCurrentUserID] = useState<string>("");
    const [termsAccepted, setTermsAccepted] = useState(true);
    const settingsBeforeLeaveRef = React.useRef<(() => boolean) | null>(null);

    const [location, navigate] = useLocationWithViewSite();
    const isHome = isMarketingRoute(location);
    const prevLocationRef = React.useRef(location);

    useEffect(() => {
        if (typeof document === 'undefined') return;
        document.documentElement.classList.toggle('route-marketing', isHome);
        const themeMeta = document.querySelector('meta[name="theme-color"]');
        if (themeMeta) {
            themeMeta.setAttribute('content', isHome ? '#0284c7' : '#0B0F19');
        }
    }, [isHome]);

    useEffect(() => {
        if (prevLocationRef.current !== location) {
            prevLocationRef.current = location;
            if (typeof window !== 'undefined' && typeof window.scrollTo === 'function') {
                window.scrollTo(0, 0);
            }
        }
    }, [location]);

    const effectiveSites = viewSiteOverride && viewSiteOverride !== 'ALL' && !sites.some(site => site.id === viewSiteOverride)
        ? [...sites, { id: viewSiteOverride, name: "" }]
        : sites;

    const matchedRequestedSiteID = requestedSiteID && sites.some(site => site.id === requestedSiteID)
        ? requestedSiteID
        : "";
    const baseSelectedSiteID = matchedRequestedSiteID || selectedSiteID;

    const normalizedSelectedSiteID = baseSelectedSiteID === 'ALL' && effectiveSites.length <= 1
        ? (sites[0]?.id || "")
        : baseSelectedSiteID;

    const effectiveSiteID = viewSiteOverride || normalizedSelectedSiteID;
    const effectiveSettings = (effectiveSiteID === 'ALL' || settingsSiteID !== effectiveSiteID) ? null : settings;

    const [prevRequestedSiteID, setPrevRequestedSiteID] = useState(matchedRequestedSiteID);
    if (matchedRequestedSiteID !== prevRequestedSiteID) {
        setPrevRequestedSiteID(matchedRequestedSiteID);
        if (matchedRequestedSiteID && selectedSiteID !== matchedRequestedSiteID) {
            setSelectedSiteID(matchedRequestedSiteID);
        }
    }

    const loadSettings = React.useCallback(async (siteID: string, force = false) => {
        if (!siteID || siteID === 'ALL') {
            setSettings(null);
            setSettingsSiteID("");
            return;
        }
        if (!force && settings && settingsSiteID === siteID) {
            return;
        }
        try {
            const data = await fetchSettings(siteID);
            setSettings(data);
            setLastFeatures(data.features);
            setSettingsSiteID(siteID);
        } catch (err) {
            console.error("Failed to fetch settings", err);
            setSettings(null);
            setSettingsSiteID(siteID);
        }
    }, [settings, settingsSiteID]);

    const handleSettingsSaved = React.useCallback(async () => {
        if (effectiveSiteID) {
            await loadSettings(effectiveSiteID, true);
        }
    }, [loadSettings, effectiveSiteID]);

    useEffect(() => {
        if (!loggedIn || !effectiveSiteID || effectiveSiteID === 'ALL') {
            return;
        }

        if (settingsSiteID === effectiveSiteID) {
            return;
        }

        let active = true;

        const load = async () => {
            try {
                const data = await fetchSettings(effectiveSiteID);
                if (active) {
                    setSettings(data);
                    setLastFeatures(data.features);
                    setSettingsSiteID(effectiveSiteID);
                }
            } catch (err) {
                console.error("Failed to fetch settings", err);
                if (active) {
                    setSettings(null);
                    setSettingsSiteID(effectiveSiteID);
                }
            }
        };

        load();

        return () => {
            active = false;
        };
    }, [loggedIn, effectiveSiteID, settingsSiteID]);

    const selectedSiteIDRef = React.useRef(selectedSiteID);
    useEffect(() => {
        selectedSiteIDRef.current = selectedSiteID;
    }, [selectedSiteID]);

    const viewSiteOverrideRef = React.useRef(viewSiteOverride);
    useEffect(() => {
        viewSiteOverrideRef.current = viewSiteOverride;
    }, [viewSiteOverride]);

    const applyStatus = React.useCallback(async (status: AuthStatus, redirectOnLogin: boolean) => {
        setAuthRequired(status.authRequired);
        setLoggedIn(status.loggedIn);
        setClientIDs(status.clientIDs || {});
        setCurrentUserID(status.userID || "");
        setTermsAccepted(status.loggedIn ? (status.termsAccepted ?? true) : true);

        const newSites = status.sites || [];
        setSites(newSites);

        if (!status.loggedIn) {
            setSettings(null);
            setLastFeatures(undefined);
            setSettingsSiteID("");
            setCurrentUserID("");
        }

        const currentSearchParams = new URLSearchParams(window.location.search);
        const urlSiteID = currentSearchParams.get('siteID');
        let fromSiteID: string | null = null;
        const fromParam = currentSearchParams.get('from');
        if (fromParam && fromParam.startsWith('/') && !fromParam.startsWith('//') && !fromParam.startsWith('/\\')) {
            try {
                fromSiteID = new URL(fromParam, window.location.origin).searchParams.get('siteID');
            } catch {
                // Ignore invalid URL
            }
        }
        const preferredSiteID = urlSiteID || fromSiteID;

        // Default select ?siteID= if valid, otherwise first site if not selected or invalid
        if (newSites.length > 0) {
            setSelectedSiteID(current => {
                if (preferredSiteID && newSites.some(site => site.id === preferredSiteID)) {
                    return preferredSiteID;
                }
                if (current === 'ALL' && newSites.length > 1) {
                    return 'ALL';
                }
                if (!current || !newSites.some(site => site.id === current)) {
                    return newSites[0].id;
                }
                return current;
            });
        } else {
            setSelectedSiteID("");
            setSettings(null);
            setLastFeatures(undefined);
            setSettingsSiteID("");
        }

        setHasAttemptedFetch(true);

        if (redirectOnLogin && status.loggedIn) {
            const queryParams = new URLSearchParams(window.location.search);
            const from = queryParams.get('from');
            const isSafeRelativeFrom = Boolean(from && from.startsWith('/') && !from.startsWith('//') && !from.startsWith('/\\'));
            if (isSafeRelativeFrom && from && (from.startsWith('/oauth/authorize') || (from.startsWith('/welcome') && from.includes('requestUtility')))) {
                navigate(from);
            } else if (newSites.length === 0) {
                navigate('/welcome');
            } else {
                const targetSiteID = viewSiteOverrideRef.current || (
                    preferredSiteID && newSites.some(site => site.id === preferredSiteID)
                        ? preferredSiteID
                        : (newSites.length > 0
                            ? (selectedSiteIDRef.current && newSites.some(site => site.id === selectedSiteIDRef.current) ? selectedSiteIDRef.current : newSites[0].id)
                            : "")
                );
                try {
                    const settingsData = await fetchSettings(targetSiteID);
                    setSettings(settingsData);
                    setLastFeatures(settingsData.features);
                    setSettingsSiteID(targetSiteID);

                    if (!settingsData.utilityProvider || !settingsData.ess) {
                        navigate('/settings');
                    } else {
                        if (isSafeRelativeFrom && from) {
                            navigate(from);
                        } else {
                            navigate('/dashboard');
                        }
                    }
                } catch (err) {
                    console.error("Failed to fetch settings during redirect check", err);
                    navigate('/settings');
                }
            }
        }
    }, [navigate]);

    // Initial auth check — runs once on mount. Sets loading=true to gate
    // the first render until we know whether the user is authenticated.
    useEffect(() => {
        // Skip auth check if we're on a public marketing page.
        // We'll trigger it later if they navigate away.
        if (isMarketingRoute(window.location.pathname)) {
            return;
        }

        fetchAuthStatus()
            .then(status => {
                applyStatus(status, false);
            })
            .catch(err => {
                console.error(err);
                setHasAttemptedFetch(true);
            })
            .finally(() => {
                setLoading(false);
            });
    }, [applyStatus]);

    // Trigger auth check if user navigates to a non-home page and hasn't checked yet.
    useEffect(() => {
        if (!isHome && !hasAttemptedFetch && !loading) {
            fetchAuthStatus()
                .then(status => {
                    applyStatus(status, false);
                })
                .catch(err => {
                    console.error(err);
                    setHasAttemptedFetch(true);
                })
                .finally(() => {
                    setLoading(false);
                });
        }
    }, [location, hasAttemptedFetch, loading, isHome, applyStatus]);

    // Re-check auth after login/logout without toggling loading, so child
    // components stay mounted and don't re-fire their own data fetches.
    const checkStatus = (redirectOnLogin = false) => {
        fetchAuthStatus()
            .then(status => {
                applyStatus(status, redirectOnLogin);
            })
            .catch(err => {
                console.error(err);
            });
    };

    const handleJoinSuccess = (newSiteID: string) => {
        setSelectedSiteID(newSiteID);
        checkStatus(true);
    };

    const handleLoginSuccess = async (credentialResponse: { credential?: string }, client?: string) => {
        try {
            if (credentialResponse.credential) {
                await login(credentialResponse.credential, client);
                checkStatus(true); // Redirect to dashboard on success
            }
        } catch (err) {
            console.error("Login failed", err);
        }
    };

    const handleLogout = async () => {
        let pushEndpoint: string | undefined;
        if (typeof window !== 'undefined' && 'serviceWorker' in navigator && 'PushManager' in window) {
            const cleanupPromise = (async () => {
                try {
                    const reg = typeof navigator.serviceWorker.getRegistration === 'function'
                        ? await navigator.serviceWorker.getRegistration()
                        : await navigator.serviceWorker.ready;
                    const sub = await reg?.pushManager?.getSubscription?.();
                    if (sub) {
                        pushEndpoint = sub.endpoint;
                        await Promise.allSettled([
                            sub.unsubscribe(),
                            unsubscribePushNotification(sub.endpoint),
                        ]);
                    }
                } catch {
                    // Best-effort cleanup; never block logout on push/SW errors
                }
            })();

            let timeoutID: ReturnType<typeof setTimeout> | undefined;
            const timeoutPromise = new Promise<void>(resolve => {
                timeoutID = setTimeout(resolve, 1000);
            });
            await Promise.race([cleanupPromise, timeoutPromise]);
            if (timeoutID !== undefined) {
                clearTimeout(timeoutID);
            }
        }

        try {
            await logout(pushEndpoint);
            checkStatus();
            setSites([]);
            setSelectedSiteID("");
            setSettings(null);
            setLastFeatures(undefined);
            setSettingsSiteID("");
            setTermsAccepted(true);
            navigate('/', { preserveViewSite: false }); // Go back to landing page on logout
        } catch (err) {
            console.error("Logout failed", err);
        }
    };

    const settingsLoading = !!(loggedIn && effectiveSiteID && effectiveSiteID !== 'ALL' && settingsSiteID !== effectiveSiteID);
    const showLoading = (loading || (!isHome && !hasAttemptedFetch) || settingsLoading) && !isHome;

    const isDirectSiteMember = sites.some(site => site.id === effectiveSiteID);
    const canConfigureNotifications = effectiveSiteID === 'ALL' ? sites.length > 0 : isDirectSiteMember;

    const handleSiteChange = (id: string) => {
        if (!id) {
            return;
        }
        if (id === effectiveSiteID && !viewSiteOverride) {
            return;
        }
        if (settingsBeforeLeaveRef.current && !settingsBeforeLeaveRef.current()) {
            return;
        }

        const params = new URLSearchParams(window.location.search);
        params.delete('viewSite');
        params.delete('siteID');
        const searchStr = params.toString();
        const nextSiteID = id === 'ALL' && (effectiveSites.length <= 1 || sites.length <= 1)
            ? (sites[0]?.id || "")
            : id;
        const nextLocation = id === 'ALL' ? '/dashboard' : location;
        setSelectedSiteID(nextSiteID);
        setIsNotificationModalOpen(false);

        // Immediately reset settings when switching sites to prevent stale flashes
        setSettings(null);
        setSettingsSiteID("");

        navigate(nextLocation + (searchStr ? '?' + searchStr : ''), { preserveViewSite: false });
    };

    return (
        <FeaturesProvider features={effectiveSettings?.features ?? lastFeatures}>
            <div className={isHome ? "app-container-home" : "app-container"}>
                <Header
                    loggedIn={loggedIn}
                    sites={effectiveSites}
                    selectedSiteID={effectiveSiteID}
                    onSiteChange={handleSiteChange}
                    onLogout={handleLogout}
                    onOpenNotifications={canConfigureNotifications ? () => setIsNotificationModalOpen(true) : undefined}
                />

                <main className="main-content">
                    {viewSiteOverride && (
                        <div className="admin-site-banner" style={{ background: '#f59e0b', color: '#fff', padding: '0.5rem', textAlign: 'center', fontWeight: 'bold' }}>
                            Admin Mode: Viewing Site {viewSiteOverride}
                        </div>
                    )}
                    {showLoading ? (
                        <div className="loading-screen">
                            <span className="loading-spinner loading-spinner-large" aria-hidden="true"></span>
                            <span>Loading...</span>
                        </div>
                    ) : (
                        <Suspense
                            fallback={
                                <div className="loading-screen">
                                    <span className="loading-spinner loading-spinner-large" aria-hidden="true"></span>
                                    <span>Loading...</span>
                                </div>
                            }
                        >
                            <Switch>
                                <Route path="/">
                                    <LandingPage />
                                </Route>
                                <Route path="/how-it-works">
                                    <HowItWorksPage />
                                </Route>
                                <Route path="/getting-started">
                                    <GettingStartedPage />
                                </Route>
                                <Route path="/utilities">
                                    <SupportedUtilitiesPage />
                                </Route>
                                <Route path="/changelog">
                                    <ChangelogPage />
                                </Route>
                                <Route path="/privacy">
                                    <PrivacyPolicy />
                                </Route>
                                <Route path="/terms">
                                    <TermsOfService />
                                </Route>
                                <Route path="/login">
                                    {loggedIn ? (
                                        (() => {
                                            const from = new URLSearchParams(search || window.location.search).get('from');
                                            const isSafeRelativeFrom = Boolean(from && from.startsWith('/') && !from.startsWith('//') && !from.startsWith('/\\'));
                                            const dest = isSafeRelativeFrom && from ? from : '/dashboard';
                                            return <Redirect to={dest} replace />;
                                        })()
                                    ) : (
                                        <LoginPage
                                            onLoginSuccess={handleLoginSuccess}
                                            onLoginError={() => console.log('Login Failed')}
                                            authEnabled={authRequired}
                                            clientIDs={clientIDs}
                                        />
                                    )}
                                </Route>

                                {/* Protected Routes */}
                                <Route path="/welcome">
                                    <ProtectedRoute loggedIn={loggedIn} loading={showLoading}>
                                        {effectiveSites.length > 0 && !new URLSearchParams(search || window.location.search).has('requestUtility') ? (
                                            <Redirect to="/dashboard" replace />
                                        ) : (
                                            <BetaInterstitialPage />
                                        )}
                                    </ProtectedRoute>
                                </Route>
                                <Route path="/new-site">
                                    <ProtectedRoute loggedIn={loggedIn} loading={showLoading}>
                                        <NewSitePage onJoinSuccess={handleJoinSuccess} />
                                    </ProtectedRoute>
                                </Route>
                                <Route path="/join-site">
                                    <ProtectedRoute loggedIn={loggedIn} loading={showLoading}>
                                        <JoinSitePage onJoinSuccess={handleJoinSuccess} />
                                    </ProtectedRoute>
                                </Route>
                                <Route path="/dashboard">
                                    <ProtectedRoute loggedIn={loggedIn} loading={showLoading}>
                                        {!effectiveSiteID && effectiveSites.length === 0 ? (
                                            <Redirect to="/welcome" replace />
                                        ) : (
                                            <Dashboard siteID={effectiveSiteID} settings={effectiveSettings} />
                                        )}
                                    </ProtectedRoute>
                                </Route>
                                <Route path="/forecast">
                                    <ProtectedRoute loggedIn={loggedIn} loading={showLoading}>
                                        {!effectiveSiteID && effectiveSites.length === 0 ? (
                                            <Redirect to="/welcome" replace />
                                        ) : effectiveSiteID === 'ALL' ? (
                                            <Redirect to="/dashboard" replace />
                                        ) : (
                                            <Forecast siteID={effectiveSiteID} settings={effectiveSettings} />
                                        )}
                                    </ProtectedRoute>
                                </Route>
                                <Route path="/history">
                                    <ProtectedRoute loggedIn={loggedIn} loading={showLoading}>
                                        {!effectiveSiteID && effectiveSites.length === 0 ? (
                                            <Redirect to="/welcome" replace />
                                        ) : effectiveSiteID === 'ALL' ? (
                                            <Redirect to="/dashboard" replace />
                                        ) : (
                                            <History siteID={effectiveSiteID} settings={effectiveSettings} />
                                        )}
                                    </ProtectedRoute>
                                </Route>
                                <Route path="/settings">
                                    <ProtectedRoute loggedIn={loggedIn} loading={showLoading}>
                                        {!effectiveSiteID && effectiveSites.length === 0 ? (
                                            <Redirect to="/welcome" replace />
                                        ) : effectiveSiteID === 'ALL' ? (
                                            <Redirect to="/dashboard" replace />
                                        ) : (
                                            <Settings siteID={effectiveSiteID} settings={effectiveSettings} onSettingsSaved={handleSettingsSaved} onShowTutorial={() => setShowTutorial(true)} sites={effectiveSites} beforeLeaveRef={settingsBeforeLeaveRef} />
                                        )}
                                    </ProtectedRoute>
                                </Route>
                                <Route path="/admin">
                                    <ProtectedRoute loggedIn={loggedIn} loading={showLoading}>
                                        <AdminPage />
                                    </ProtectedRoute>
                                </Route>
                                <Route path="/oauth/authorize">
                                    <ProtectedRoute loggedIn={loggedIn} loading={showLoading}>
                                        <OAuthAuthorizePage sites={sites} selectedSiteID={normalizedSelectedSiteID} />
                                    </ProtectedRoute>
                                </Route>

                                <Route path="/callback/tesla">
                                    <TeslaCallback />
                                </Route>

                                {/* Fallback */}
                                <Route>
                                    <Redirect to="/" replace />
                                </Route>
                            </Switch>
                        </Suspense>
                    )}
                </main>

                <Footer />

                {loggedIn && (
                    <Suspense fallback={null}>
                        <FeedbackWidget siteID={effectiveSiteID} />
                    </Suspense>
                )}

                {loggedIn && canConfigureNotifications && isNotificationModalOpen && (
                    <Suspense fallback={null}>
                        <NotificationModal
                            open={isNotificationModalOpen}
                            onClose={() => setIsNotificationModalOpen(false)}
                            siteID={effectiveSiteID}
                            siteName={effectiveSites.find(s => s.id === effectiveSiteID)?.name || effectiveSiteID}
                            sites={viewSiteOverride ? sites.filter(s => s.id === viewSiteOverride) : sites}
                            settings={effectiveSettings}
                            currentUserID={currentUserID}
                            onSaved={handleSettingsSaved}
                        />
                    </Suspense>
                )}

                {showTutorial && (
                    <Suspense fallback={null}>
                        <TutorialDialog open={showTutorial} onClose={() => setShowTutorial(false)} settings={effectiveSettings} />
                    </Suspense>
                )}

                {loggedIn && sites.length > 0 && !termsAccepted && location !== '/terms' && location !== '/privacy' && (
                    <Suspense fallback={null}>
                        <TermsAcceptanceModal
                            open={true}
                            onAccepted={() => setTermsAccepted(true)}
                            onLogout={handleLogout}
                        />
                    </Suspense>
                )}
            </div>
        </FeaturesProvider>
    );
}


function App() {
  return (
    <ChunkErrorBoundary>
        <Router hook={useLocationWithViewSite}>
            <AppContent />
        </Router>
    </ChunkErrorBoundary>
  );
}

export default App;
