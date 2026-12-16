import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import type { Template } from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import { createDeferred } from "#/testHelpers/deferred";
import {
	MockDefaultOrganization,
	MockNoPermissions,
	MockOrganization2,
	MockTemplate,
	MockUserOwner,
	mockApiError,
} from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import TemplatesPage from "./TemplatesPage";

vi.mock("#/hooks/useAuthenticated", () => ({
	useAuthenticated: () => ({
		user: MockUserOwner,
		permissions: { ...MockNoPermissions, updateAnyTemplate: true },
	}),
}));
vi.mock("#/modules/dashboard/useDashboard", () => ({
	useDashboard: () => ({
		organizations: [MockDefaultOrganization, MockOrganization2],
	}),
}));

const mockSecondTemplate: Template = {
	...MockTemplate,
	id: "second-template",
	name: "second-template",
	display_name: "Second Template",
};

afterEach(() => {
	toast.dismiss();
	vi.restoreAllMocks();
});

const renderTemplatesPage = () => {
	vi.spyOn(API, "checkAuthorization").mockResolvedValue({
		[`${MockDefaultOrganization.id}.updateTemplates`]: true,
		[`${MockOrganization2.id}.updateTemplates`]: false,
	});
	return render(<TemplatesPage />);
};

describe("TemplatesPage", () => {
	it("handles concurrent toggles, keeps the failure through server-side filtering, and retries the failed template", async () => {
		const user = userEvent.setup();
		const first = createDeferred<Template | null>();
		const second = createDeferred<Template | null>();
		const retry = createDeferred<Template | null>();
		let refetchedTemplates: Template[] = [MockTemplate, mockSecondTemplate];
		const updateTemplateMeta = vi
			.spyOn(API, "updateTemplateMeta")
			.mockResolvedValue(null)
			.mockReturnValueOnce(first.promise)
			.mockReturnValueOnce(second.promise)
			.mockReturnValueOnce(retry.promise);
		const getTemplates = vi
			.spyOn(API, "getTemplates")
			.mockImplementation(async (options) => {
				const query = options && "q" in options ? options.q : "";
				return query === "Second"
					? refetchedTemplates.filter(
							(template) => template.id === mockSecondTemplate.id,
						)
					: refetchedTemplates;
			});
		const { router } = renderTemplatesPage();
		const firstName =
			"Allow Coder Agents to create workspaces using Test Template in My Organization";
		const firstSwitch = await screen.findByRole("switch", { name: firstName });
		const secondSwitch = screen.getByRole("switch", {
			name: "Allow Coder Agents to create workspaces using Second Template in My Organization",
		});
		await user.click(firstSwitch);
		await user.click(secondSwitch);
		expect(firstSwitch).toBeDisabled();
		expect(secondSwitch).toBeDisabled();
		expect(updateTemplateMeta).toHaveBeenNthCalledWith(1, MockTemplate.id, {
			agents_allowed: false,
		});
		expect(updateTemplateMeta).toHaveBeenNthCalledWith(
			2,
			mockSecondTemplate.id,
			{ agents_allowed: false },
		);

		first.reject(mockApiError({ message: "Template access is locked." }));
		await waitFor(() => expect(firstSwitch).toBeEnabled());
		expect(firstSwitch).toBeChecked();
		expect(secondSwitch).toBeDisabled();
		const mockUpdatedSecond = { ...mockSecondTemplate, agents_allowed: false };
		refetchedTemplates = [MockTemplate, mockUpdatedSecond];
		second.resolve(mockUpdatedSecond);
		await waitFor(() => expect(secondSwitch).toBeEnabled());
		expect(secondSwitch).not.toBeChecked();

		const filter = screen.getByRole("combobox", {
			name: "Search and filter templates…",
		});
		await user.type(filter, "Second");
		await waitFor(() =>
			expect(getTemplates).toHaveBeenCalledWith({ q: "Second" }),
		);
		expect(
			new URLSearchParams(router.state.location.search).get("filter"),
		).toBe("Second");
		expect(toast.getToasts()).toContainEqual(
			expect.objectContaining({
				type: "error",
				title: "Test Template in My Organization: Template access is locked.",
				duration: Number.POSITIVE_INFINITY,
			}),
		);

		await user.clear(filter);
		const retrySwitch = await screen.findByRole("switch", { name: firstName });
		await user.click(retrySwitch);
		expect(retrySwitch).toBeDisabled();
		expect(updateTemplateMeta).toHaveBeenNthCalledWith(3, MockTemplate.id, {
			agents_allowed: false,
		});
		const mockUpdatedFirst = { ...MockTemplate, agents_allowed: false };
		refetchedTemplates = [mockUpdatedFirst, mockUpdatedSecond];
		retry.resolve(mockUpdatedFirst);
		await waitFor(() => expect(retrySwitch).toBeEnabled());
		await waitFor(() => expect(retrySwitch).not.toBeChecked());
	});

	it("only allows updates for templates in authorized organizations", async () => {
		const user = userEvent.setup();
		const mockUnauthorizedTemplate = {
			...MockTemplate,
			id: "unauthorized-template",
			organization_id: MockOrganization2.id,
			organization_name: MockOrganization2.name,
			organization_display_name: MockOrganization2.display_name,
		};
		vi.spyOn(API, "getTemplates").mockResolvedValue([
			mockUnauthorizedTemplate,
			MockTemplate,
		]);
		const updateTemplateMeta = vi
			.spyOn(API, "updateTemplateMeta")
			.mockResolvedValue(null);
		renderTemplatesPage();

		for (const toggle of await screen.findAllByRole("switch", {
			name: /Allow Coder Agents to create workspaces using/,
		})) {
			await user.click(toggle);
		}
		expect(updateTemplateMeta).toHaveBeenCalledExactlyOnceWith(
			MockTemplate.id,
			{ agents_allowed: false },
		);
	});
});
