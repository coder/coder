import { Suspense } from "react";
import { Navigate, Outlet, useLocation } from "react-router";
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
import { canViewDeploymentSettings } from "#/modules/permissions";
import { RequirePermission } from "#/modules/permissions/RequirePermission";
import { DeploymentSidebar } from "./DeploymentSidebar";
import { getDeploymentSettingsNavigationItems } from "./DeploymentSidebarView";
import { useAdminSettingsBreadcrumbItems } from "./useAdminSettingsBreadcrumbItems";

const DeploymentSettingsLayout: React.FC = () => {
	const { permissions } = useAuthenticated();
	const { entitlements, showOrganizations, buildInfo } = useDashboard();
	const location = useLocation();
	const adminItems = useAdminSettingsBreadcrumbItems("Deployment");

	if (location.pathname === "/deployment") {
		return (
			<Navigate
				to={
					permissions.viewDeploymentConfig
						? "/deployment/overview"
						: "/deployment/users"
				}
				replace
			/>
		);
	}

	// The deployment settings page also contains users and groups and more so
	// this page must be visible if you can see any of these.
	const canViewDeploymentSettingsPage = canViewDeploymentSettings(permissions);
	const deploymentItems = getDeploymentSettingsNavigationItems({
		permissions,
		showOrganizations,
		hidePremiumTab: entitlements.has_license && !entitlements.trial,
		buildInfo,
	});
	const currentDeploymentItems = markCurrentMobileSettingsBreadcrumbItem(
		deploymentItems,
		location.pathname,
	);
	const currentPage = currentDeploymentItems.find(
		(item): item is MobileSettingsBreadcrumbMenuItem =>
			item !== "separator" && item.current === true,
	);

	return (
		<RequirePermission isFeatureVisible={canViewDeploymentSettingsPage}>
			<div>
				<div className="hidden lg:block">
					<Breadcrumb>
						<BreadcrumbList>
							<BreadcrumbItem>
								<BreadcrumbPage>Admin settings</BreadcrumbPage>
							</BreadcrumbItem>
							<BreadcrumbSeparator />
							<BreadcrumbItem>
								<BreadcrumbPage className="text-content-primary">
									Deployment
								</BreadcrumbPage>
							</BreadcrumbItem>
						</BreadcrumbList>
					</Breadcrumb>
				</div>
				<MobileSettingsBreadcrumb
					className="lg:hidden"
					items={[
						{ label: "Deployment", menu: adminItems },
						{
							label: currentPage?.label ?? "Overview",
							current: true,
							menu: currentDeploymentItems,
						},
					]}
				/>
				<SettingsBreadcrumbDivider className="hidden lg:block" />
				<section className="px-4 sm:px-6 lg:px-10 max-w-(--breakpoint-2xl) mx-auto">
					<div className="flex flex-col gap-8 py-6 lg:flex-row lg:gap-28 lg:py-10">
						<div className="hidden lg:block">
							<DeploymentSidebar />
						</div>
						<div className="grow min-w-0">
							<Suspense fallback={<Loader />}>
								<Outlet />
							</Suspense>
						</div>
					</div>
				</section>
			</div>
		</RequirePermission>
	);
};

export default DeploymentSettingsLayout;
