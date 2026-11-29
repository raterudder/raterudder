/* eslint-disable @typescript-eslint/no-explicit-any */
import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import BetaInterstitialPage from './BetaInterstitialPage';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { useLocation } from 'wouter';
import { submitInterest, fetchUtilities, fetchESSList } from '../api';

// Mock wouter
vi.mock('wouter', () => ({
    useLocation: vi.fn(),
}));

// Mock api
vi.mock('../api', () => ({
    submitInterest: vi.fn(),
    fetchUtilities: vi.fn(),
    fetchESSList: vi.fn(),
}));

describe('BetaInterstitialPage Component', () => {
    beforeEach(() => {
        vi.mocked(fetchUtilities).mockResolvedValue([
            { id: 'ameren', name: 'Ameren' },
            { id: 'comed', name: 'Commonwealth Edison (ComEd)' }
        ] as any);
        vi.mocked(fetchESSList).mockResolvedValue([
            { id: 'franklin', name: 'FranklinWH' },
            { id: 'tesla', name: 'Tesla' }
        ] as any);
    });

    it('renders the initial state', async () => {
        (useLocation as ReturnType<typeof vi.fn>).mockReturnValue(['/welcome', vi.fn()]);
        render(<BetaInterstitialPage />);

        await waitFor(() => {
            expect(screen.getByText('Utility Provider')).toBeInTheDocument();
        });

        expect(screen.getByText('RateRudder Beta')).toBeInTheDocument();
        expect(screen.getByText('Utility Provider')).toBeInTheDocument();
        expect(screen.getByText('Battery System')).toBeInTheDocument();

        // Interest form and success message should not be present initially
        expect(screen.queryByText(/Utility Provider Name/i)).not.toBeInTheDocument();
        expect(screen.queryByText(/Success!/i)).not.toBeInTheDocument();
    });

    it('shows interest form and allows submission when "Other" is selected', async () => {
        const user = userEvent.setup();
        (useLocation as ReturnType<typeof vi.fn>).mockReturnValue(['/welcome', vi.fn()]);
        vi.mocked(submitInterest).mockResolvedValue(undefined);
        render(<BetaInterstitialPage />);

        // Wait to load lists
        await waitFor(() => {
            expect(screen.getByRole('combobox', { name: /Utility Provider/i })).not.toBeDisabled();
        });

        const utilitySelect = screen.getByRole('combobox', { name: /Utility Provider/i });
        await user.click(utilitySelect);

        const otherOption = await screen.findByRole('option', { name: 'Other' });
        await user.click(otherOption);

        await waitFor(() => {
            expect(screen.getByText(/Utility Provider Name/i)).toBeInTheDocument();
            expect(screen.getByPlaceholderText(/e.g. PG&E/i)).toBeInTheDocument();
        });

        const providerInput = screen.getByPlaceholderText(/e.g. PG&E/i);
        await user.type(providerInput, 'Test Utility');

        const submitBtn = screen.getByRole('button', { name: /Express Interest/i });
        await user.click(submitBtn);

        await waitFor(() => {
            expect(submitInterest).toHaveBeenCalledWith(expect.objectContaining({
                utility: 'other',
                utilityProviderName: 'Test Utility'
            }));
            expect(screen.getByText(/Success!/i)).toBeInTheDocument();
            expect(screen.getByText(/We've received your interest!/i)).toBeInTheDocument();
        });

        // Verify inputs are hidden on success
        expect(screen.queryByRole('combobox', { name: /Utility Provider/i })).not.toBeInTheDocument();
        expect(screen.queryByPlaceholderText(/e.g. PG&E/i)).not.toBeInTheDocument();
        expect(screen.queryByText(/To get started, please confirm your equipment/i)).not.toBeInTheDocument();
    });

    it('shows continue button when supported equipment is selected', async () => {
        const user = userEvent.setup();
        (useLocation as ReturnType<typeof vi.fn>).mockReturnValue(['/welcome', vi.fn()]);
        render(<BetaInterstitialPage />);

        await waitFor(() => {
            expect(screen.getByRole('combobox', { name: /Utility Provider/i })).not.toBeDisabled();
        });

        const utilitySelect = screen.getByRole('combobox', { name: /Utility Provider/i });
        await user.click(utilitySelect);
        const amerenOption = await screen.findByRole('option', { name: 'Ameren' });
        await user.click(amerenOption);

        const batterySelect = screen.getByRole('combobox', { name: /Battery System/i });
        await user.click(batterySelect);
        const franklinOption = await screen.findByRole('option', { name: 'FranklinWH' });
        await user.click(franklinOption);

        await waitFor(() => {
            expect(screen.getByRole('button', { name: /start saving money/i })).toBeInTheDocument();
            expect(screen.queryByText(/We're currently in a limited beta/)).not.toBeInTheDocument();
        });
    });

    it('navigates to /new-site when continue button is clicked', async () => {
        const user = userEvent.setup();
        const navigateMock = vi.fn();
        (useLocation as ReturnType<typeof vi.fn>).mockReturnValue(['/welcome', navigateMock]);
        render(<BetaInterstitialPage />);

        await waitFor(() => {
            expect(screen.getByRole('combobox', { name: /Utility Provider/i })).not.toBeDisabled();
        });

        const utilitySelect = screen.getByRole('combobox', { name: /Utility Provider/i });
        await user.click(utilitySelect);
        const amerenOption = await screen.findByRole('option', { name: 'Ameren' });
        await user.click(amerenOption);

        const batterySelect = screen.getByRole('combobox', { name: /Battery System/i });
        await user.click(batterySelect);
        const franklinOption = await screen.findByRole('option', { name: 'FranklinWH' });
        await user.click(franklinOption);

        const continueButton = await screen.findByRole('button', { name: /start saving money/i });
        await user.click(continueButton);

        expect(navigateMock).toHaveBeenCalledWith('/new-site');
    });

    it('shows hidden ESS provider when present in enabled localStorage', async () => {
        const user = userEvent.setup();
        localStorage.setItem('enabled', 'enphase');
        vi.mocked(fetchESSList).mockResolvedValue([
            { id: 'franklin', name: 'FranklinWH' },
            { id: 'enphase', name: 'Enphase', hidden: true }
        ] as any);
        (useLocation as ReturnType<typeof vi.fn>).mockReturnValue(['/welcome', vi.fn()]);
        render(<BetaInterstitialPage />);

        await waitFor(() => {
            expect(screen.getByRole('combobox', { name: /Battery System/i })).toBeInTheDocument();
        });

        const batterySelect = screen.getByRole('combobox', { name: /Battery System/i });
        await user.click(batterySelect);

        expect(await screen.findByRole('option', { name: 'Enphase' })).toBeInTheDocument();
    });

    it('skips question dropdowns and goes straight to interest form when requestUtility=1 is present', async () => {
        const user = userEvent.setup();
        const originalLocation = window.location;
        Object.defineProperty(window, 'location', {
            configurable: true,
            value: { ...originalLocation, search: '?requestUtility=1' },
        });
        vi.mocked(submitInterest).mockResolvedValue(undefined);
        (useLocation as ReturnType<typeof vi.fn>).mockReturnValue(['/welcome', vi.fn()]);

        try {
            render(<BetaInterstitialPage />);

            expect(screen.getByText('Request Your Utility')).toBeInTheDocument();
            expect(screen.queryByRole('combobox', { name: /Utility Provider/i })).not.toBeInTheDocument();
            expect(screen.getByLabelText(/Utility Provider Name/i)).toBeInTheDocument();

            await user.type(screen.getByLabelText(/Utility Provider Name/i), 'Austin Energy');
            await user.click(screen.getByRole('button', { name: /Express Interest/i }));

            await waitFor(() => {
                expect(submitInterest).toHaveBeenCalledWith(expect.objectContaining({
                    utility: 'other',
                    utilityProviderName: 'Austin Energy',
                }));
                expect(screen.getByText(/Success!/i)).toBeInTheDocument();
            });
        } finally {
            Object.defineProperty(window, 'location', {
                configurable: true,
                value: originalLocation,
            });
        }
    });

    it('filters utility provider options when typing in interest form', async () => {
        const user = userEvent.setup();
        (useLocation as ReturnType<typeof vi.fn>).mockReturnValue(['/welcome', vi.fn()]);
        render(<BetaInterstitialPage />);

        const utilityInput = await screen.findByRole('combobox', { name: /Utility Provider/i });
        await user.type(utilityInput, 'Comed');
        expect(await screen.findByRole('option', { name: 'Commonwealth Edison (ComEd)' })).toBeInTheDocument();
        expect(screen.queryByText('No utilities found.')).not.toBeInTheDocument();

        await user.clear(utilityInput);
        await user.type(utilityInput, 'UnknownUtilityXYZ');
        expect(await screen.findByText('No utilities found.')).toBeInTheDocument();

        await user.clear(utilityInput);
        await user.type(utilityInput, 'Comed');
        await user.click(await screen.findByRole('option', { name: 'Commonwealth Edison (ComEd)' }));
        expect(utilityInput).toHaveValue('Commonwealth Edison (ComEd)');
    });
});
