import { PlusIcon } from "lucide-react";
import { createContext, Suspense, useContext } from "react";
import { useQuery } from "react-query";
import { Outlet, useLocation, useParams } from "react-router";
import { organizationsPermissions } from "#/api/queries/organizations";
import type { Organization } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Avatar } from "#/components/Avatar/Avatar";
import {
	Breadcrumb,
	BreadcrumbItem,
	BreadcrumbList,
	BreadcrumbPage,
	BreadcrumbSeparator,
} from "#/components/Breadcrumb/Breadcrumb";
import { Loader } from "#/components/Loader/Loader";
import {
	MobileSettingsBreadcrumb,
	type MobileSettingsBreadcrumbMenuItem,
	markCurrentMobileSettingsBreadcrumbItem,
	SettingsBreadcrumbDivider,
} from "#/components/MobileSettingsBreadcrumb/MobileSettingsBreadcrumb";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import {
	canViewOrganization,
	type OrganizationPermissions,
} from "#/modules/permissions/organizations";
import NotFoundPage from "#/pages/NotFoundPage/NotFoundPage";
import {
	getOrganizationSettingsNavigationItems,
	sortOrganizations,
} from "./OrganizationSidebarView";
import { useAdminSettingsBreadcrumbItems } from "./useAdminSettingsBreadcrumbItems";

export const OrganizationSettingsContext = createContext<
	OrganizationSettingsValue | undefined
>(undefined);

type OrganizationSettingsValue = Readonly<{
	organizations: readonly Organization[];
	organizationPermissionsByOrganizationId: Record<
		string,
		OrganizationPermissions
	>;
	organization?: Organization;
	organizationPermissions?: OrganizationPermissions;
}>;

export const useOrganizationSettings = (): OrganizationSettingsValue => {
	const context = useContext(OrganizationSettingsContext);

	if (!context) {
		throw new Error(
			"useOrganizationSettings should be used inside of OrganizationSettingsLayout or with the default values in case of testing.",
		);
	}

	return context;
};

const OrganizationSettingsLayout: React.FC = () => {
	const { organizations } = useDashboard();
	const { permissions } = useAuthenticated();
	const { organization: orgName } = useParams<{ organization?: string }>();
	const adminItems = useAdminSettingsBreadcrumbItems("Organizations");
	const orgPermissionsQuery = useQuery(
		organizationsPermissions(
			organizations?.map((organization) => organization.id),
		),
	);

	if (orgPermissionsQuery.isError) {
		return <ErrorAlert error={orgPermissionsQuery.error} />;
	}

	if (!orgPermissionsQuery.data) {
		return <Loader />;
	}

	const viewableOrganizations = organizations.filter((organization) =>
		canViewOrganization(orgPermissionsQuery.data[organization.id]),
	);
	const organization = orgName
		? organizations.find((candidate) => candidate.name === orgName)
		: undefined;
	const organizationPermissions =
		organization && orgPermissionsQuery.data[organization.id];

	// It's currently up to each individual page to show an empty state if there
	// is no matching organization. This is weird and we should probably fix it
	// eventually, but if we handled it here it would break the /new route, and
	// refactoring to fix _that_ is a non-trivial amount of work.
	if (organization && !canViewOrganization(organizationPermissions)) {
		return <NotFoundPage />;
	}

	return (
		<OrganizationSettingsContent
			organizations={viewableOrganizations}
			organizationPermissionsByOrganizationId={orgPermissionsQuery.data}
			organization={organization}
			organizationPermissions={organizationPermissions}
			canCreateOrganization={permissions.createOrganization}
			adminItems={adminItems}
		/>
	);
};

export default OrganizationSettingsLayout;

type OrganizationSettingsContentProps = {
	organizations: readonly Organization[];
	organizationPermissionsByOrganizationId: Record<
		string,
		OrganizationPermissions
	>;
	organization?: Organization;
	organizationPermissions?: OrganizationPermissions;
	canCreateOrganization: boolean;
	adminItems: readonly MobileSettingsBreadcrumbMenuItem[];
};

const OrganizationSettingsContent: React.FC<
	OrganizationSettingsContentProps
> = ({
	organizations,
	organizationPermissionsByOrganizationId,
	organization,
	organizationPermissions,
	canCreateOrganization,
	adminItems,
}) => (
	<OrganizationSettingsContext.Provider
		value={{
			organizations,
			organizationPermissionsByOrganizationId,
			organization,
			organizationPermissions,
		}}
	>
		<div>
			<OrganizationSettingsBreadcrumbs
				organizations={organizations}
				organization={organization}
				organizationPermissions={organizationPermissions}
				canCreateOrganization={canCreateOrganization}
				adminItems={adminItems}
			/>
			<Suspense fallback={<Loader />}>
				<Outlet />
			</Suspense>
		</div>
	</OrganizationSettingsContext.Provider>
);

const getOrganizationPickerItems = (
	organizations: readonly Organization[],
	selectedOrganization: Organization | undefined,
	canCreateOrganization: boolean,
): (MobileSettingsBreadcrumbMenuItem | "separator")[] => [
	...sortOrganizations(organizations, selectedOrganization).map((org) => ({
		label: org.display_name || org.name,
		to: `/organizations/${org.name}`,
		current: org.id === selectedOrganization?.id,
		leadingIcon: (
			<Avatar size="sm" src={org.icon} fallback={org.display_name} />
		),
	})),
	...(canCreateOrganization
		? [
				...(organizations.length > 1 ? (["separator"] as const) : []),
				{
					label: "Create organization",
					to: "/organizations/new",
					leadingIcon: <PlusIcon />,
				},
			]
		: []),
];

type OrganizationSettingsBreadcrumbsProps = Pick<
	OrganizationSettingsContentProps,
	| "organizations"
	| "organization"
	| "organizationPermissions"
	| "canCreateOrganization"
	| "adminItems"
>;

const OrganizationSettingsBreadcrumbs: React.FC<
	OrganizationSettingsBreadcrumbsProps
> = ({
	organizations,
	organization,
	organizationPermissions,
	canCreateOrganization,
	adminItems,
}) => {
	const { pathname } = useLocation();
	const organizationPickerItems = getOrganizationPickerItems(
		organizations,
		organization,
		canCreateOrganization,
	);
	const organizationPages = getOrganizationSettingsNavigationItems(
		organization,
		organizationPermissions,
	);
	const currentOrganizationPages = markCurrentMobileSettingsBreadcrumbItem(
		organizationPages,
		pathname,
	);
	const currentPage = currentOrganizationPages.find(
		(item): item is MobileSettingsBreadcrumbMenuItem =>
			item !== "separator" && item.current === true,
	);

	return (
		<>
			<DesktopOrganizationBreadcrumb organization={organization} />
			<MobileSettingsBreadcrumb
				className="lg:hidden"
				items={[
					{ label: "Organizations", menu: adminItems },
					...(organization
						? [
								{
									label: organization.display_name || organization.name,
									menu: organizationPickerItems,
								},
								{
									label: currentPage?.label ?? "Members",
									current: true,
									menu: currentOrganizationPages,
								},
							]
						: []),
				]}
			/>
			<SettingsBreadcrumbDivider className="hidden lg:block" />
		</>
	);
};

type DesktopOrganizationBreadcrumbProps = {
	organization?: Organization;
};

const DesktopOrganizationBreadcrumb: React.FC<
	DesktopOrganizationBreadcrumbProps
> = ({ organization }) => (
	<div className="hidden lg:block">
		<Breadcrumb>
			<BreadcrumbList>
				<BreadcrumbItem>
					<BreadcrumbPage>Admin settings</BreadcrumbPage>
				</BreadcrumbItem>
				<BreadcrumbSeparator />
				<BreadcrumbItem>
					<BreadcrumbPage className="flex items-center gap-2">
						Organizations
					</BreadcrumbPage>
				</BreadcrumbItem>
				{organization && (
					<>
						<BreadcrumbSeparator />
						<BreadcrumbItem>
							<BreadcrumbPage className="text-content-primary">
								<Avatar
									key={organization.id}
									size="sm"
									fallback={organization.display_name}
									src={organization.icon}
								/>
								{organization.display_name}
							</BreadcrumbPage>
						</BreadcrumbItem>
					</>
				)}
			</BreadcrumbList>
		</Breadcrumb>
	</div>
);
