/* eslint-disable @typescript-eslint/no-explicit-any */
import { render, screen, fireEvent, waitFor, act } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, it, expect, beforeEach, vi } from 'vitest';
import { NotificationModal } from './NotificationModal';
import * as api from '../api';
import { setDeferredInstallPrompt } from '../utils/pwaUtils';

vi.mock('../api');

describe('NotificationModal', () => {
    const mockSiteID = 'test-site-123';
    const mockSiteName = 'Home Battery';
    const mockUserID = 'test-user-123';
    const mockOnClose = vi.fn();
    const mockOnSaved = vi.fn();

    let mockPushSubscription: any;
    let mockPushManager: any;
    let mockServiceWorker: any;

    beforeEach(() => {
        vi.resetAllMocks();

        mockPushSubscription = {
            endpoint: 'https://fcm.googleapis.com/fcm/send/test-sub-1',
            toJSON: vi.fn(() => ({
                endpoint: 'https://fcm.googleapis.com/fcm/send/test-sub-1',
                keys: {
                    p256dh: 'test-p256dh-key',
                    auth: 'test-auth-key',
                },
            })),
            getKey: vi.fn((keyName: string) => {
                if (keyName === 'p256dh') return new Uint8Array([1, 2, 3]).buffer;
                if (keyName === 'auth') return new Uint8Array([4, 5, 6]).buffer;
                return null;
            }),
            unsubscribe: vi.fn().mockResolvedValue(true),
        };

        mockPushManager = {
            getSubscription: vi.fn().mockResolvedValue(null),
            subscribe: vi.fn().mockResolvedValue(mockPushSubscription),
        };

        mockServiceWorker = {
            ready: Promise.resolve({
                pushManager: mockPushManager,
            }),
        };

        Object.defineProperty(navigator, 'serviceWorker', {
            value: mockServiceWorker,
            configurable: true,
        });

        (window as any).PushManager = {};

        (window as any).Notification = {
            permission: 'default',
            requestPermission: vi.fn().mockResolvedValue('granted'),
        };

        delete (navigator as any).standalone;
        window.matchMedia = vi.fn().mockImplementation(() => ({
            matches: false,
        })) as any;

        (api.fetchNotificationSubscriptions as any).mockResolvedValue({
            subscriptions: [],
            notificationsEnabled: true,
        });

        (api.fetchVAPIDPublicKey as any).mockResolvedValue(new ArrayBuffer(65));
        (api.subscribePushNotification as any).mockResolvedValue(undefined);
        (api.unsubscribePushNotification as any).mockResolvedValue(undefined);
        (api.updateNotificationSettings as any).mockResolvedValue(undefined);
    });

    it('renders dialog with loading and then device connect prompt when 0 devices are connected', async () => {
        render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID={mockSiteID}
                siteName={mockSiteName}
                currentUserID={mockUserID}
            />
        );

        expect(screen.getByText(/Loading notification preferences/i)).toBeInTheDocument();

        await waitFor(() => {
            expect(screen.getByText('Notifications')).toBeInTheDocument();
            expect(screen.getByText(/Configuring alerts for Home Battery/i)).toBeInTheDocument();
            expect(screen.getByRole('button', { name: /Subscribe this device to notifications/i })).toBeInTheDocument();
            expect(screen.getByText(/Connect this browser above/i)).toBeInTheDocument();
            // Zone B alert options hidden when no devices connected
            expect(screen.queryByText('Daily Morning Summary')).not.toBeInTheDocument();
        });
    });

    it('displays warning banner when VAPID is not configured on server', async () => {
        (api.fetchNotificationSubscriptions as any).mockResolvedValue({
            subscriptions: [],
            notificationsEnabled: false,
        });

        render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID={mockSiteID}
                siteName={mockSiteName}
                currentUserID={mockUserID}
            />
        );

        await waitFor(() => {
            expect(screen.getByText(/Web Push Not Configured/i)).toBeInTheDocument();
        });
    });

    it('subscribes current browser when subscribe button is clicked', async () => {
        render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID={mockSiteID}
                siteName={mockSiteName}
                currentUserID={mockUserID}
            />
        );

        await waitFor(() => {
            expect(screen.getByRole('button', { name: /Subscribe this device to notifications/i })).toBeInTheDocument();
        });

        fireEvent.click(screen.getByRole('button', { name: /Subscribe this device to notifications/i }));

        await waitFor(() => {
            expect(api.fetchVAPIDPublicKey).toHaveBeenCalled();
            expect(mockPushManager.subscribe).toHaveBeenCalled();
            expect(api.subscribePushNotification).toHaveBeenCalledWith(
                expect.objectContaining({
                    endpoint: 'https://fcm.googleapis.com/fcm/send/test-sub-1',
                }),
                true
            );
        });
    });

    it('shows multi-device clarity banner and alert options when a device is connected', async () => {
        (api.fetchNotificationSubscriptions as any).mockResolvedValue({
            subscriptions: [
                {
                    id: 'sub-iphone',
                    endpoint: 'https://fcm.googleapis.com/fcm/send/sub-iphone',
                    keys: { p256dh: 'k1', auth: 'a1' },
                    userAgent: 'Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X)',
                    tsCreated: '2026-09-02T08:00:00Z',
                },
            ],
            notificationsEnabled: true,
        });

        const mockSettings = {
            notifications: {
                [mockUserID]: {
                    morningSummaryEnabled: true,
                    morningSummaryHour: 8,
                    morningSummaryFlavor: 'home_planner',
                    eveningSummaryEnabled: true,
                    eveningSummaryHour: 21,
                    eveningSummaryFlavor: 'metrics_heavy',
                    gridOutageAlert: true,
                    priceSpikeAlert: 'medium',
                    solarUnderproductionAlert: 'low',
                    vppDispatchAlert: false,
                },
            },
        } as any;

        render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID={mockSiteID}
                siteName={mockSiteName}
                settings={mockSettings}
                currentUserID={mockUserID}
            />
        );

        await waitFor(() => {
            const banner = screen.getByTestId('devices-clarity-banner');
            expect(banner).toBeInTheDocument();
            expect(banner).toHaveTextContent(/Applies to all your connected devices for Home Battery/i);
            expect(banner).toHaveTextContent(/Other members on this site configure their own notifications/i);

            expect(screen.getByText('Daily Summaries')).toBeInTheDocument();
            expect(screen.getByText('Daily Morning Summary')).toBeInTheDocument();
            expect(screen.getByText('Daily Evening Summary')).toBeInTheDocument();
            expect(screen.getByText('Quiet Hours')).toBeInTheDocument();
            expect(screen.getByText('Real-Time Alerts')).toBeInTheDocument();
            expect(screen.getByText('Grid Outage & Restoration')).toBeInTheDocument();
            expect(screen.getByLabelText('Real-Time Price Spike Alert')).toBeInTheDocument();
            expect(screen.getByLabelText('Unexpected Solar Underproduction')).toBeInTheDocument();
            expect(screen.getByText('Unplanned VPP Grid Support Dispatch')).toBeInTheDocument();
        });
    });

    it('stages settings locally without calling updateNotificationSettings on toggle', async () => {
        (api.fetchNotificationSubscriptions as any).mockResolvedValue({
            subscriptions: [
                {
                    id: 'sub-iphone',
                    endpoint: 'https://fcm.googleapis.com/fcm/send/sub-iphone',
                    keys: { p256dh: 'k1', auth: 'a1' },
                    userAgent: 'iPhone',
                },
            ],
            notificationsEnabled: true,
        });

        const mockSettings = {
            notifications: {
                [mockUserID]: {
                    morningSummaryEnabled: false,
                    morningSummaryHour: 7,
                    morningSummaryFlavor: 'metrics_heavy',
                    gridOutageAlert: false,
                },
            },
        } as any;

        render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID={mockSiteID}
                siteName={mockSiteName}
                settings={mockSettings}
                currentUserID={mockUserID}
            />
        );

        await waitFor(() => {
            expect(screen.getByRole('switch', { name: /Daily Morning Summary/i })).toBeInTheDocument();
        });

        // Toggle morning summary ON
        fireEvent.click(screen.getByRole('switch', { name: /Daily Morning Summary/i }));

        // Toggle grid outage ON
        fireEvent.click(screen.getByRole('switch', { name: /Grid Outage & Restoration/i }));

        // Verify API was NOT called yet!
        expect(api.updateNotificationSettings).not.toHaveBeenCalled();
    });

    it('saves staged preferences and closes modal when Save Preferences is clicked', async () => {
        (api.fetchNotificationSubscriptions as any).mockResolvedValue({
            subscriptions: [
                {
                    id: 'sub-iphone',
                    endpoint: 'https://fcm.googleapis.com/fcm/send/sub-iphone',
                    keys: { p256dh: 'k1', auth: 'a1' },
                    userAgent: 'iPhone',
                },
            ],
            notificationsEnabled: true,
        });

        const mockSettings = {
            notifications: {
                [mockUserID]: {
                    morningSummaryEnabled: false,
                    morningSummaryHour: 7,
                    morningSummaryFlavor: 'metrics_heavy',
                    gridOutageAlert: false,
                },
            },
        } as any;

        render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID={mockSiteID}
                siteName={mockSiteName}
                settings={mockSettings}
                currentUserID={mockUserID}
                onSaved={mockOnSaved}
            />
        );

        await waitFor(() => {
            expect(screen.getByRole('switch', { name: /Daily Morning Summary/i })).toBeInTheDocument();
        });

        fireEvent.click(screen.getByRole('switch', { name: /Daily Morning Summary/i }));
        fireEvent.click(screen.getByRole('switch', { name: /Grid Outage & Restoration/i }));

        // Click Save Preferences
        fireEvent.click(screen.getByRole('button', { name: /Save Preferences/i }));

        await waitFor(() => {
            expect(api.updateNotificationSettings).toHaveBeenCalledWith(
                mockSiteID,
                expect.objectContaining({
                    morningSummaryEnabled: true,
                    gridOutageAlert: true,
                })
            );
            expect(mockOnSaved).toHaveBeenCalled();
            expect(mockOnClose).toHaveBeenCalled();
        });
    });

    it('does not show Subscribing... on subscribe button while saving preferences', async () => {
        let resolveUpdate: (value: any) => void = () => {};
        (api.updateNotificationSettings as any).mockReturnValue(
            new Promise((resolve) => {
                resolveUpdate = resolve;
            })
        );

        (api.fetchNotificationSubscriptions as any).mockResolvedValue({
            subscriptions: [
                {
                    id: 'sub-iphone',
                    endpoint: 'https://fcm.googleapis.com/fcm/send/sub-iphone',
                    keys: { p256dh: 'k1', auth: 'a1' },
                    userAgent: 'iPhone',
                },
            ],
            notificationsEnabled: true,
        });

        render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID={mockSiteID}
                siteName={mockSiteName}
                settings={{} as any}
                currentUserID={mockUserID}
                onSaved={mockOnSaved}
            />
        );

        await waitFor(() => {
            expect(screen.getByRole('button', { name: /Subscribe this device to notifications/i })).toBeInTheDocument();
        });

        const subscribeBtn = screen.getByRole('button', { name: /Subscribe this device to notifications/i });
        const saveBtn = screen.getByRole('button', { name: /Save Preferences/i });

        fireEvent.click(saveBtn);

        expect(screen.getByRole('button', { name: /Saving.../i })).toBeInTheDocument();
        expect(screen.queryByText(/Subscribing.../i)).not.toBeInTheDocument();
        expect(subscribeBtn).toHaveTextContent('Subscribe this device to notifications');
        expect(subscribeBtn).toBeDisabled();

        resolveUpdate({});
        await waitFor(() => {
            expect(mockOnSaved).toHaveBeenCalled();
        });
    });

    it('prompts for confirmation before discarding staged changes and closing when Cancel is clicked', async () => {
        const confirmSpy = vi.spyOn(window, 'confirm');
        (api.fetchNotificationSubscriptions as any).mockResolvedValue({
            subscriptions: [
                {
                    id: 'sub-iphone',
                    endpoint: 'https://fcm.googleapis.com/fcm/send/sub-iphone',
                    keys: { p256dh: 'k1', auth: 'a1' },
                    userAgent: 'iPhone',
                },
            ],
            notificationsEnabled: true,
        });

        const mockSettings = {
            notifications: {
                [mockUserID]: {
                    morningSummaryEnabled: false,
                    morningSummaryHour: 7,
                    morningSummaryFlavor: 'metrics_heavy',
                },
            },
        } as any;

        render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID={mockSiteID}
                siteName={mockSiteName}
                settings={mockSettings}
                currentUserID={mockUserID}
            />
        );

        await waitFor(() => {
            expect(screen.getByRole('switch', { name: /Daily Morning Summary/i })).toBeInTheDocument();
        });

        fireEvent.click(screen.getByRole('switch', { name: /Daily Morning Summary/i }));
        expect(screen.getByTestId('unsaved-changes-indicator')).toHaveTextContent(`Unsaved changes for ${mockSiteName}`);

        // Declining confirmation keeps modal open
        confirmSpy.mockReturnValueOnce(false);
        fireEvent.click(screen.getByRole('button', { name: /^Cancel$/i }));
        expect(confirmSpy).toHaveBeenCalledTimes(1);
        expect(mockOnClose).not.toHaveBeenCalled();

        // Accepting confirmation discards edits and closes without saving
        confirmSpy.mockReturnValueOnce(true);
        fireEvent.click(screen.getByRole('button', { name: /^Cancel$/i }));
        expect(confirmSpy).toHaveBeenCalledTimes(2);
        expect(api.updateNotificationSettings).not.toHaveBeenCalled();
        expect(mockOnClose).toHaveBeenCalled();
        confirmSpy.mockRestore();
    });

    it('allows removing an active device from subscriptions list', async () => {
        (api.fetchNotificationSubscriptions as any).mockResolvedValue({
            subscriptions: [
                {
                    id: 'sub-1',
                    endpoint: 'https://fcm.googleapis.com/fcm/send/phone',
                    keys: { p256dh: 'k1', auth: 'a1' },
                    userAgent: 'Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X)',
                },
            ],
            notificationsEnabled: true,
        });

        render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID={mockSiteID}
                siteName={mockSiteName}
                currentUserID={mockUserID}
            />
        );

        await waitFor(() => {
            expect(screen.getByText('Safari on iPhone')).toBeInTheDocument();
            expect(screen.getByRole('button', { name: /Remove/i })).toBeInTheDocument();
        });

        fireEvent.click(screen.getByRole('button', { name: /Remove/i }));

        await waitFor(() => {
            expect(api.unsubscribePushNotification).toHaveBeenCalledWith('https://fcm.googleapis.com/fcm/send/phone');
        });
    });

    it('renders collapsed summary and expands delivery time and flavor selects when Change is clicked', async () => {
        (api.fetchNotificationSubscriptions as any).mockResolvedValue({
            subscriptions: [
                {
                    id: 'sub-1',
                    endpoint: 'https://fcm.googleapis.com/fcm/send/phone',
                    keys: { p256dh: 'k1', auth: 'a1' },
                    userAgent: 'Chrome on Mac',
                },
            ],
            notificationsEnabled: true,
        });

        const mockSettings = {
            notifications: {
                [mockUserID]: {
                    morningSummaryEnabled: true,
                    morningSummaryHour: 7,
                    morningSummaryFlavor: 'metrics_heavy',
                    eveningSummaryEnabled: true,
                    eveningSummaryHour: 20,
                    eveningSummaryFlavor: 'executive',
                },
            },
        } as any;

        render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID={mockSiteID}
                siteName={mockSiteName}
                settings={mockSettings}
                currentUserID={mockUserID}
            />
        );

        await waitFor(() => {
            // Initially both summaries are collapsed
            expect(screen.getByText(/7 AM • Metrics Heavy/i)).toBeInTheDocument();
            expect(screen.getByText(/8 PM • Executive Summary/i)).toBeInTheDocument();
            expect(screen.queryByLabelText('Morning Summary Delivery Time')).not.toBeInTheDocument();
            expect(screen.queryByLabelText('Evening Summary Delivery Time')).not.toBeInTheDocument();
        });

        // Click "Change" on morning summary
        fireEvent.click(screen.getByRole('button', { name: /Change morning summary settings/i }));

        expect(screen.getByLabelText('Morning Summary Delivery Time')).toBeInTheDocument();
        expect(screen.getByLabelText('Morning Summary Delivery Time')).toHaveTextContent('7 AM');
        expect(screen.getByLabelText('Morning Summary Flavor')).toBeInTheDocument();
        expect(screen.getAllByText('Preview on Device').length).toBe(1);

        // Click "Done" on morning summary
        fireEvent.click(screen.getByRole('button', { name: /Done editing morning summary/i }));
        expect(screen.queryByLabelText('Morning Summary Delivery Time')).not.toBeInTheDocument();
        expect(screen.getByText(/7 AM • Metrics Heavy/i)).toBeInTheDocument();

        // Click "Change" on evening summary
        fireEvent.click(screen.getByRole('button', { name: /Change evening summary settings/i }));

        expect(screen.getByLabelText('Evening Summary Delivery Time')).toBeInTheDocument();
        expect(screen.getByLabelText('Evening Summary Delivery Time')).toHaveTextContent('8 PM');
        expect(screen.getByLabelText('Evening Summary Flavor')).toBeInTheDocument();
        expect(screen.getAllByText('Preview on Device').length).toBe(1);

        // Click "Done" on evening summary
        fireEvent.click(screen.getByRole('button', { name: /Done editing evening summary/i }));
        expect(screen.queryByLabelText('Evening Summary Delivery Time')).not.toBeInTheDocument();
        expect(screen.getByText(/8 PM • Executive Summary/i)).toBeInTheDocument();
    });

    it('unsubscribes local browser and hides alert options when current device is removed', async () => {
        mockPushManager.getSubscription.mockResolvedValue(mockPushSubscription);

        (api.fetchNotificationSubscriptions as any)
            .mockResolvedValueOnce({
                subscriptions: [
                    {
                        id: 'sub-local',
                        endpoint: 'https://fcm.googleapis.com/fcm/send/test-sub-1',
                        keys: { p256dh: 'k1', auth: 'a1' },
                        userAgent: 'Chrome on Windows',
                    },
                ],
                notificationsEnabled: true,
            })
            .mockResolvedValueOnce({
                subscriptions: [],
                notificationsEnabled: true,
            });

        const mockSettings = {
            notifications: {
                [mockUserID]: {
                    morningSummaryEnabled: true,
                },
            },
        } as any;

        render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID={mockSiteID}
                siteName={mockSiteName}
                settings={mockSettings}
                currentUserID={mockUserID}
            />
        );

        await waitFor(() => {
            expect(screen.getByText('This Device')).toBeInTheDocument();
            expect(screen.getByText('Daily Morning Summary')).toBeInTheDocument();
            expect(screen.getByRole('button', { name: /Remove/i })).toBeInTheDocument();
            expect(screen.queryByRole('button', { name: /Subscribe this device to notifications/i })).not.toBeInTheDocument();
        });

        // When remove is called on the local browser
        mockPushSubscription.unsubscribe.mockImplementation(async () => {
            mockPushManager.getSubscription.mockResolvedValue(null);
            return true;
        });
        fireEvent.click(screen.getByRole('button', { name: /Remove/i }));

        await waitFor(() => {
            expect(mockPushSubscription.unsubscribe).toHaveBeenCalled();
            expect(api.unsubscribePushNotification).toHaveBeenCalledWith('https://fcm.googleapis.com/fcm/send/test-sub-1');
            expect(screen.queryByText('This Device')).not.toBeInTheDocument();
            expect(screen.queryByText('Daily Morning Summary')).not.toBeInTheDocument();
            expect(screen.getByRole('button', { name: /Subscribe this device to notifications/i })).toBeInTheDocument();
            expect(screen.getByText(/Connect this browser above/i)).toBeInTheDocument();
        });
    });

    it('saves preferences with valid defaults after removing the last browser without enabling this browser', async () => {
        mockPushManager.getSubscription.mockResolvedValue(null);

        (api.fetchNotificationSubscriptions as any)
            .mockResolvedValueOnce({
                subscriptions: [
                    {
                        id: 'sub-remote',
                        endpoint: 'https://fcm.googleapis.com/fcm/send/phone-1',
                        keys: { p256dh: 'k1', auth: 'a1' },
                        userAgent: 'Safari on iPhone',
                    },
                ],
                notificationsEnabled: true,
            })
            .mockResolvedValueOnce({
                subscriptions: [],
                notificationsEnabled: true,
            });

        const mockSettings = {
            notifications: {
                [mockUserID]: {
                    morningSummaryEnabled: false,
                    morningSummaryHour: 0,
                    morningSummaryFlavor: '',
                    eveningSummaryEnabled: false,
                    eveningSummaryHour: 0,
                    eveningSummaryFlavor: '',
                },
            },
        } as any;

        render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID={mockSiteID}
                siteName={mockSiteName}
                settings={mockSettings}
                currentUserID={mockUserID}
            />
        );

        await waitFor(() => {
            expect(screen.getByText('Safari on iPhone')).toBeInTheDocument();
            expect(screen.getByRole('button', { name: /Remove/i })).toBeInTheDocument();
        });

        fireEvent.click(screen.getByRole('button', { name: /Remove/i }));

        await waitFor(() => {
            expect(api.unsubscribePushNotification).toHaveBeenCalledWith('https://fcm.googleapis.com/fcm/send/phone-1');
            expect(screen.getByText(/Connect this browser above/i)).toBeInTheDocument();
        });

        const saveButton = screen.getByRole('button', { name: /Save Preferences/i });
        fireEvent.click(saveButton);

        await waitFor(() => {
            expect(api.updateNotificationSettings).toHaveBeenCalledWith(
                mockSiteID,
                expect.objectContaining({
                    morningSummaryFlavor: 'home_planner',
                    eveningSummaryFlavor: 'home_planner',
                    morningSummaryHour: 7,
                    eveningSummaryHour: 20,
                    morningSummaryEnabled: false,
                    eveningSummaryEnabled: false,
                })
            );
            expect(mockOnClose).toHaveBeenCalled();
            expect(screen.queryByText(/morning summary flavor is required/i)).not.toBeInTheDocument();
        });
    });

    it('shows iOS Safari guidance with share icon and hides subscribe button when on iOS in browser', async () => {
        vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue('Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X)');
        delete (window as any).Notification;
        delete (window as any).PushManager;
        window.matchMedia = vi.fn().mockImplementation((query) => ({
            matches: false,
            media: query,
            onchange: null,
            addListener: vi.fn(),
            removeListener: vi.fn(),
            addEventListener: vi.fn(),
            removeEventListener: vi.fn(),
            dispatchEvent: vi.fn(),
        }));
        Object.defineProperty(navigator, 'standalone', { value: false, configurable: true });

        (api.fetchNotificationSubscriptions as any).mockResolvedValue({
            subscriptions: [],
            notificationsEnabled: true,
        });

        const mockSettings = {
            notifications: {
                [mockUserID]: {
                    morningSummaryEnabled: false,
                    morningSummaryHour: 7,
                    morningSummaryFlavor: 'home_planner',
                    eveningSummaryEnabled: false,
                    eveningSummaryHour: 20,
                    eveningSummaryFlavor: 'home_planner',
                },
            },
        } as any;

        render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID={mockSiteID}
                siteName={mockSiteName}
                settings={mockSettings}
                currentUserID={mockUserID}
            />
        );

        await waitFor(() => {
            const banner = screen.getByText('iOS Safari Push Setup').closest('.notification-banner-content');
            expect(banner).toBeInTheDocument();
            expect(banner).toHaveTextContent(/three-dot menu \(⋯\)/);
            expect(banner).toHaveTextContent(/Share/);
            expect(banner).toHaveTextContent(/View More/);
            expect(banner).toHaveTextContent(/Add to Home Screen/);
            expect(screen.getByLabelText('Share')).toBeInTheDocument();

            // Subscribe button should not be rendered on iOS Safari browser
            expect(screen.queryByRole('button', { name: /Subscribe this device to notifications/i })).not.toBeInTheDocument();

            // Empty device guidance
            expect(screen.getByText(/Add RateRudder to your Home Screen to register this device/i)).toBeInTheDocument();
            expect(screen.getByText('Add to Home Screen to get started')).toBeInTheDocument();
        });
    });

    it('hides iOS guidance banner and shows subscribe button when installed as an iOS standalone PWA', async () => {
        vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue('Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X)');
        window.matchMedia = vi.fn().mockImplementation((query) => ({
            matches: query === '(display-mode: standalone)',
            media: query,
            onchange: null,
            addListener: vi.fn(),
            removeListener: vi.fn(),
            addEventListener: vi.fn(),
            removeEventListener: vi.fn(),
            dispatchEvent: vi.fn(),
        }));
        Object.defineProperty(navigator, 'standalone', { value: true, configurable: true });

        (api.fetchNotificationSubscriptions as any).mockResolvedValue({
            subscriptions: [],
            notificationsEnabled: true,
        });

        const mockSettings = {
            notifications: {
                [mockUserID]: {
                    morningSummaryEnabled: false,
                    morningSummaryHour: 7,
                    morningSummaryFlavor: 'home_planner',
                    eveningSummaryEnabled: false,
                    eveningSummaryHour: 20,
                    eveningSummaryFlavor: 'home_planner',
                },
            },
        } as any;

        render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID={mockSiteID}
                siteName={mockSiteName}
                settings={mockSettings}
                currentUserID={mockUserID}
            />
        );

        await waitFor(() => {
            expect(screen.queryByText('iOS Safari Push Setup')).not.toBeInTheDocument();
            expect(screen.getByRole('button', { name: /Subscribe this device to notifications/i })).toBeInTheDocument();
        });
    });

    it('shows warning banner and hides subscribe button when push notifications are unsupported in browser', async () => {
        delete (window as any).PushManager;

        (api.fetchNotificationSubscriptions as any).mockResolvedValue({
            subscriptions: [],
            notificationsEnabled: true,
        });

        render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID={mockSiteID}
                siteName={mockSiteName}
                currentUserID={mockUserID}
            />
        );

        await waitFor(() => {
            expect(screen.getByTestId('push-unsupported-banner')).toBeInTheDocument();
            expect(screen.getByText('Push notifications are not supported in this browser.')).toBeInTheDocument();
            expect(screen.queryByRole('button', { name: /Subscribe this device to notifications/i })).not.toBeInTheDocument();
            expect(screen.getByText('Push notifications unsupported')).toBeInTheDocument();
        });
    });

    it('shows warning banner and hides iOS guide when push is unsupported on iOS (missing serviceWorker)', async () => {
        vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue('Mozilla/5.0 (iPhone; CPU iPhone OS 15_0 like Mac OS X)');
        delete (navigator as any).serviceWorker;

        (api.fetchNotificationSubscriptions as any).mockResolvedValue({
            subscriptions: [],
            notificationsEnabled: true,
        });

        render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID={mockSiteID}
                siteName={mockSiteName}
                currentUserID={mockUserID}
            />
        );

        await waitFor(() => {
            expect(screen.getByTestId('push-unsupported-banner')).toBeInTheDocument();
            expect(screen.queryByText('iOS Safari Push Setup')).not.toBeInTheDocument();
            expect(screen.queryByRole('button', { name: /Subscribe this device to notifications/i })).not.toBeInTheDocument();
        });
    });

    it('toggles quiet period on and off, staging quietPeriods in settings', async () => {
        (api.fetchNotificationSubscriptions as any).mockResolvedValue({
            subscriptions: [
                {
                    id: 'sub-iphone',
                    endpoint: 'https://fcm.googleapis.com/fcm/send/sub-iphone',
                    keys: { p256dh: 'k1', auth: 'a1' },
                    userAgent: 'iPhone',
                },
            ],
            notificationsEnabled: true,
        });

        const mockSettings = {
            notifications: {
                [mockUserID]: {
                    morningSummaryEnabled: false,
                    morningSummaryHour: 7,
                    morningSummaryFlavor: 'home_planner',
                    quietPeriods: [],
                },
            },
        } as any;

        render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID={mockSiteID}
                siteName={mockSiteName}
                settings={mockSettings}
                currentUserID={mockUserID}
            />
        );

        await waitFor(() => {
            expect(screen.getByRole('switch', { name: /Quiet Hours/i })).toBeInTheDocument();
        });

        // Initially quiet hours inputs are not shown
        expect(screen.queryByLabelText('Quiet Period Start Time')).not.toBeInTheDocument();

        // Toggle Quiet Hours ON
        fireEvent.click(screen.getByRole('switch', { name: /Quiet Hours/i }));

        // Now start and end times should appear with default 10 PM to 7 AM
        expect(screen.getByLabelText('Quiet Period Start Time')).toBeInTheDocument();
        expect(screen.getByLabelText('Quiet Period End Time')).toBeInTheDocument();
        expect(screen.getByText(/Alert-style notifications.*will be suppressed from 10 PM to 7 AM/i)).toBeInTheDocument();

        // Save Preferences
        fireEvent.click(screen.getByRole('button', { name: /Save Preferences/i }));

        await waitFor(() => {
            expect(api.updateNotificationSettings).toHaveBeenCalledWith(
                mockSiteID,
                expect.objectContaining({
                    quietPeriods: [
                        {
                            hours: [{ hourStart: 22, hourEnd: 7 }]
                        }
                    ]
                })
            );
        });
    });

    it('displays error and disables save button when quiet period start equals end', async () => {
        (api.fetchNotificationSubscriptions as any).mockResolvedValue({
            subscriptions: [
                {
                    id: 'sub-iphone',
                    endpoint: 'https://fcm.googleapis.com/fcm/send/sub-iphone',
                    keys: { p256dh: 'k1', auth: 'a1' },
                    userAgent: 'iPhone',
                },
            ],
            notificationsEnabled: true,
        });

        const mockSettings = {
            notifications: {
                [mockUserID]: {
                    morningSummaryEnabled: false,
                    morningSummaryHour: 7,
                    morningSummaryFlavor: 'home_planner',
                    quietPeriods: [
                        {
                            hours: [{ hourStart: 7, hourEnd: 7 }]
                        }
                    ],
                },
            },
        } as any;

        render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID={mockSiteID}
                siteName={mockSiteName}
                settings={mockSettings}
                currentUserID={mockUserID}
            />
        );

        await waitFor(() => {
            expect(screen.getByRole('switch', { name: /Quiet Hours/i })).toBeInTheDocument();
        });

        expect(screen.getByText(/Quiet period start and end time cannot be the same/i)).toBeInTheDocument();
        expect(screen.getByRole('button', { name: /Save Preferences/i })).toBeDisabled();
    });

    it('renders High Home Load alert option and saves configured sensitivity', async () => {
        (api.fetchNotificationSubscriptions as any).mockResolvedValue({
            subscriptions: [
                {
                    id: 'sub-chrome',
                    endpoint: 'https://fcm.googleapis.com/fcm/send/sub-chrome',
                    keys: { p256dh: 'k1', auth: 'a1' },
                    userAgent: 'Chrome on Mac',
                },
            ],
            notificationsEnabled: true,
        });

        const mockSettings = {
            notifications: {
                [mockUserID]: {
                    morningSummaryEnabled: false,
                    morningSummaryHour: 7,
                    morningSummaryFlavor: 'home_planner',
                    highHomeLoadAlert: 'medium',
                },
            },
        } as any;

        render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID={mockSiteID}
                siteName={mockSiteName}
                settings={mockSettings}
                currentUserID={mockUserID}
            />
        );

        await waitFor(() => {
            expect(screen.getByLabelText('Large Unusual Home Load')).toBeInTheDocument();
            expect(screen.getByText('High Home Load Alert')).toBeInTheDocument();
        });

        // Trigger save
        fireEvent.click(screen.getByRole('button', { name: /Save Preferences/i }));

        await waitFor(() => {
            expect(api.updateNotificationSettings).toHaveBeenCalledWith(
                mockSiteID,
                expect.objectContaining({
                    highHomeLoadAlert: 'medium',
                })
            );
        });
    });

    it('renders Recommended alert mode by default for new users and saves recommended settings', async () => {
        (api.fetchNotificationSubscriptions as any).mockResolvedValue({
            subscriptions: [
                {
                    id: 'sub-iphone',
                    endpoint: 'https://fcm.googleapis.com/fcm/send/sub-iphone',
                    keys: { p256dh: 'k1', auth: 'a1' },
                    userAgent: 'iPhone',
                },
            ],
            notificationsEnabled: true,
        });

        const mockSettings = {
            notifications: {
                [mockUserID]: {
                    morningSummaryEnabled: false,
                    morningSummaryHour: 7,
                    morningSummaryFlavor: 'home_planner',
                },
            },
        } as any;

        render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID={mockSiteID}
                siteName={mockSiteName}
                settings={mockSettings}
                currentUserID={mockUserID}
                onSaved={mockOnSaved}
            />
        );

        await waitFor(() => {
            expect(screen.getByRole('button', { name: 'Recommended' })).toHaveClass('active');
        });
        expect(screen.getByLabelText('Real-Time Alert Sensitivity')).toBeInTheDocument();
        expect(screen.getByText(/plus newly added alerts automatically/i)).toBeInTheDocument();
        expect(screen.getByRole('button', { name: /Customize individual alerts\.\.\./i })).toBeInTheDocument();
        expect(screen.queryByRole('switch', { name: /Grid Outage & Restoration/i })).not.toBeInTheDocument();


        // Click Save Preferences
        fireEvent.click(screen.getByRole('button', { name: /Save Preferences/i }));

        await waitFor(() => {
            expect(api.updateNotificationSettings).toHaveBeenCalledWith(
                mockSiteID,
                expect.objectContaining({
                    allAlertSensitivity: 'medium',
                })
            );
            expect(mockOnSaved).toHaveBeenCalled();
            expect(mockOnClose).toHaveBeenCalled();
        });
    });

    it('allows toggling between Recommended and Custom mode and back', async () => {
        (api.fetchNotificationSubscriptions as any).mockResolvedValue({
            subscriptions: [
                {
                    id: 'sub-iphone',
                    endpoint: 'https://fcm.googleapis.com/fcm/send/sub-iphone',
                    keys: { p256dh: 'k1', auth: 'a1' },
                    userAgent: 'iPhone',
                },
            ],
            notificationsEnabled: true,
        });

        const mockSettings = {
            notifications: {
                [mockUserID]: {
                    allAlertSensitivity: 'medium',
                },
            },
        } as any;

        render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID={mockSiteID}
                siteName={mockSiteName}
                settings={mockSettings}
                currentUserID={mockUserID}
            />
        );

        await waitFor(() => {
            expect(screen.getByRole('button', { name: 'Recommended' })).toHaveClass('active');
        });

        // Click "Custom" mode button
        fireEvent.click(screen.getByRole('button', { name: 'Custom' }));

        // Now Custom mode is active, showing individual toggles
        expect(screen.getByRole('button', { name: 'Custom' })).toHaveClass('active');
        expect(screen.getByRole('switch', { name: /Grid Outage & Restoration/i })).toBeInTheDocument();

        // Click "Recommended" mode button to switch back
        fireEvent.click(screen.getByRole('button', { name: 'Recommended' }));

        // Now back in Recommended mode
        expect(screen.getByRole('button', { name: 'Recommended' })).toHaveClass('active');
        expect(screen.getByLabelText('Real-Time Alert Sensitivity')).toBeInTheDocument();
        expect(screen.queryByRole('switch', { name: /Grid Outage & Restoration/i })).not.toBeInTheDocument();
    });

    it('allows selecting Disabled for real-time alerts and saves allAlertSensitivity as disabled', async () => {
        (api.fetchNotificationSubscriptions as any).mockResolvedValue({
            subscriptions: [
                {
                    id: 'sub-iphone',
                    endpoint: 'https://fcm.googleapis.com/fcm/send/sub-iphone',
                    keys: { p256dh: 'k1', auth: 'a1' },
                    userAgent: 'iPhone',
                },
            ],
            notificationsEnabled: true,
        });

        const mockSettings = {
            notifications: {
                [mockUserID]: {
                    allAlertSensitivity: 'medium',
                },
            },
        } as any;

        render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID={mockSiteID}
                siteName={mockSiteName}
                settings={mockSettings}
                currentUserID={mockUserID}
                onSaved={mockOnSaved}
            />
        );

        const user = userEvent.setup();

        await waitFor(() => {
            expect(screen.getByRole('button', { name: 'Recommended' })).toHaveClass('active');
        });

        // Click the sensitivity select trigger
        const trigger = screen.getByLabelText('Real-Time Alert Sensitivity');
        await user.click(trigger);

        // Select "Disabled"
        const disabledOption = await screen.findByRole('option', { name: 'Disabled' });
        await user.click(disabledOption);

        // Verification of disabled description
        await waitFor(() => {
            expect(screen.getByText(/All real-time push alerts are muted/i)).toBeInTheDocument();
        });

        // Save Preferences
        fireEvent.click(screen.getByRole('button', { name: /Save Preferences/i }));

        await waitFor(() => {
            expect(api.updateNotificationSettings).toHaveBeenCalledWith(
                mockSiteID,
                expect.objectContaining({
                    allAlertSensitivity: 'disabled',
                })
            );
            expect(mockOnSaved).toHaveBeenCalled();
            expect(mockOnClose).toHaveBeenCalled();
        });
    });

    it('normalizes disabled per-alert sensitivities to empty strings when switching from Disabled to Custom', async () => {
        (api.fetchNotificationSubscriptions as any).mockResolvedValue({
            subscriptions: [
                {
                    id: 'sub-iphone',
                    endpoint: 'https://fcm.googleapis.com/fcm/send/sub-iphone',
                    keys: { p256dh: 'k1', auth: 'a1' },
                    userAgent: 'iPhone',
                },
            ],
            notificationsEnabled: true,
        });

        const mockSettings = {
            notifications: {
                [mockUserID]: {
                    allAlertSensitivity: 'disabled',
                    priceSpikeAlert: 'disabled',
                    solarUnderproductionAlert: 'disabled',
                    highHomeLoadAlert: 'disabled',
                },
            },
        } as any;

        render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID={mockSiteID}
                siteName={mockSiteName}
                settings={mockSettings}
                currentUserID={mockUserID}
                onSaved={mockOnSaved}
            />
        );

        await waitFor(() => {
            expect(screen.getByRole('button', { name: 'Recommended' })).toHaveClass('active');
        });

        // Switch from Recommended ("disabled") to Custom
        fireEvent.click(screen.getByRole('button', { name: 'Custom' }));

        expect(screen.getByRole('button', { name: 'Custom' })).toHaveClass('active');

        // Save Preferences
        fireEvent.click(screen.getByRole('button', { name: /Save Preferences/i }));

        await waitFor(() => {
            expect(api.updateNotificationSettings).toHaveBeenCalledWith(
                mockSiteID,
                expect.objectContaining({
                    allAlertSensitivity: '',
                    priceSpikeAlert: '',
                    solarUnderproductionAlert: '',
                    highHomeLoadAlert: '',
                })
            );
            expect(mockOnSaved).toHaveBeenCalled();
            expect(mockOnClose).toHaveBeenCalled();
        });
    });

    it('renders Android browser guidance banner when visiting on Android in browser tab and hides when standalone', async () => {
        vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue('Mozilla/5.0 (Linux; Android 14; Pixel 8)');
        window.matchMedia = vi.fn().mockReturnValue({ matches: false });

        (api.fetchNotificationSubscriptions as any).mockResolvedValue({
            subscriptions: [],
            notificationsEnabled: true,
        });

        const mockSettings = {
            notifications: {
                [mockUserID]: {},
            },
        } as any;

        const { unmount } = render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID={mockSiteID}
                siteName={mockSiteName}
                settings={mockSettings}
                currentUserID={mockUserID}
            />
        );

        await waitFor(() => {
            const banner = screen.getByTestId('android-browser-banner');
            expect(banner).toBeInTheDocument();
            expect(banner).toHaveTextContent('Android Alert Reliability');
            expect(banner).toHaveTextContent(/Chrome may drop some notifications/i);
            expect(banner).toHaveTextContent(/Install and Create Shortcut/i);
        });

        unmount();

        // When in standalone mode, the banner should not render
        window.matchMedia = vi.fn().mockImplementation((query) => ({
            matches: query === '(display-mode: standalone)',
        }));

        render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID={mockSiteID}
                siteName={mockSiteName}
                settings={mockSettings}
                currentUserID={mockUserID}
            />
        );

        await waitFor(() => {
            expect(screen.queryByTestId('android-browser-banner')).not.toBeInTheDocument();
        });

        // When in browser tab but subscribed locally, banner should also not render
        window.matchMedia = vi.fn().mockReturnValue({ matches: false });
        const mockEndpoint = 'https://fcm.googleapis.com/fcm/send/android-sub';
        (navigator.serviceWorker.ready as any) = Promise.resolve({
            pushManager: {
                getSubscription: vi.fn().mockResolvedValue({
                    endpoint: mockEndpoint,
                    unsubscribe: vi.fn(),
                }),
            },
        });
        (api.fetchNotificationSubscriptions as any).mockResolvedValue({
            subscriptions: [
                {
                    endpoint: mockEndpoint,
                    userAgent: 'Mozilla/5.0 (Linux; Android 14; Pixel 8)',
                    tsCreated: '2026-10-02T10:00:00Z',
                },
            ],
            notificationsEnabled: true,
        });

        render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID={mockSiteID}
                siteName={mockSiteName}
                settings={mockSettings}
                currentUserID={mockUserID}
            />
        );

        await waitFor(() => {
            expect(screen.queryByTestId('android-browser-banner')).not.toBeInTheDocument();
        });
    });

    it('shows Install RateRudder button in Android banner when install prompt is available', async () => {
        vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue('Mozilla/5.0 (Linux; Android 14; Pixel 8)');
        window.matchMedia = vi.fn().mockReturnValue({ matches: false });
        (api.fetchNotificationSubscriptions as any).mockResolvedValue({
            subscriptions: [],
            notificationsEnabled: true,
        });

        const promptMock = vi.fn().mockResolvedValue(undefined);
        const fakePrompt = {
            preventDefault: vi.fn(),
            prompt: promptMock,
            userChoice: Promise.resolve({ outcome: 'accepted', platform: 'android' }),
        } as any;
        setDeferredInstallPrompt(fakePrompt);

        const { unmount } = render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID={mockSiteID}
                siteName={mockSiteName}
                settings={{} as any}
                currentUserID={mockUserID}
            />
        );

        await waitFor(() => {
            expect(screen.getByTestId('install-app-btn')).toBeInTheDocument();
            expect(screen.getByRole('button', { name: /Install RateRudder/i })).toBeInTheDocument();
        });

        await act(async () => {
            fireEvent.click(screen.getByTestId('install-app-btn'));
        });
        expect(promptMock).toHaveBeenCalled();

        unmount();
        setDeferredInstallPrompt(null);
    });

    it('displays RateRudder App (Android) when device is installed WebAPK', async () => {
        vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue('Mozilla/5.0 (Linux; Android 14; Pixel 8)');
        window.matchMedia = vi.fn().mockImplementation((query) => ({
            matches: query === '(display-mode: standalone)',
        }));

        const webapkEndpoint = 'https://fcm.googleapis.com/fcm/send/webapk-sub';
        const browserEndpoint = 'https://fcm.googleapis.com/fcm/send/browser-sub';

        (navigator.serviceWorker.ready as any) = Promise.resolve({
            pushManager: {
                getSubscription: vi.fn().mockResolvedValue({
                    endpoint: webapkEndpoint,
                    unsubscribe: vi.fn(),
                }),
            },
        });

        (api.fetchNotificationSubscriptions as any).mockResolvedValue({
            subscriptions: [
                {
                    endpoint: webapkEndpoint,
                    userAgent: 'Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Mobile Safari/537.36',
                    appType: 'webapk',
                    tsCreated: '2026-10-02T10:00:00Z',
                },
                {
                    endpoint: browserEndpoint,
                    userAgent: 'Mozilla/5.0 (Linux; Android 14; Pixel 8) Chrome/120.0.0.0 Mobile',
                    tsCreated: '2026-10-01T10:00:00Z',
                },
            ],
            notificationsEnabled: true,
        });

        const mockSettings = {
            notifications: {
                [mockUserID]: {},
            },
        } as any;

        render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID={mockSiteID}
                siteName={mockSiteName}
                settings={mockSettings}
                currentUserID={mockUserID}
            />
        );

        await waitFor(() => {
            const deviceNames = screen.getAllByText(/Android/);
            expect(deviceNames.some((el) => el.textContent === 'RateRudder App (Android)')).toBe(true);
            expect(deviceNames.some((el) => el.textContent === 'Chrome on Android')).toBe(true);
        });
    });

    it('scopes modal to device subscriptions and prompts to select a site when siteID is ALL', async () => {
        (api.fetchNotificationSubscriptions as any).mockResolvedValue({
            subscriptions: [
                {
                    id: 'sub-iphone',
                    endpoint: 'https://fcm.googleapis.com/fcm/send/sub-iphone',
                    keys: { p256dh: 'k1', auth: 'a1' },
                    userAgent: 'Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X)',
                    tsCreated: '2026-09-02T08:00:00Z',
                },
            ],
            notificationsEnabled: true,
        });

        render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID="ALL"
                siteName="ALL"
                settings={null}
                currentUserID={mockUserID}
                onSaved={mockOnSaved}
            />
        );

        await waitFor(() => {
            expect(screen.getByText('Notifications')).toBeInTheDocument();
            expect(screen.getByText('Subscribed Devices (1 of 10)')).toBeInTheDocument();
            expect(screen.getByTestId('select-site-prompt')).toHaveTextContent(/Select a site to configure alert preferences/i);
        });

        // Subtitle, site-scoped alert forms, and Save Preferences button are hidden
        expect(screen.queryByText(/Configuring alerts for/i)).not.toBeInTheDocument();
        expect(screen.queryByTestId('devices-clarity-banner')).not.toBeInTheDocument();
        expect(screen.queryByText('Daily Summaries')).not.toBeInTheDocument();
        expect(screen.queryByText('Real-Time Alerts')).not.toBeInTheDocument();
        expect(screen.queryByText('Quiet Hours')).not.toBeInTheDocument();
        expect(screen.queryByRole('button', { name: /Save Preferences/i })).not.toBeInTheDocument();

        // Push subscription controls remain active in Overview
        const subscribeBtn = screen.getByRole('button', { name: /Subscribe this device to notifications/i });
        expect(subscribeBtn).not.toBeDisabled();
        fireEvent.click(subscribeBtn);

        await waitFor(() => {
            expect(api.subscribePushNotification).toHaveBeenCalledTimes(1);
        });

        // Removing a subscribed device also remains active in Overview
        const removeBtn = screen.getByRole('button', { name: 'Remove' });
        fireEvent.click(removeBtn);

        await waitFor(() => {
            expect(api.unsubscribePushNotification).toHaveBeenCalledWith('https://fcm.googleapis.com/fcm/send/sub-iphone');
        });

        expect(api.updateNotificationSettings).not.toHaveBeenCalled();
    });

    it('uses default settings instead of another user entry when currentUserID has no saved preferences', async () => {
        (api.fetchNotificationSubscriptions as any).mockResolvedValue({
            subscriptions: [
                {
                    id: 'sub-iphone',
                    endpoint: 'https://fcm.googleapis.com/fcm/send/sub-iphone',
                    keys: { p256dh: 'k1', auth: 'a1' },
                    userAgent: 'iPhone',
                },
            ],
            notificationsEnabled: true,
        });

        const mockSettings = {
            notifications: {
                'other-user-999': {
                    morningSummaryEnabled: true,
                    morningSummaryHour: 9,
                    morningSummaryFlavor: 'executive',
                    eveningSummaryEnabled: true,
                    eveningSummaryHour: 21,
                    eveningSummaryFlavor: 'pilot',
                    gridOutageAlert: false,
                },
            },
        } as any;

        render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID={mockSiteID}
                siteName={mockSiteName}
                settings={mockSettings}
                currentUserID={mockUserID}
                onSaved={mockOnSaved}
            />
        );

        const morningSwitch = await screen.findByRole('switch', { name: /Daily Morning Summary/i });
        const eveningSwitch = screen.getByRole('switch', { name: /Daily Evening Summary/i });
        expect(morningSwitch).toHaveAttribute('aria-checked', 'false');
        expect(eveningSwitch).toHaveAttribute('aria-checked', 'false');

        fireEvent.click(screen.getByRole('button', { name: /Save Preferences/i }));

        await waitFor(() => {
            expect(api.updateNotificationSettings).toHaveBeenCalledWith(
                mockSiteID,
                expect.objectContaining({
                    morningSummaryEnabled: false,
                    morningSummaryHour: 7,
                    morningSummaryFlavor: 'home_planner',
                    eveningSummaryEnabled: false,
                    eveningSummaryHour: 20,
                    eveningSummaryFlavor: 'home_planner',
                    gridOutageAlert: true,
                })
            );
        });
    });

    it('falls back to first notifications entry when currentUserID is empty', async () => {
        (api.fetchNotificationSubscriptions as any).mockResolvedValue({
            subscriptions: [
                {
                    id: 'sub-iphone',
                    endpoint: 'https://fcm.googleapis.com/fcm/send/sub-iphone',
                    keys: { p256dh: 'k1', auth: 'a1' },
                    userAgent: 'iPhone',
                },
            ],
            notificationsEnabled: true,
        });

        const mockSettings = {
            notifications: {
                'legacy-user': {
                    morningSummaryEnabled: true,
                    morningSummaryHour: 9,
                    morningSummaryFlavor: 'executive',
                },
            },
        } as any;

        render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID={mockSiteID}
                siteName={mockSiteName}
                settings={mockSettings}
                currentUserID=""
            />
        );

        const morningSwitch = await screen.findByRole('switch', { name: /Daily Morning Summary/i });
        expect(morningSwitch).toHaveAttribute('aria-checked', 'true');
    });

    it('disables subscribing when the 10-device cap is reached', async () => {
        const tenDevices = Array.from({ length: 10 }, (_, i) => ({
            id: `sub-${i}`,
            endpoint: `https://fcm.googleapis.com/fcm/send/device-${i}`,
            keys: { p256dh: 'k1', auth: 'a1' },
            userAgent: 'Macintosh Chrome',
        }));
        (api.fetchNotificationSubscriptions as any).mockResolvedValue({
            subscriptions: tenDevices,
            notificationsEnabled: true,
        });

        render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID={mockSiteID}
                siteName={mockSiteName}
                settings={null}
                currentUserID={mockUserID}
            />
        );

        expect(await screen.findByText('Subscribed Devices (10 of 10)')).toBeInTheDocument();
        const subscribeBtn = screen.getByRole('button', { name: /Maximum of 10 devices reached/i });
        expect(subscribeBtn).toBeDisabled();
        expect(screen.getByTestId('device-limit-notice')).toBeInTheDocument();
    });

    it('rolls back newly created PushManager subscription when server registration fails', async () => {
        const unsubscribeRollback = vi.fn().mockResolvedValue(true);
        mockPushManager.getSubscription.mockResolvedValue(null);
        mockPushManager.subscribe.mockResolvedValue({
            endpoint: 'https://fcm.googleapis.com/fcm/send/failed-sub',
            unsubscribe: unsubscribeRollback,
            toJSON: () => ({ keys: { p256dh: 'mock-p256dh', auth: 'mock-auth' } }),
        });
        (api.subscribePushNotification as any).mockRejectedValueOnce(new Error('Maximum of 10 push subscriptions reached'));

        render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID={mockSiteID}
                siteName={mockSiteName}
                settings={null}
                currentUserID={mockUserID}
            />
        );

        const subscribeBtn = await screen.findByRole('button', { name: /Subscribe this device to notifications/i });
        fireEvent.click(subscribeBtn);

        expect(await screen.findByText(/Maximum of 10 push subscriptions reached/i)).toBeInTheDocument();
        expect(unsubscribeRollback).toHaveBeenCalledTimes(1);
    });

    it('reloads site settings and calls onSaved after subscribing and after removing a device', async () => {
        const localEndpoint = 'https://fcm.googleapis.com/fcm/send/new-device-sub';
        (api.fetchNotificationSubscriptions as any)
            .mockResolvedValueOnce({ subscriptions: [], notificationsEnabled: true })
            .mockResolvedValueOnce({
                subscriptions: [{ endpoint: localEndpoint, keys: { p256dh: 'p', auth: 'a' }, userAgent: 'Chrome on Mac' }],
                notificationsEnabled: true,
            })
            .mockResolvedValueOnce({ subscriptions: [], notificationsEnabled: true });

        (api.fetchSettings as any).mockResolvedValue({
            notifications: {
                [mockUserID]: {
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
                },
            },
        });

        render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID={mockSiteID}
                siteName={mockSiteName}
                settings={{ notifications: {} } as any}
                currentUserID={mockUserID}
                onSaved={mockOnSaved}
            />
        );

        const subscribeBtn = await screen.findByRole('button', { name: /Subscribe this device to notifications/i });
        fireEvent.click(subscribeBtn);

        await waitFor(() => {
            expect(api.subscribePushNotification).toHaveBeenCalledTimes(1);
            expect(mockOnSaved).toHaveBeenCalledTimes(1);
            expect(api.fetchSettings).toHaveBeenCalledWith(mockSiteID);
            expect(screen.getByTestId('realtime-active-pill')).toHaveTextContent(/Active • Auto-saved on subscribe/i);
        });

        // Removing the device also refreshes settings and preserves saved preferences
        const removeBtn = await screen.findByRole('button', { name: 'Remove' });
        fireEvent.click(removeBtn);

        await waitFor(() => {
            expect(api.unsubscribePushNotification).toHaveBeenCalledWith(localEndpoint);
            expect(mockOnSaved).toHaveBeenCalledTimes(2);
        });
    });

    it('renders inline site selector in All Sites Overview, prefixes multi-site previews, guards unsaved changes on site switch, and saves per-site settings', async () => {
        const user = userEvent.setup();
        const confirmSpy = vi.spyOn(window, 'confirm');
        (api.fetchNotificationSubscriptions as any).mockResolvedValue({
            subscriptions: [
                {
                    id: 'sub-1',
                    endpoint: 'https://fcm.googleapis.com/fcm/send/sub-1',
                    keys: { p256dh: 'k1', auth: 'a1' },
                    userAgent: 'Macintosh Chrome',
                },
            ],
            notificationsEnabled: true,
        });

        (api.fetchSettings as any).mockImplementation(async (id: string) => {
            if (id === 'tahoe') {
                return {
                    notifications: {
                        [mockUserID]: {
                            allAlertSensitivity: 'high',
                            morningSummaryEnabled: true,
                            morningSummaryHour: 8,
                            morningSummaryFlavor: 'home_planner',
                        },
                    },
                };
            }
            return {
                notifications: {
                    [mockUserID]: {
                        allAlertSensitivity: 'medium',
                        morningSummaryEnabled: true,
                        morningSummaryHour: 7,
                        morningSummaryFlavor: 'home_planner',
                    },
                },
            };
        });

        render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID="ALL"
                siteName="ALL"
                sites={[
                    { id: 'home', name: 'Main Residence' },
                    { id: 'tahoe', name: 'Tahoe Cabin' },
                ]}
                settings={null}
                currentUserID={mockUserID}
                onSaved={mockOnSaved}
            />
        );

        const siteSelect = await screen.findByTestId('modal-site-select');
        expect(siteSelect).toHaveTextContent('Main Residence');
        expect(screen.queryByTestId('select-site-prompt')).not.toBeInTheDocument();

        // Check multi-site [SiteName] prefix in Morning Summary live preview
        fireEvent.click(await screen.findByRole('button', { name: /Change morning summary settings/i }));
        expect(await screen.findByText('[Main Residence] ☀️ Great Solar Day Ahead')).toBeInTheDocument();

        // Make an unsaved edit and test Discard Changes button
        fireEvent.click(screen.getByRole('switch', { name: /Daily Evening Summary/i }));
        expect(screen.getByTestId('unsaved-changes-indicator')).toHaveTextContent('Unsaved changes for Main Residence');
        fireEvent.click(screen.getByRole('button', { name: /Discard Changes/i }));
        expect(screen.queryByTestId('unsaved-changes-indicator')).not.toBeInTheDocument();
        expect(mockOnClose).not.toHaveBeenCalled();

        // Make another unsaved edit and attempt to switch site inline: declining confirm stays on Main Residence
        fireEvent.click(screen.getByRole('switch', { name: /Daily Evening Summary/i }));
        confirmSpy.mockReturnValueOnce(false);
        await user.click(siteSelect);
        await user.click(await screen.findByRole('option', { name: 'Tahoe Cabin' }));
        expect(confirmSpy).toHaveBeenCalledTimes(1);
        expect(siteSelect).toHaveTextContent('Main Residence');

        // Confirming site switch loads Tahoe Cabin preferences
        confirmSpy.mockReturnValueOnce(true);
        await user.click(siteSelect);
        await user.click(await screen.findByRole('option', { name: 'Tahoe Cabin' }));
        await waitFor(() => {
            expect(siteSelect).toHaveTextContent('Tahoe Cabin');
            expect(api.fetchSettings).toHaveBeenCalledWith('tahoe');
        });

        // Save preferences directly for Tahoe Cabin without leaving All Sites Overview
        fireEvent.click(screen.getByRole('button', { name: /Save Preferences/i }));
        await waitFor(() => {
            expect(api.updateNotificationSettings).toHaveBeenCalledWith(
                'tahoe',
                expect.objectContaining({
                    allAlertSensitivity: 'high',
                    morningSummaryEnabled: true,
                    morningSummaryHour: 8,
                })
            );
        });
        confirmSpy.mockRestore();
    });

    it('reverts activeSiteID and displays an error when inline site fetchSettings rejects, and disables Save Preferences on initial load failure', async () => {
        const user = userEvent.setup();
        (api.fetchNotificationSubscriptions as any).mockResolvedValue({
            subscriptions: [
                {
                    id: 'sub-1',
                    endpoint: 'https://fcm.googleapis.com/fcm/send/sub-1',
                    keys: { p256dh: 'k1', auth: 'a1' },
                    userAgent: 'Macintosh Chrome',
                },
            ],
            notificationsEnabled: true,
        });

        // 1. Initial load succeeds for Main Residence, then switching to Tahoe Cabin fails
        (api.fetchSettings as any).mockImplementation(async (id: string) => {
            if (id === 'tahoe') {
                throw new Error('Failed to reach Tahoe site');
            }
            return {
                notifications: {
                    [mockUserID]: {
                        allAlertSensitivity: 'low',
                        morningSummaryEnabled: true,
                        morningSummaryHour: 6,
                        morningSummaryFlavor: 'executive',
                    },
                },
            };
        });

        const { unmount } = render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID="ALL"
                siteName="ALL"
                sites={[
                    { id: 'home', name: 'Main Residence' },
                    { id: 'tahoe', name: 'Tahoe Cabin' },
                ]}
                settings={null}
                currentUserID={mockUserID}
                onSaved={mockOnSaved}
            />
        );

        const siteSelect = await screen.findByTestId('modal-site-select');
        await waitFor(() => {
            expect(siteSelect).toHaveTextContent('Main Residence');
            expect(screen.getByText(/6 AM • Executive Summary/i)).toBeInTheDocument();
        });

        await user.click(siteSelect);
        await user.click(await screen.findByRole('option', { name: 'Tahoe Cabin' }));

        // Error is surfaced and activeSiteID reverts to Main Residence so Save Preferences cannot overwrite Tahoe Cabin
        expect(await screen.findByText('Failed to reach Tahoe site')).toBeInTheDocument();
        expect(siteSelect).toHaveTextContent('Main Residence');

        fireEvent.click(screen.getByRole('button', { name: /Save Preferences/i }));
        await waitFor(() => {
            expect(api.updateNotificationSettings).toHaveBeenCalledWith(
                'home',
                expect.objectContaining({
                    allAlertSensitivity: 'low',
                    morningSummaryEnabled: true,
                    morningSummaryHour: 6,
                })
            );
        });
        expect(api.updateNotificationSettings).not.toHaveBeenCalledWith('tahoe', expect.anything());

        unmount();

        // 2. Initial open load rejection sets siteLoadError and disables Save Preferences
        (api.fetchSettings as any).mockRejectedValueOnce(new Error('Initial site load failed'));

        render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID="ALL"
                siteName="ALL"
                sites={[
                    { id: 'home', name: 'Main Residence' },
                    { id: 'tahoe', name: 'Tahoe Cabin' },
                ]}
                settings={null}
                currentUserID={mockUserID}
                onSaved={mockOnSaved}
            />
        );

        expect(await screen.findByText('Initial site load failed')).toBeInTheDocument();
        const saveBtn = screen.getByRole('button', { name: /Save Preferences/i });
        expect(saveBtn).toBeDisabled();
    });

    it('ignores out-of-order fetchSettings responses during rapid inline site switches', async () => {
        const user = userEvent.setup();
        (api.fetchNotificationSubscriptions as any).mockResolvedValue({
            subscriptions: [
                {
                    id: 'sub-1',
                    endpoint: 'https://fcm.googleapis.com/fcm/send/sub-1',
                    keys: { p256dh: 'k1', auth: 'a1' },
                    userAgent: 'Macintosh Chrome',
                },
            ],
            notificationsEnabled: true,
        });

        let resolveSiteB!: (val: any) => void;
        let resolveSiteC!: (val: any) => void;

        (api.fetchSettings as any).mockImplementation((id: string) => {
            if (id === 'site-b') {
                return new Promise((resolve) => {
                    resolveSiteB = resolve;
                });
            }
            if (id === 'site-c') {
                return new Promise((resolve) => {
                    resolveSiteC = resolve;
                });
            }
            return Promise.resolve({
                notifications: {
                    [mockUserID]: {
                        allAlertSensitivity: 'medium',
                        morningSummaryEnabled: true,
                        morningSummaryHour: 7,
                        morningSummaryFlavor: 'home_planner',
                    },
                },
            });
        });

        render(
            <NotificationModal
                open={true}
                onClose={mockOnClose}
                siteID="ALL"
                siteName="ALL"
                sites={[
                    { id: 'site-a', name: 'Site A' },
                    { id: 'site-b', name: 'Site B' },
                    { id: 'site-c', name: 'Site C' },
                ]}
                settings={null}
                currentUserID={mockUserID}
                onSaved={mockOnSaved}
            />
        );

        const siteSelect = await screen.findByTestId('modal-site-select');
        await waitFor(() => {
            expect(siteSelect).toHaveTextContent('Site A');
            expect(screen.getByText(/7 AM • Home Planner/i)).toBeInTheDocument();
        });

        // Switch Site A -> Site B (in flight) -> Site C (in flight)
        await user.click(siteSelect);
        await user.click(await screen.findByRole('option', { name: 'Site B' }));
        expect(screen.getByText(/Loading preferences for Site B/i)).toBeInTheDocument();

        await user.click(siteSelect);
        await user.click(await screen.findByRole('option', { name: 'Site C' }));
        expect(screen.getByText(/Loading preferences for Site C/i)).toBeInTheDocument();

        // Resolve Site C first (9 AM • Autonomous Pilot)
        await act(async () => {
            resolveSiteC({
                notifications: {
                    [mockUserID]: {
                        allAlertSensitivity: 'high',
                        morningSummaryEnabled: true,
                        morningSummaryHour: 9,
                        morningSummaryFlavor: 'pilot',
                    },
                },
            });
        });

        await waitFor(() => {
            expect(siteSelect).toHaveTextContent('Site C');
            expect(screen.getByText(/9 AM • Autonomous Pilot/i)).toBeInTheDocument();
        });

        // Now resolve Site B late (5 AM • Metrics Heavy) — must be ignored!
        await act(async () => {
            resolveSiteB({
                notifications: {
                    [mockUserID]: {
                        allAlertSensitivity: 'low',
                        morningSummaryEnabled: true,
                        morningSummaryHour: 5,
                        morningSummaryFlavor: 'metrics_heavy',
                    },
                },
            });
        });

        expect(siteSelect).toHaveTextContent('Site C');
        expect(screen.getByText(/9 AM • Autonomous Pilot/i)).toBeInTheDocument();
        expect(screen.queryByText(/5 AM • Metrics Heavy/i)).not.toBeInTheDocument();
    });
});

