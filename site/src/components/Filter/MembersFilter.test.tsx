import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import { useSearchParams } from "react-router";
import { useFilter } from "#/components/Filter/Filter";
import {
	MockAuditorRole,
	MockRoleWithOrgPermissions,
} from "#/testHelpers/entities";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import { MembersFilter } from "./MembersFilter";

const Harness = ({
	onChange,
	onSearchParamsChange,
	organizationName,
}: {
	onChange: (query: string) => void;
	organizationName?: string;
	onSearchParamsChange?: (params: URLSearchParams) => void;
}) => {
	const [searchParams, setSearchParams] = useSearchParams();
	const filter = useFilter({
		searchParams,
		onSearchParamsChange: onSearchParamsChange ?? setSearchParams,
		onUpdate: onChange,
	});
	return <MembersFilter filter={filter} organizationName={organizationName} />;
};

describe("MembersFilter", () => {
	it("adds a status while preserving advanced query fields", async () => {
		const user = userEvent.setup();
		const onChange = vi.fn();
		renderWithAuth(<Harness onChange={onChange} />, {
			route: "/?filter=name:alice",
		});
		await user.click(await screen.findByRole("button", { name: "Filters" }));
		await user.click(await screen.findByRole("option", { name: "Suspended" }));
		await waitFor(() =>
			expect(onChange).toHaveBeenLastCalledWith("status:suspended name:alice"),
		);
	});

	it.each([
		{
			organizationName: undefined,
			group: "Site-wide",
			initialRole: "role:user-admin",
			label: "Auditor",
			token: "role:auditor",
		},
		{
			organizationName: "friends",
			group: "Organization",
			initialRole: "role:auditor",
			label: "Organization Admin",
			token: "org_role:organization-admin",
		},
		{
			organizationName: "friends",
			group: "Site-wide",
			initialRole: "org_role:organization-admin",
			label: "Auditor",
			token: "role:auditor",
		},
	])(
		"searches $group roles and replaces $initialRole while preserving other filters",
		async ({ organizationName, group, initialRole, label, token }) => {
			const user = userEvent.setup({ skipHover: true });
			const onChange = vi.fn();
			renderWithAuth(
				<Harness onChange={onChange} organizationName={organizationName} />,
				{
					route: `/?${new URLSearchParams({
						filter: `status:active service_account:true ${initialRole} name:alice`,
					})}`,
				},
			);
			await user.click(await screen.findByRole("button", { name: "Filters" }));
			await user.click(await screen.findByRole("option", { name: "Roles" }));
			await user.type(
				await screen.findByRole("textbox", { name: "Search Roles" }),
				label,
			);
			await user.click(
				await within(
					await screen.findByRole("group", { name: group }),
				).findByRole("button", { name: label }),
			);
			await waitFor(() =>
				expect(onChange).toHaveBeenLastCalledWith(
					`status:active service_account:true ${token} name:alice`,
				),
			);
		},
	);

	it.each(["role:", "auditor"])(
		"selects a custom organization role with the same name as a site role using the keyboard after typing %s",
		async (search) => {
			server.use(
				http.get("/api/v2/organizations/friends/members/roles", () =>
					HttpResponse.json([
						{
							...MockRoleWithOrgPermissions,
							name: MockAuditorRole.name,
							display_name: MockAuditorRole.display_name,
						},
					]),
				),
			);
			const user = userEvent.setup();
			const onChange = vi.fn();
			renderWithAuth(
				<Harness onChange={onChange} organizationName="friends" />,
				{
					route: "/?filter=status:active%20role:auditor",
				},
			);

			await user.type(await screen.findByRole("combobox"), search);
			await within(
				await screen.findByRole("group", { name: "Organization" }),
			).findByRole("option", { name: "Auditor" });
			await user.keyboard("{End}{Enter}");

			await waitFor(() =>
				expect(onChange).toHaveBeenLastCalledWith(
					"status:active org_role:auditor",
				),
			);
		},
	);

	it.each(["settled", "pending"])(
		"toggles service accounts while preserving status when navigation is %s",
		async (navigation) => {
			const user = userEvent.setup();
			const onChange = vi.fn();
			const pendingNavigations: string[] = [];
			const { router } = renderWithAuth(
				<Harness
					onChange={onChange}
					onSearchParamsChange={
						navigation === "pending"
							? (params) => {
									// Snapshot each request without letting navigation refresh the hook.
									pendingNavigations.push(params.toString());
								}
							: undefined
					}
				/>,
				{ route: "/?filter=status:active&page=2" },
			);
			await user.click(await screen.findByRole("button", { name: "Filters" }));
			await user.click(
				await screen.findByRole("option", { name: "Service account" }),
			);
			expect(onChange).toHaveBeenCalledExactlyOnceWith(
				"status:active service_account:true",
			);

			if (navigation === "settled") {
				await waitFor(() =>
					expect(
						new URLSearchParams(router.state.location.search).get("filter"),
					).toBe("status:active service_account:true"),
				);
			} else {
				expect(router.state.location.search).toBe(
					"?filter=status:active&page=2",
				);
			}

			await user.click(
				await screen.findByRole("option", { name: "Service account" }),
			);
			expect(onChange.mock.calls).toEqual([
				["status:active service_account:true"],
				["status:active"],
			]);

			if (navigation === "pending") {
				expect(
					pendingNavigations.map((search) =>
						Object.fromEntries(new URLSearchParams(search)),
					),
				).toEqual([
					{ filter: "status:active service_account:true", page: "2" },
					{ filter: "status:active", page: "2" },
				]);
				await act(() => router.navigate(`?${pendingNavigations[1]}`));
			}

			await waitFor(() => {
				expect(router.state.navigation.state).toBe("idle");
				expect(
					Object.fromEntries(new URLSearchParams(router.state.location.search)),
				).toEqual({ filter: "status:active", page: "2" });
			});
		},
	);

	it("removes a status chip while preserving free text", async () => {
		const user = userEvent.setup();
		const onChange = vi.fn();
		renderWithAuth(<Harness onChange={onChange} />, {
			route: "/?filter=status:active%20alice",
		});
		await user.click(
			await screen.findByRole("button", { name: "Remove status:active" }),
		);
		await waitFor(() => expect(onChange).toHaveBeenLastCalledWith("alice"));
	});
});
