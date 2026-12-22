import { clampContent } from "#/utils/text";

const compactTokenFormatter = new Intl.NumberFormat("en-US", {
	notation: "compact",
	maximumFractionDigits: 1,
});

/** Formats a token count compactly, such as `22.5M`. */
export const roundTokenDisplay = (tokens: number) =>
	compactTokenFormatter.format(tokens);

/** Longest excerpt of user text that a control's accessible name repeats. */
export const ACCESSIBLE_NAME_CONTEXT_MAX_CHARS = 40;

/** Accessible name suffix that tells repeated controls apart by prompt. */
export const promptAccessibleNameSuffix = (prompt: string) =>
	`for prompt: ${clampContent(prompt, ACCESSIBLE_NAME_CONTEXT_MAX_CHARS)}`;

export const roundDurationDisplay = (duration: number) => {
	if (duration >= 1000) {
		return `${(duration / 1000).toFixed(1)}s`;
	}
	return `${duration.toFixed(0)}ms`;
};

export const getProviderDisplayName = (provider: string) => {
	switch (provider) {
		case "anthropic":
			return "Anthropic";
		case "openai":
			return "OpenAI";
		case "google":
			return "Google";
		case "azure":
			return "Azure OpenAI";
		case "bedrock":
			return "AWS Bedrock";
		case "copilot":
			return "GitHub Copilot";
		case "openai-compat":
			return "OpenAI-compatible";
		case "openrouter":
			return "OpenRouter";
		case "vercel":
			return "Vercel";
		default: {
			if (!provider) {
				return "Unknown";
			}
			return provider.charAt(0).toUpperCase() + provider.slice(1);
		}
	}
};
