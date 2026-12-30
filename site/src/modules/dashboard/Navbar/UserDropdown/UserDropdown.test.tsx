import { composeStories } from "@storybook/react-vite";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import { API, type GetLicensesResponse, withDefaultFeatures } from "#/api/api";
import { licensesKey } from "#/api/queries/licenses";
import { meOrganizationsAISpendKey } from "#/api/queries/users";
import type * as DashboardModule from "#/modules/dashboard/useDashboard";
import {
	MockBuildInfo,
	MockDefaultOrganization,
	MockEntitlements,
	MockLicenseResponse,
	MockMultiOrgExceededUserAISpendStatus,
	MockMultiOrgExceededUserOrganizationsAISpendStatus,
	MockOrganization,
	MockOrganization2,
	MockUserOwner,
} from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import { UserDropdown } from "./UserDropdown";
import * as stories from "./UserDropdown.stories";

const { TrialCountdown } = composeStories(stories);

let trialEntitlement = false;
let aibridgeEnabled = true;

vi.mock("#/modules/dashboard/useDashboard", async (importOriginal) => {
	const actual = await importOriginal<typeof DashboardModule>();
	return {
		...actual,
		useDashboard: () => ({
			entitlements: {
				...MockEntitlements,
				has_license: true,
				trial: trialEntitlement,
				features: withDefaultFeatures({
					aibridge: {
						enabled: aibridgeEnabled && !trialEntitlement,
						entitlement: "entitled",
					},
				}),
			},
			organizations: [MockDefaultOrganization, MockOrganization2],
		}),
	};
});

const aiSpendByOrgPath = "/api/v2/users/me/ai/spend/organizations";
const workspaceQuotaPath =
	"/api/v2/organizations/:organizationName/members/:username/workspace-quota";
const workspacePath = "/api/v2/workspaces";

beforeEach(() => {
	server.use(
		http.get(workspaceQuotaPath, () =>
			HttpResponse.json({ credits_consumed: 0, budget: 0 }),
		),
		http.get(workspacePath, () =>
			HttpResponse.json({ workspaces: [], count: 0 }),
		),
	);
});

afterEach(() => {
	aibridgeEnabled = true;
});

const renderOpenMenu = async (user: ReturnType<typeof userEvent.setup>) => {
	const quotaRequests: string[] = [];
	const workspaceQueries: string[] = [];
	server.use(
		http.get("/api/v2/users/me/ai/spend", () =>
			HttpResponse.json(MockMultiOrgExceededUserAISpendStatus),
		),
		http.get(aiSpendByOrgPath, () =>
			HttpResponse.json(MockMultiOrgExceededUserOrganizationsAISpendStatus),
		),
		http.get(workspaceQuotaPath, ({ params }) => {
			const organizationName = String(params.organizationName);
			quotaRequests.push(organizationName);
			return HttpResponse.json({
				credits_consumed: organizationName === MockOrganization2.name ? 45 : 20,
				budget: 100,
			});
		}),
		http.get(workspacePath, ({ request }) => {
			const query = new URL(request.url).searchParams.get("q") ?? "";
			workspaceQueries.push(query);
			return HttpResponse.json({
				workspaces: [],
				count: query.includes(MockOrganization2.name) ? 3 : 2,
			});
		}),
	);
	const { queryClient } = render(
		<UserDropdown
			user={{
				...MockUserOwner,
				organization_ids: [MockOrganization.id, MockOrganization2.id],
			}}
			buildInfo={MockBuildInfo}
			supportLinks={[]}
			onSignOut={vi.fn()}
			canViewLicenses={false}
			avatarSize="lg"
		/>,
	);
	await user.click(
		await screen.findByRole("button", {
			name: /User menu\. AI spend limit exceeded$/,
		}),
	);
	const menu = await screen.findByRole("menu");
	const orgTrigger = screen.getByRole("menuitem", {
		name: `Organization: ${MockOrganization2.display_name}`,
	});
	return { menu, orgTrigger, queryClient, quotaRequests, workspaceQueries };
};

describe("UserDropdown workspace usage", () => {
	it("keeps the workspace picker available without AI spend", async () => {
		aibridgeEnabled = false;
		const user = userEvent.setup();
		const quotaRequests: string[] = [];
		const workspaceQueries: string[] = [];
		server.use(
			http.get(workspaceQuotaPath, ({ params }) => {
				quotaRequests.push(String(params.organizationName));
				return HttpResponse.json({ credits_consumed: 0, budget: 0 });
			}),
			http.get(workspacePath, ({ request }) => {
				const query = new URL(request.url).searchParams.get("q") ?? "";
				workspaceQueries.push(query);
				return HttpResponse.json({ workspaces: [], count: 4 });
			}),
		);
		render(
			<UserDropdown
				user={{
					...MockUserOwner,
					organization_ids: [MockOrganization.id, MockOrganization2.id],
				}}
				buildInfo={MockBuildInfo}
				supportLinks={[]}
				onSignOut={vi.fn()}
				avatarSize="lg"
				canViewLicenses={false}
			/>,
		);

		await user.click(await screen.findByRole("button", { name: /User menu/ }));
		const orgTrigger = await screen.findByRole("menuitem", {
			name: `Organization: ${MockDefaultOrganization.display_name}`,
		});
		await user.click(orgTrigger);
		await user.click(
			screen.getByRole("option", { name: MockOrganization2.display_name }),
		);
		await waitFor(() => {
			expect(quotaRequests).toContain(MockOrganization2.name);
			expect(workspaceQueries).toContain(
				`owner:me organization:${MockOrganization2.name}`,
			);
		});
	});
});

describe("UserDropdown AI spend", () => {
	it("switches the shown spend and avatar badge to the organization the user picks", async () => {
		const user = userEvent.setup();
		const { menu, orgTrigger, quotaRequests, workspaceQueries } =
			await renderOpenMenu(user);

		expect(menu).toHaveTextContent("$1,250 / $1,200 USD");
		expect(menu).toHaveTextContent("Limit exceeded");
		expect(menu).toHaveTextContent(
			"AI requests in this organization are paused until July 1, 2026.",
		);
		await waitFor(() => {
			expect(quotaRequests).toContain(MockOrganization2.name);
			expect(workspaceQueries).toContain(
				`owner:me organization:${MockOrganization2.name}`,
			);
		});

		await user.click(orgTrigger);
		await user.click(
			screen.getByRole("option", {
				name: MockOrganization.display_name,
			}),
		);
		expect(menu).toHaveTextContent("$819 / $1,200 USD");
		expect(menu).not.toHaveTextContent("Limit exceeded");
		expect(orgTrigger).toHaveFocus();
		await waitFor(() => {
			expect(quotaRequests).toContain(MockOrganization.name);
			expect(workspaceQueries).toContain(
				`owner:me organization:${MockOrganization.name}`,
			);
		});

		await user.keyboard("{Escape}");
		expect(
			screen.getByRole("button", { name: /User menu/ }),
		).toHaveAccessibleName(/User menu$/);
	});

	it("lets keyboard users pick an organization without leaving the menu", async () => {
		const user = userEvent.setup();
		const { menu, orgTrigger } = await renderOpenMenu(user);

		orgTrigger.focus();
		await user.keyboard("{Enter}");
		await user.keyboard("{Escape}");
		expect(orgTrigger).toHaveFocus();

		await user.keyboard("{Enter}");
		await user.keyboard("{ArrowUp}");
		await user.keyboard("{Enter}");

		expect(menu).toHaveTextContent("$819 / $1,200 USD");
		expect(orgTrigger).toHaveFocus();
	});

	it("keeps the spend and the open selector when a refetch fails", async () => {
		const user = userEvent.setup();
		const { menu, orgTrigger, queryClient } = await renderOpenMenu(user);
		await user.click(orgTrigger);

		server.use(
			http.get(aiSpendByOrgPath, () =>
				HttpResponse.json(
					{ message: "AI spend is temporarily unavailable" },
					{ status: 500 },
				),
			),
		);
		await queryClient.refetchQueries({
			queryKey: meOrganizationsAISpendKey,
		});

		await vi.waitFor(() =>
			expect(menu).toHaveTextContent("AI spend is temporarily unavailable"),
		);
		expect(menu).toHaveTextContent("$1,250 / $1,200 USD");
		expect(orgTrigger).toHaveAttribute("aria-expanded", "true");
	});
});

describe("UserDropdown trial", () => {
	beforeEach(() => {
		trialEntitlement = true;
	});

	afterEach(() => {
		trialEntitlement = false;
	});

	it("links the trial countdown to the Premium page", async () => {
		const [license] = MockLicenseResponse;
		vi.spyOn(API, "getLicenses").mockResolvedValue([
			{
				...license,
				claims: {
					...license.claims,
					trial: true,
					license_expires: Math.floor(Date.now() / 1000) + 84 * 60 * 60,
				},
			},
		]);
		const user = userEvent.setup();
		render(<TrialCountdown />);

		await user.click(screen.getByRole("button", { name: /User menu/ }));
		expect(
			await screen.findByRole("menuitem", { name: "3 days left in trial" }),
		).toHaveAttribute("href", "/deployment/premium");
	});

	describe("license fetch resilience", () => {
		it.each(["error", "pending"])(
			"allows sign out when the trial license query is %s",
			async (status) => {
				const getLicenses = vi.spyOn(API, "getLicenses");
				if (status === "error") {
					getLicenses.mockRejectedValue(new Error("licenses unavailable"));
				} else {
					getLicenses.mockImplementation(
						() => new Promise<GetLicensesResponse[]>(() => {}),
					);
				}
				const user = userEvent.setup();
				const onSignOut = vi.fn();
				const { queryClient } = render(
					<TrialCountdown onSignOut={onSignOut} />,
				);

				await user.click(screen.getByRole("button", { name: /User menu/ }));
				await waitFor(() => {
					expect(getLicenses).toHaveBeenCalledTimes(1);
					expect(queryClient.getQueryState(licensesKey)?.status).toBe(status);
				});
				await user.click(screen.getByRole("menuitem", { name: "Sign out" }));
				expect(onSignOut).toHaveBeenCalledTimes(1);
			},
		);
	});
});
