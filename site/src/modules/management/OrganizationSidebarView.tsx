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

type OrganizationSettingsNavigationItem = Readonly<{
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

type OrganizationPickerProps = Pick<
	OrganizationsSettingsNavigationProps,
	"activeOrganization" | "organizations" | "permissions"
>;

type OrganizationPickerOptionsProps = OrganizationPickerProps & {
	onSelectOrganization: (organization: Organization) => void;
	onCreateOrganization: () => void;
};

// There is currently an issue with the cmdk component for keyboard navigation.
// https://github.com/pacocoursey/cmdk/issues/322
const OrganizationOption: React.FC<{
	organization: Organization;
	isSelected: boolean;
	onSelect: () => void;
}> = ({ organization, isSelected, onSelect }) => (
	<CommandItem
		value={`${organization.display_name} ${organization.name}`}
		aria-selected={isSelected}
		onSelect={onSelect}
		tabIndex={0}
	>
		<Avatar
			size="sm"
			src={organization.icon}
			fallback={organization.display_name}
		/>
		<span className="truncate">
			{organization.display_name || organization.name}
		</span>
		{isSelected && <CheckIcon className="ml-auto" />}
	</CommandItem>
);

const OrganizationPickerOptions: React.FC<OrganizationPickerOptionsProps> = ({
	activeOrganization,
	organizations,
	permissions,
	onSelectOrganization,
	onCreateOrganization,
}) => (
	<Command loop label="Find organization">
		<CommandInput placeholder="Find organization" />
		<CommandList>
			<CommandEmpty>No organization found.</CommandEmpty>
			<CommandGroup className="pb-2">
				<div className="flex flex-col max-h-65 overflow-y-auto">
					{organizations.map((organization) => (
						<OrganizationOption
							key={organization.id}
							organization={organization}
							isSelected={activeOrganization?.name === organization.name}
							onSelect={() => onSelectOrganization(organization)}
						/>
					))}
				</div>
			</CommandGroup>
			{permissions.createOrganization && (
				<>
					{organizations.length > 1 && <CommandSeparator aria-hidden="true" />}
					<CommandGroup>
						<CommandItem
							className="flex justify-center data-[selected=true]:bg-transparent"
							aria-selected={false}
							onSelect={onCreateOrganization}
						>
							<PlusIcon /> Create organization
						</CommandItem>
					</CommandGroup>
				</>
			)}
		</CommandList>
	</Command>
);

const OrganizationPicker: React.FC<OrganizationPickerProps> = ({
	activeOrganization,
	organizations,
	permissions,
}) => {
	const [isPopoverOpen, setIsPopoverOpen] = useState(false);
	const navigate = useNavigate();

	const onSelectOrganization = (organization: Organization) => {
		setIsPopoverOpen(false);
		navigate(urlForSubpage(organization.name));
	};

	const onCreateOrganization = () => {
		setIsPopoverOpen(false);
		setTimeout(() => navigate("/organizations/new"), 200);
	};

	return (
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
			<PopoverContent
				align="start"
				aria-label="Find organization"
				className="w-60"
			>
				<OrganizationPickerOptions
					activeOrganization={activeOrganization}
					organizations={sortOrganizations(organizations, activeOrganization)}
					permissions={permissions}
					onSelectOrganization={onSelectOrganization}
					onCreateOrganization={onCreateOrganization}
				/>
			</PopoverContent>
		</Popover>
	);
};

/** Displays organization selection and organization-scoped settings navigation. */
export const OrganizationSidebarView: React.FC<
	OrganizationsSettingsNavigationProps
> = ({ activeOrganization, orgPermissions, organizations, permissions }) => (
	<>
		<OrganizationPicker
			activeOrganization={activeOrganization}
			organizations={organizations}
			permissions={permissions}
		/>
		{activeOrganization && orgPermissions && (
			<OrganizationSettingsNavigation
				key={activeOrganization.id}
				organization={activeOrganization}
				orgPermissions={orgPermissions}
			/>
		)}
	</>
);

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
