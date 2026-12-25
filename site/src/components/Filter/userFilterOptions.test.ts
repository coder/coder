import { describe, expect, it, vi } from "vitest";
import { rolesQueryKey } from "#/api/queries/roles";
import type { Role } from "#/api/typesGenerated";
import type { FilterOption } from "#/components/Filter/FilterCombobox/types";
import {
	MockOrganizationAdminRole,
	MockOwnerRole,
	mockAxiosError,
} from "#/testHelpers/entities";
import type { OptionsQueryClient } from "#/utils/filters";
import {
	getMemberRoleFilterOptions,
	getRoleFilterOptions,
	getStatusFilterOptions,
	getUserTypeFilterOptions,
} from "./userFilterOptions";

const labelsAndValues = (options: readonly FilterOption[]) =>
	options.map(({ label, value }) => ({ label, value }));

const queryClientWithRoles = (roles: readonly Role[]): OptionsQueryClient => ({
	fetchQuery: vi.fn().mockResolvedValue(roles),
});

describe("getStatusFilterOptions", () => {
	it("returns every status for an empty query", async () => {
		expect(labelsAndValues(await getStatusFilterOptions(""))).toEqual([
			{ label: "Active", value: "active" },
			{ label: "Dormant", value: "dormant" },
			{ label: "Suspended", value: "suspended" },
		]);
	});

	it("matches the query ignoring case and surrounding whitespace", async () => {
		expect(labelsAndValues(await getStatusFilterOptions("  ACT "))).toEqual([
			{ label: "Active", value: "active" },
		]);
	});

	it("returns no options when nothing matches", async () => {
		expect(await getStatusFilterOptions("missing")).toEqual([]);
	});
});

describe("getRoleFilterOptions", () => {
	it("labels roles by display name, falling back to the name", async () => {
		const queryClient = queryClientWithRoles([
			MockOwnerRole,
			{ ...MockOwnerRole, name: "auditor", display_name: "" },
		]);

		expect(await getRoleFilterOptions("", queryClient)).toEqual([
			{ label: "Owner", value: "owner" },
			{ label: "auditor", value: "auditor" },
		]);
	});

	it("matches the query against the role name as well as the label", async () => {
		const queryClient = queryClientWithRoles([
			{ ...MockOwnerRole, name: "template-admin", display_name: "Templates" },
			MockOwnerRole,
		]);

		expect(await getRoleFilterOptions("admin", queryClient)).toEqual([
			{ label: "Templates", value: "template-admin" },
		]);
	});
});

describe("getMemberRoleFilterOptions", () => {
	it("keeps organization roles when site-role access is forbidden", async () => {
		const queryClient: OptionsQueryClient = {
			fetchQuery: vi
				.fn()
				.mockImplementation(
					async ({ queryKey }: { queryKey: readonly unknown[] }) => {
						if (queryKey[0] === rolesQueryKey[0]) {
							throw mockAxiosError({ status: 403 });
						}
						return [MockOrganizationAdminRole];
					},
				),
		};

		const options = await getMemberRoleFilterOptions(
			"",
			queryClient,
			"friends",
		);

		expect(options.map((option) => option.token)).toEqual([
			"org_role:organization-admin",
		]);
	});

	it.each([
		{ scope: "site", error: mockAxiosError({ status: 500 }) },
		{ scope: "site", error: new Error("Network unavailable") },
		{ scope: "organization", error: mockAxiosError({ status: 404 }) },
	])(
		"reports a $scope role lookup failure: $error",
		async ({ scope, error }) => {
			const queryClient: OptionsQueryClient = {
				fetchQuery: vi
					.fn()
					.mockImplementation(
						async ({ queryKey }: { queryKey: readonly unknown[] }) => {
							const isSiteRole = queryKey[0] === rolesQueryKey[0];
							if ((isSiteRole ? "site" : "organization") === scope) {
								throw error;
							}
							return isSiteRole ? [MockOwnerRole] : [MockOrganizationAdminRole];
						},
					),
			};

			await expect(
				getMemberRoleFilterOptions("", queryClient, "friends"),
			).rejects.toBe(error);
		},
	);

	it("reports forbidden site-role access when there is no organization", async () => {
		const error = mockAxiosError({ status: 403 });
		const queryClient: OptionsQueryClient = {
			fetchQuery: vi.fn().mockRejectedValue(error),
		};

		await expect(getMemberRoleFilterOptions("", queryClient)).rejects.toBe(
			error,
		);
	});

	it("reports an organization lookup failure when site-role access is forbidden", async () => {
		const error = new Error("Organization role lookup failed");
		const queryClient: OptionsQueryClient = {
			fetchQuery: vi
				.fn()
				.mockImplementation(
					async ({ queryKey }: { queryKey: readonly unknown[] }) => {
						throw queryKey[0] === rolesQueryKey[0]
							? mockAxiosError({ status: 403 })
							: error;
					},
				),
		};

		await expect(
			getMemberRoleFilterOptions("", queryClient, "friends"),
		).rejects.toBe(error);
	});
});

describe("getUserTypeFilterOptions", () => {
	it("returns the service account option with its chip token", async () => {
		expect(await getUserTypeFilterOptions("service")).toEqual([
			{
				label: "Service account",
				value: "service_account",
				token: "service_account:true",
			},
		]);
	});
});
