import { Suspense } from "react";
import { Outlet, useLocation } from "react-router";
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
import { pageTitle } from "#/utils/page";
import { getUserSettingsNavigationItems, Sidebar } from "./Sidebar";

const Layout: React.FC = () => {
	const { user: me } = useAuthenticated();
	const { entitlements, buildInfo } = useDashboard();
	const location = useLocation();
	const userSettingsItems = getUserSettingsNavigationItems(
		buildInfo.oauth2_provider,
		entitlements.features.advanced_template_scheduling.enabled,
	);
	const currentUserSettingsItems = markCurrentMobileSettingsBreadcrumbItem(
		userSettingsItems,
		location.pathname,
	);
	const currentPage = currentUserSettingsItems.find(
		(item): item is MobileSettingsBreadcrumbMenuItem =>
			item !== "separator" && item.current === true,
	);

	return (
		<>
			<title>{pageTitle("Settings")}</title>

			<div>
				<div className="hidden lg:block">
					<Breadcrumb>
						<BreadcrumbList>
							<BreadcrumbItem>
								<BreadcrumbPage className="text-content-primary">
									User settings
								</BreadcrumbPage>
							</BreadcrumbItem>
							<BreadcrumbSeparator />
							<BreadcrumbItem>
								<BreadcrumbPage className="flex items-center gap-2">
									<Avatar
										size="sm"
										fallback={me.username}
										src={me.avatar_url}
									/>
									{me.username}
								</BreadcrumbPage>
							</BreadcrumbItem>
						</BreadcrumbList>
					</Breadcrumb>
				</div>
				<MobileSettingsBreadcrumb
					className="lg:hidden"
					items={[
						{ label: "Settings" },
						{
							label: currentPage?.label ?? "Account",
							current: true,
							menu: currentUserSettingsItems,
						},
					]}
				/>
				<SettingsBreadcrumbDivider className="hidden lg:block" />

				<section className="px-4 sm:px-6 lg:px-10 max-w-(--breakpoint-2xl) mx-auto">
					<div className="flex flex-col gap-8 py-6 lg:flex-row lg:gap-28 lg:py-10">
						<div className="hidden lg:block">
							<Sidebar />
						</div>
						<div className="grow min-w-0">
							<Suspense fallback={<Loader />}>
								<Outlet />
							</Suspense>
						</div>
					</div>
				</section>
			</div>
		</>
	);
};

export default Layout;
