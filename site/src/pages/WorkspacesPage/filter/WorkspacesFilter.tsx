import {
	Building2Icon,
	CircleDotIcon,
	LayoutPanelTopIcon,
	TagIcon,
	UserIcon,
	UsersIcon,
} from "lucide-react";
import { useMemo } from "react";
import { useQueryClient } from "react-query";
import {
	getValidationErrorMessage,
	hasError,
	isApiValidationError,
} from "#/api/errors";
import type { UseFilterResult } from "#/components/Filter/Filter";
import { FilterCombobox } from "#/components/Filter/FilterCombobox/FilterCombobox";
import type {
	FilterCategory,
	FilterOption,
} from "#/components/Filter/FilterCombobox/types";
import { getOrganizationFilterOptions } from "#/components/Filter/organizationOptions";
import {
	getUserFilterOptions,
	meUserOption,
} from "#/components/Filter/userOptions";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import {
	ATTRIBUTE_CHIP_KEYS,
	getAttributeFilterOptions,
	getStatusFilterOptions,
	getTemplateFilterOptions,
} from "./categoryOptions";

type WorkspaceFilterProps = Readonly<{
	filter: UseFilterResult;
	error: unknown;
}>;

// Workspaces shared with the current user directly, excluding their own.
const sharedWithMeOption: FilterOption = {
	label: "Shared with you",
	appliedLabel: "shared with me",
	value: "shared",
	token: "shared_with_user:me",
	startIcon: <UsersIcon aria-hidden className="size-icon-sm" />,
};

export const WorkspacesFilter: React.FC<WorkspaceFilterProps> = ({
	filter,
	error,
}) => {
	const { showOrganizations, entitlements } = useDashboard();
	const { permissions, user: me } = useAuthenticated();
	// TODO(CLIENT-421 follow-up): `viewDeploymentConfig` is the wrong capability
	// for listing users. It is carried over from the legacy page; replace it with
	// a list-users capability check. Users without it only get the pinned Owner
	// options (below).
	const canListUsers = permissions.viewDeploymentConfig;
	const canFilterDormant =
		entitlements.features.advanced_template_scheduling.enabled;
	const queryClient = useQueryClient();

	const categories = useMemo(() => {
		// Owner holds one value at a time, so your own and shared workspaces are
		// never listed together. Users who cannot list others only get the
		// pinned options.
		const next: FilterCategory[] = [
			{
				key: "owner",
				optionsKey: "workspaces.owner",
				label: "Owner",
				icon: <UserIcon />,
				singleSelect: true,
				chipKeys: ["owner", "shared_with_user"],
				pinnedOptions: [meUserOption(me), sharedWithMeOption],
				getOptions: canListUsers
					? async (query) =>
							(await getUserFilterOptions(query, me, queryClient)).filter(
								(option) => option.value !== "me",
							)
					: async () => [],
			},
			{
				key: "status",
				optionsKey: "workspaces.status",
				label: "Status",
				icon: <CircleDotIcon />,
				inlineOptions: true,
				inlineOptionsIcons: true,
				getOptions: getStatusFilterOptions,
			},
			{
				key: "attribute",
				optionsKey: "workspaces.attribute",
				label: "Attributes",
				aliases: ["attributes"],
				icon: <TagIcon />,
				// Boolean workspace filters live under their own keys, so the
				// category owns them for chip parsing.
				chipKeys: ATTRIBUTE_CHIP_KEYS,
				inlineOptions: true,
				inlineOptionsLabel: "Workspace is…",
				inlineOptionsExclusive: true,
				chipLabelOnly: true,
				getOptions: (query) =>
					getAttributeFilterOptions(query, { canFilterDormant }),
			},
			{
				key: "template",
				optionsKey: "workspaces.template",
				label: "Template",
				// Deprecated templates are not offered, so the row can hide while
				// its one active template would still narrow the results.
				hideWhenSingleOption: true,
				icon: <LayoutPanelTopIcon />,
				getOptions: (query) => getTemplateFilterOptions(query, queryClient),
			},
		];

		if (showOrganizations) {
			next.push({
				key: "organization",
				optionsKey: "workspaces.organization",
				label: "Organization",
				// Only organizations with `audit_log:read` are offered, so the row
				// can hide while its one option would still narrow the results.
				hideWhenSingleOption: true,
				icon: <Building2Icon />,
				// TODO(CLIENT-421 follow-up): use workspace-read or organization
				// membership instead of the inherited audit-log permission gate.
				getOptions: (query) =>
					getOrganizationFilterOptions(query, queryClient, {
						object: { resource_type: "audit_log" },
						action: "read",
					}),
			});
		}

		return next;
	}, [canListUsers, canFilterDormant, me, showOrganizations, queryClient]);

	// The page hides its ErrorAlert for API validation errors, so the filter
	// owns surfacing the actionable "invalid query" message.
	const showValidationError = hasError(error) && isApiValidationError(error);

	return (
		<div className="flex min-w-0 flex-col gap-2">
			<FilterCombobox
				value={filter.query}
				onChange={filter.update}
				categories={categories}
				placeholder="Search and filter workspaces…"
				// Full width on mobile. From `sm` up it starts at a compact width
				// and widens to fit chips before wrapping.
				className="w-full min-w-0 self-start sm:w-auto sm:min-w-lg sm:max-w-full"
				errorMessage={
					showValidationError ? getValidationErrorMessage(error) : undefined
				}
			/>
		</div>
	);
};
