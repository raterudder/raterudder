import { describe, it, expect, beforeEach, vi } from 'vitest';
import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { AppType } from '../api';
import { ConnectAIDialog } from './ConnectAIDialog';

describe('ConnectAIDialog', () => {
    const mockOnCreateApp = vi.fn();
    const mockOnOpenChange = vi.fn();

    beforeEach(() => {
        vi.clearAllMocks();
    });

    it('shows the combined MCP option by default with the MCP prompt', () => {
        render(
            <ConnectAIDialog
                open={true}
                onOpenChange={mockOnOpenChange}
                onCreateApp={mockOnCreateApp}
            />
        );

        expect(screen.getByTestId('connect-ai-option-mcp')).toHaveAttribute('aria-pressed', 'true');
        expect(screen.getByTestId('connect-ai-mcp-prompt')).toHaveTextContent('/mcp');
        expect(screen.getByText(/Claude, ChatGPT, Antigravity, Muse/i)).toBeInTheDocument();
    });

    it('shows Gemini web app custom connector instructions with the MCP URL', async () => {
        const user = userEvent.setup();

        render(
            <ConnectAIDialog
                open={true}
                onOpenChange={mockOnOpenChange}
                onCreateApp={mockOnCreateApp}
            />
        );

        await user.click(screen.getByTestId('connect-ai-option-gemini'));

        const steps = screen.getByTestId('connect-ai-gemini-steps');
        expect(steps).toHaveTextContent(/Gemini web app/i);
        expect(steps).toHaveTextContent(/Customize/i);
        expect(steps).toHaveTextContent(/Connectors/i);
        expect(steps).toHaveTextContent(/Add Custom/i);
        expect(screen.getByTestId('connect-ai-gemini-mcp-url')).toHaveTextContent(`${window.location.origin}/mcp`);
        expect(screen.getByRole('button', { name: /Copy MCP URL/i })).toBeInTheDocument();
        expect(mockOnCreateApp).not.toHaveBeenCalled();
    });

    it('starts Other Assistant with MCP and supports the named Summary URL fallback', async () => {
        const user = userEvent.setup();
        mockOnCreateApp.mockResolvedValue({
            token: 'rr_other_tok_1',
            app: { id: 'app-o1', siteID: 'site1', type: AppType.APIKey, name: 'Perplexity', tsCreated: '2026-01-03T00:00:00Z' },
        });

        render(
            <ConnectAIDialog
                open={true}
                onOpenChange={mockOnOpenChange}
                onCreateApp={mockOnCreateApp}
            />
        );

        await user.click(screen.getByTestId('connect-ai-option-other'));
        expect(screen.getByTestId('connect-ai-other-mcp-prompt')).toHaveTextContent('/mcp');

        await user.click(screen.getByTestId('other-fallback-toggle'));
        const nameInput = screen.getByLabelText(/App Name/i);
        await user.type(nameInput, 'Perplexity');
        await user.click(screen.getByTestId('create-other-key-btn'));

        await waitFor(() => {
            expect(mockOnCreateApp).toHaveBeenCalledWith('Perplexity');
            expect(screen.getByTestId('other-created-banner')).toHaveTextContent('Created key Perplexity');
            expect(screen.getByTestId('connect-ai-other-url-prompt')).toHaveTextContent('/api/agent/summary?token=rr_other_tok_1');
        });
    });

    it('shows an error message if creating a key fails', async () => {
        const user = userEvent.setup();
        mockOnCreateApp.mockRejectedValue(new Error('Quota exceeded'));

        render(
            <ConnectAIDialog
                open={true}
                onOpenChange={mockOnOpenChange}
                onCreateApp={mockOnCreateApp}
            />
        );

        await user.click(screen.getByTestId('connect-ai-option-other'));
        await user.click(screen.getByTestId('other-fallback-toggle'));
        await user.type(screen.getByLabelText(/App Name/i), 'Perplexity');
        await user.click(screen.getByTestId('create-other-key-btn'));

        expect(await screen.findByText('Quota exceeded')).toBeInTheDocument();
    });
});
