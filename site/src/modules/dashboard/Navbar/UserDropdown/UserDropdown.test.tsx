import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import { API, type GetLicensesResponse, withDefaultFeatures } from "#/api/api";
import { meOrganizationsAISpendKey } from "#/api/queries/users";
import {
	MockBuildInfo,
	MockEntitlements,
	MockMultiOrgExceededUserAISpendStatus,
	MockMultiOrgExceededUserOrganizationsAISpendStatus,
	MockOrganization,
	MockOrganization2,
	MockUserOwner,
} from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import { UserDropdown } from "./UserDropdown";

let trialEntitlement = false;

vi.mock("#/modules/dashboard/useDashboard", () => ({
	useDashboard: () => ({
		entitlements: {
			...MockEntitlements,
			has_license: true,
			trial: trialEntitlement,
			features: withDefaultFeatures({
				aibridge: { enabled: true, entitlement: "entitled" },
			}),
		},
	}),
}));

const aiSpendByOrgPath = "/api/v2/users/me/ai/spend/organizations";

const renderOpenMenu = async (user: ReturnType<typeof userEvent.setup>) => {
	server.use(
		http.get("/api/v2/users/me/ai/spend", () =>
			HttpResponse.json(MockMultiOrgExceededUserAISpendStatus),
		),
		http.get(aiSpendByOrgPath, () =>
			HttpResponse.json(MockMultiOrgExceededUserOrganizationsAISpendStatus),
		),
	);
	const { queryClient } = render(
		<UserDropdown
			user={MockUserOwner}
			buildInfo={MockBuildInfo}
			supportLinks={[]}
			onSignOut={vi.fn()}
			canViewLicenses={false}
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
	return { menu, orgTrigger, queryClient };
};

describe("UserDropdown AI spend", () => {
	beforeEach(() => {
		trialEntitlement = false;
	});
	it("switches the shown spend and avatar badge to the organization the user picks", async () => {
		const user = userEvent.setup();
		const { menu, orgTrigger } = await renderOpenMenu(user);

		expect(menu).toHaveTextContent("$1,250 / $1,200 USD");
		expect(menu).toHaveTextContent("Limit exceeded");
		expect(menu).toHaveTextContent(
			"AI requests in this organization are paused until July 1, 2026.",
		);

		await user.click(orgTrigger);
		await user.click(
			screen.getByRole("menuitemradio", {
				name: MockOrganization.display_name,
			}),
		);
		expect(menu).toHaveTextContent("$819 / $1,200 USD");
		expect(menu).not.toHaveTextContent("Limit exceeded");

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
		await user.keyboard("{ArrowDown}");
		expect(
			screen.getByRole("menuitemradio", {
				name: MockOrganization.display_name,
			}),
		).toHaveFocus();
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

describe("UserDropdown trial license fetch resilience", () => {
	beforeEach(() => {
		trialEntitlement = true;
		server.use(
			http.get("/api/v2/users/me/ai/spend", () =>
				HttpResponse.json(MockMultiOrgExceededUserAISpendStatus),
			),
			http.get(aiSpendByOrgPath, () =>
				HttpResponse.json(MockMultiOrgExceededUserOrganizationsAISpendStatus),
			),
		);
	});

	afterEach(() => {
		trialEntitlement = false;
	});

	it("keeps the menu usable and hides trial entries when fetching licenses fails", async () => {
		const getLicensesSpy = vi
			.spyOn(API, "getLicenses")
			.mockRejectedValue(new Error("licenses unavailable"));
		const user = userEvent.setup();
		render(
			<UserDropdown
				user={MockUserOwner}
				buildInfo={MockBuildInfo}
				supportLinks={[]}
				onSignOut={vi.fn()}
				canViewLicenses={true}
			/>,
		);

		await user.click(screen.getByRole("button", { name: /User menu/ }));
		const menu = await screen.findByRole("menu");

		await vi.waitFor(() => expect(getLicensesSpy).toHaveBeenCalledTimes(1));
		within(menu).getByRole("menuitem", { name: "Account" });
		within(menu).getByRole("menuitem", { name: "Sign out" });
		expect(within(menu).queryByRole("menuitem", { name: /trial/i })).toBeNull();
		expect(
			within(menu).queryByRole("menuitem", { name: /premium/i }),
		).toBeNull();
	});

	it("keeps the menu usable and hides trial entries while licenses are pending", async () => {
		const getLicensesSpy = vi
			.spyOn(API, "getLicenses")
			.mockImplementation(() => new Promise<GetLicensesResponse[]>(() => {}));
		const user = userEvent.setup();
		render(
			<UserDropdown
				user={MockUserOwner}
				buildInfo={MockBuildInfo}
				supportLinks={[]}
				onSignOut={vi.fn()}
				canViewLicenses={true}
			/>,
		);

		await user.click(screen.getByRole("button", { name: /User menu/ }));
		const menu = await screen.findByRole("menu");

		await vi.waitFor(() => expect(getLicensesSpy).toHaveBeenCalledTimes(1));
		within(menu).getByRole("menuitem", { name: "Account" });
		within(menu).getByRole("menuitem", { name: "Sign out" });
		expect(within(menu).queryByRole("menuitem", { name: /trial/i })).toBeNull();
		expect(
			within(menu).queryByRole("menuitem", { name: /premium/i }),
		).toBeNull();
	});
});
