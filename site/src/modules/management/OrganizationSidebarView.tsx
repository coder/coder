import { CheckIcon, PlusIcon } from "lucide-react";
import { useState } from "react";
import { type To, useNavigate } from "react-router";
import type { Organization } from "#/api/typesGenerated";
import { ChevronDownIcon } from "#/components/AnimatedIcons/ChevronDown";
import { Avatar } from "#/components/Avatar/Avatar";
import { Button } from "#/components/Button/Button";
import {
	Command,
	CommandEmpty,
	CommandGroup,
	CommandInput,
	CommandItem,
	CommandList,
	CommandSeparator,
} from "#/components/Command/Command";
import {
	Popover,
	PopoverContent,
	PopoverTrigger,
} from "#/components/Popover/Popover";
import { SettingsSidebarNavItem } from "#/components/Sidebar/Sidebar";
import type { Permissions } from "#/modules/permissions";
import type { OrganizationPermissions } from "#/modules/permissions/organizations";

type OrganizationsSettingsNavigationProps = {
	/** The organization selected from the dropdown */
	activeOrganization: Organization | undefined;
	/** Permissions for the active organization */
	orgPermissions: OrganizationPermissions | undefined;
	/** Organizations and their permissions or undefined if still fetching. */
	organizations: readonly Organization[];
	/** Site-wide permissions. */
	permissions: Permissions;
};

/** Organization route data used by the desktop and mobile settings navigation. */
export type OrganizationSettingsNavigationItem = Readonly<{
	label: string;
	to: To;
	end?: boolean;
}>;

/** Sorts the active organization first, followed by other organizations by name. */
export const sortOrganizations = (
	organizations: readonly Organization[],
	activeOrganization: Organization | undefined,
): Organization[] =>
	[...organizations].sort((a, b) => {
		if (a.id === activeOrganization?.id) return -1;
		if (b.id === activeOrganization?.id) return 1;

		return a.display_name
			.toLowerCase()
			.localeCompare(b.display_name.toLowerCase());
	});

/** Returns organization settings links using the sidebar's permission gates. */
export const getOrganizationSettingsNavigationItems = (
	organization: Organization | undefined,
	orgPermissions: OrganizationPermissions | undefined,
): OrganizationSettingsNavigationItem[] => {
	if (!organization || !orgPermissions) {
		return [];
	}

	return [
		{
			label: "Members",
			to: urlForSubpage(organization.name),
			end: true,
		},
		...(orgPermissions.viewGroups
			? [{ label: "Groups", to: urlForSubpage(organization.name, "groups") }]
			: []),
		...(orgPermissions.viewOrgRoles
			? [{ label: "Roles", to: urlForSubpage(organization.name, "roles") }]
			: []),
		...(orgPermissions.viewProvisioners && orgPermissions.viewProvisionerJobs
			? [
					{
						label: "Provisioners",
						to: urlForSubpage(organization.name, "provisioners"),
					},
					{
						label: "Provisioner keys",
						to: urlForSubpage(organization.name, "provisioner-keys"),
					},
					{
						label: "Provisioner jobs",
						to: urlForSubpage(organization.name, "provisioner-jobs"),
					},
				]
			: []),
		...(orgPermissions.viewIdpSyncSettings
			? [
					{
						label: "IdP sync",
						to: urlForSubpage(organization.name, "idp-sync"),
					},
				]
			: []),
		...(orgPermissions.editSettings
			? [
					{
						label: "Settings",
						to: urlForSubpage(organization.name, "settings"),
					},
				]
			: []),
	];
};

/**
 * Displays navigation items for the active organization and a combobox to
 * switch between organizations.
 *
 * If organizations or their permissions are still loading, show a loader.
 */
export const OrganizationSidebarView: React.FC<
	OrganizationsSettingsNavigationProps
> = ({ activeOrganization, orgPermissions, organizations, permissions }) => {
	const sortedOrganizations = sortOrganizations(
		organizations,
		activeOrganization,
	);

	const [isPopoverOpen, setIsPopoverOpen] = useState(false);
	const navigate = useNavigate();

	return (
		<>
			<Popover open={isPopoverOpen} onOpenChange={setIsPopoverOpen}>
				<PopoverTrigger asChild>
					<Button
						variant="outline"
						aria-expanded={isPopoverOpen}
						className="w-60 gap-2 justify-start"
					>
						{activeOrganization ? (
							<>
								<Avatar
									size="sm"
									src={activeOrganization.icon}
									fallback={activeOrganization.display_name}
								/>
								<span className="truncate">
									{activeOrganization.display_name || activeOrganization.name}
								</span>
							</>
						) : (
							<span className="truncate">No organization selected</span>
						)}
						<ChevronDownIcon className="ml-auto size-icon-sm!" />
					</Button>
				</PopoverTrigger>
				<PopoverContent align="start" className="w-60">
					<Command loop label="Find organization">
						<CommandInput placeholder="Find organization" />
						<CommandList>
							<CommandEmpty>No organization found.</CommandEmpty>
							<CommandGroup className="pb-2">
								<div className="flex flex-col max-h-65 overflow-y-auto">
									{sortedOrganizations.map((organization) => (
										<CommandItem
											key={organization.id}
											value={`${organization.display_name} ${organization.name}`}
											aria-selected={
												activeOrganization?.name === organization.name
											}
											onSelect={() => {
												setIsPopoverOpen(false);
												navigate(urlForSubpage(organization.name));
											}}
											// There is currently an issue with the cmdk component for keyboard navigation
											// https://github.com/pacocoursey/cmdk/issues/322
											tabIndex={0}
										>
											<Avatar
												size="sm"
												src={organization.icon}
												fallback={organization.display_name}
											/>
											<span className="truncate">
												{organization?.display_name || organization?.name}
											</span>
											{activeOrganization?.name === organization.name && (
												<CheckIcon className="ml-auto" />
											)}
										</CommandItem>
									))}
								</div>
							</CommandGroup>
							{permissions.createOrganization && (
								<>
									{organizations.length > 1 && <CommandSeparator />}
									<CommandGroup>
										<CommandItem
											className="flex justify-center data-[selected=true]:bg-transparent"
											aria-selected={false}
											onSelect={() => {
												setIsPopoverOpen(false);
												setTimeout(() => {
													navigate("/organizations/new");
												}, 200);
											}}
										>
											<PlusIcon /> Create organization
										</CommandItem>
									</CommandGroup>
								</>
							)}
						</CommandList>
					</Command>
				</PopoverContent>
			</Popover>
			{activeOrganization && orgPermissions && (
				<OrganizationSettingsNavigation
					key={activeOrganization.id}
					organization={activeOrganization}
					orgPermissions={orgPermissions}
				/>
			)}
		</>
	);
};

function urlForSubpage(organizationName: string, subpage = ""): string {
	return [`/organizations/${organizationName}`, subpage]
		.filter(Boolean)
		.join("/");
}

type OrganizationSettingsNavigationProps = {
	organization: Organization;
	orgPermissions: OrganizationPermissions;
};

const OrganizationSettingsNavigation: React.FC<
	OrganizationSettingsNavigationProps
> = ({ organization, orgPermissions }) => {
	return (
		<div className="flex flex-col gap-1 my-2">
			{getOrganizationSettingsNavigationItems(organization, orgPermissions).map(
				(item) => (
					<SettingsSidebarNavItem
						end={item.end}
						href={item.to}
						key={item.label}
					>
						{item.label}
					</SettingsSidebarNavItem>
				),
			)}
		</div>
	);
};
