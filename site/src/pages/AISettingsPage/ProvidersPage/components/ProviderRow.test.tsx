import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import type { AIProvider } from "#/api/typesGenerated";
import { Table, TableBody } from "#/components/Table/Table";
import {
	MockAIProviderCopilot,
	MockAIProviderOpenAI,
} from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import { ProviderRow } from "./ProviderRow";

const renderRow = (provider: AIProvider, onClick = vi.fn()) => {
	render(
		<Table aria-label="AI providers">
			<TableBody>
				<ProviderRow provider={provider} onClick={onClick} />
			</TableBody>
		</Table>,
	);
	return { onClick };
};

describe("ProviderRow", () => {
	it("does not trigger row click when activating the Agents unsupported badge", async () => {
		const user = userEvent.setup();
		const { onClick } = renderRow(MockAIProviderCopilot);
		const badge = screen.getByRole("button", {
			name: "Not supported in Agents",
		});

		badge.focus();
		await user.keyboard("{Enter}");
		await user.keyboard(" ");
		await user.click(badge);

		expect(onClick).not.toHaveBeenCalled();
	});

	it("exposes the warning text in the badge accessible name and does not trigger row click", async () => {
		const user = userEvent.setup();
		const { onClick } = renderRow({
			...MockAIProviderOpenAI,
			enabled: true,
			status: {
				warnings: [
					'Hostname "api.openai.com" is claimed by provider "first". AI Gateway Proxy excludes this provider from proxy routing.',
				],
			},
		});
		const badge = screen.getByRole("button", { name: /^Warning:/ });

		expect(badge).toHaveAccessibleName(
			expect.stringContaining("api.openai.com"),
		);

		badge.focus();
		await user.keyboard("{Enter}");
		await user.keyboard(" ");
		await user.click(badge);

		expect(onClick).not.toHaveBeenCalled();
	});
});
