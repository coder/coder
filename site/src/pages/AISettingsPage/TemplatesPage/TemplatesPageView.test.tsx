import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import type { UseFilterResult } from "#/components/Filter/Filter";
import { getDefaultFilterProps } from "#/components/Filter/storyHelpers";
import {
	MockDefaultOrganization,
	MockNoPermissions,
	MockUserOwner,
} from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import { TemplatesPageView } from "./TemplatesPageView";

vi.mock("#/hooks/useAuthenticated", () => ({
	useAuthenticated: () => ({
		user: MockUserOwner,
		permissions: MockNoPermissions,
	}),
}));
vi.mock("#/modules/dashboard/useDashboard", () => ({
	useDashboard: () => ({
		organizations: [MockDefaultOrganization],
	}),
}));

const { filter } = getDefaultFilterProps<{ filter: UseFilterResult }>({
	values: {},
});

describe("TemplatesPageView", () => {
	it("calls onRetry and hides the table when loading fails without templates", async () => {
		const user = userEvent.setup();
		const onRetry = vi.fn();

		render(
			<TemplatesPageView
				filter={filter}
				templates={undefined}
				isLoading={false}
				error={new Error("Templates request failed")}
				pendingTemplateIDs={new Set()}
				onRetry={onRetry}
				onToggleAgentsAllowed={vi.fn()}
			/>,
		);

		expect(screen.queryByRole("table")).toBeNull();
		await user.click(screen.getByRole("button", { name: "Retry" }));
		expect(onRetry).toHaveBeenCalledOnce();
	});
});
