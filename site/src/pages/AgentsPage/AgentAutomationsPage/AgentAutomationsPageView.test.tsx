import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClientProvider } from "react-query";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";
import { chatAutomationPermissionKey } from "#/api/queries/chatAutomations";
import type { ChatAutomation } from "#/api/typesGenerated";
import { TooltipProvider } from "#/components/Tooltip/Tooltip";
import { ThemeOverride } from "#/contexts/ThemeProvider";
import {
	MockChatAutomation,
	MockEventChatAutomation,
	MockNewChatAutomation,
} from "#/testHelpers/chatEntities";
import { MockDefaultOrganization } from "#/testHelpers/entities";
import { createTestQueryClient } from "#/testHelpers/renderHelpers";
import themes, { DEFAULT_THEME } from "#/theme";
import { AgentAutomationsPageView } from "./AgentAutomationsPageView";

const renderView = (
	onDeleteAutomation: (automation: ChatAutomation) => void,
	automations: readonly ChatAutomation[] = [
		MockChatAutomation,
		MockNewChatAutomation,
	],
) =>
	render(
		<QueryClientProvider client={createTestQueryClient()}>
			<ThemeOverride theme={themes[DEFAULT_THEME]}>
				<MemoryRouter>
					<AgentAutomationsPageView
						now={Date.parse("2026-12-17T12:00:00Z")}
						automations={automations}
						organizations={[MockDefaultOrganization]}
						isLoading={false}
						loadErrors={[]}
						onRetry={vi.fn()}
						onMenuTrigger={vi.fn()}
						onDeleteAutomation={onDeleteAutomation}
						permissions={Object.fromEntries(
							automations.flatMap((automation) =>
								(["run", "update", "delete"] as const).map((action) => [
									chatAutomationPermissionKey(automation, action),
									true,
								]),
							),
						)}
						isCheckingPermissions={false}
						permissionsError={null}
						onRetryPermissions={vi.fn()}
						onFocusLost={vi.fn()}
					/>
				</MemoryRouter>
			</ThemeOverride>
		</QueryClientProvider>,
		{ wrapper: TooltipProvider },
	);

describe("AgentAutomationsPageView", () => {
	it.each([
		{ filter: "status:disabled", selected: MockNewChatAutomation },
		{ filter: "release", selected: MockNewChatAutomation },
		{ filter: "09:00 AM, only on Friday UTC", selected: MockNewChatAutomation },
		{
			filter: `owner:${MockChatAutomation.owner.username}`,
			selected: MockChatAutomation,
		},
		{ filter: "status:enabled", selected: MockChatAutomation },
		{
			filter: "pull_request.opened",
			selected: MockEventChatAutomation,
			automations: [MockChatAutomation, MockEventChatAutomation],
		},
	])(
		"filters $filter before invoking the selected row action",
		async ({ filter, selected, automations }) => {
			const user = userEvent.setup();
			const onDeleteAutomation = vi.fn();
			renderView(onDeleteAutomation, automations);
			await user.type(
				screen.getByRole("combobox", { name: /Search and filter automations/ }),
				`${filter}{Enter}`,
			);
			await user.click(
				screen.getByRole("button", { name: /More actions for/ }),
			);
			await user.click(screen.getByRole("menuitem", { name: "Delete…" }));
			await waitFor(() =>
				expect(onDeleteAutomation).toHaveBeenCalledExactlyOnceWith(selected),
			);
		},
	);
});
