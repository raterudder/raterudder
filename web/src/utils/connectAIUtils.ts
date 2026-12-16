export const buildSummaryUrl = (origin: string, token: string): string =>
    `${origin}/api/agent/summary?token=${encodeURIComponent(token)}`;

export const buildMcpPrompt = (origin: string): string =>
    `Connect to my RateRudder home energy account using the remote MCP server at ${origin}/mcp (read-only OAuth). Once connected, summarize my current battery charge, solar forecast, electricity rates, and recent savings.`;

export const buildOtherSummaryPrompt = (summaryUrl: string): string =>
    `Fetch my live RateRudder home energy data from ${summaryUrl} and summarize my current battery charge, solar forecast, electricity rates, and recent savings.`;
