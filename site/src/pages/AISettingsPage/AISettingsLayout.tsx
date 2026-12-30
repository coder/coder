import { Suspense } from "react";
import { Outlet, useLocation } from "react-router";
import { Loader } from "#/components/Loader/Loader";
import {
	MobileSettingsBreadcrumb,
	type MobileSettingsBreadcrumbMenuItem,
	markCurrentMobileSettingsBreadcrumbItem,
} from "#/components/MobileSettingsBreadcrumb/MobileSettingsBreadcrumb";
import { useAISettingsSidebarProps } from "#/modules/management/AISettingsSidebar";
import AISettingsSidebarView, {
	getAISettingsNavigationItems,
} from "#/modules/management/AISettingsSidebarView";
import { useAdminSettingsBreadcrumbItems } from "#/modules/management/useAdminSettingsBreadcrumbItems";
import { modelOrganizationSearchParam } from "./ModelsPage/organizationModels";

/** Organization models pages sit outside the path the Models item links to. */
const organizationModelsPathPattern = /\/organizations\/[^/]+\/models(\/|$)/;

const AISettingsLayout = () => {
	const sidebarProps = useAISettingsSidebarProps();
	const adminItems = useAdminSettingsBreadcrumbItems("AI");
	const hasOtherAdminArea = adminItems.some((item) => item.label !== "AI");
	const location = useLocation();
	const organizationName = new URLSearchParams(location.search).get(
		modelOrganizationSearchParam,
	);
	const navigationItems = getAISettingsNavigationItems(
		sidebarProps,
		organizationName,
	);
	const currentItems = markCurrentMobileSettingsBreadcrumbItem(
		navigationItems,
		location.pathname,
	);
	const currentAIItems = organizationModelsPathPattern.test(location.pathname)
		? currentItems.map((item) =>
				item === "separator"
					? item
					: { ...item, current: item.label === "Models" },
			)
		: currentItems;
	const currentPage = currentAIItems.find(
		(item): item is MobileSettingsBreadcrumbMenuItem =>
			item !== "separator" && item.current === true,
	);

	return (
		<>
			<MobileSettingsBreadcrumb
				className="lg:hidden"
				items={
					sidebarProps.isLoading
						? [{ label: "AI settings", current: true }]
						: [
								{
									label: "AI settings",
									menu: hasOtherAdminArea ? adminItems : undefined,
								},
								{
									label: currentPage?.label ?? "AI settings",
									current: true,
									menu: currentAIItems,
								},
							]
				}
			/>
			<section className="px-4 sm:px-6 lg:px-10 w-full max-w-(--breakpoint-2xl) mx-auto">
				<div className="flex flex-col gap-8 py-6 lg:flex-row lg:gap-28 lg:py-10">
					<div className="hidden lg:block">
						<AISettingsSidebarView {...sidebarProps} />
					</div>
					<div className="grow min-w-0">
						<Suspense fallback={<Loader />}>
							<Outlet />
						</Suspense>
					</div>
				</div>
			</section>
		</>
	);
};

export default AISettingsLayout;
