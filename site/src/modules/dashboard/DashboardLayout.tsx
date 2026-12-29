import { cn } from "cn";
import { Suspense } from "react";
import { Outlet } from "react-router";
import { Loader } from "#/components/Loader/Loader";
import { SkipLink, useSkipLinkTarget } from "#/components/SkipLink/SkipLink";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { useMediaQuery } from "#/hooks/useMediaQuery";
import { AnnouncementBanners } from "#/modules/dashboard/AnnouncementBanners/AnnouncementBanners";
import { LicenseBanner } from "#/modules/dashboard/LicenseBanner/LicenseBanner";
import { belowMdViewportMediaQuery } from "#/utils/mobile";
import { DeploymentBanner } from "./DeploymentBanner/DeploymentBanner";
import { Navbar } from "./Navbar/Navbar";
import { UpdateCheckNotice } from "./UpdateCheckNotice/UpdateCheckNotice";
import { useUpdateCheck } from "./useUpdateCheck";

export const DashboardLayout: React.FC = () => {
	const mainContent = useSkipLinkTarget<HTMLElement>("main-content");
	const { permissions } = useAuthenticated();
	const updateCheck = useUpdateCheck(permissions.viewDeploymentConfig);
	const canViewDeployment = Boolean(permissions.viewDeploymentConfig);
	const isBelowMdViewport = useMediaQuery(belowMdViewportMediaQuery);

	return (
		<div className="flex h-dvh flex-col overflow-hidden md:h-auto md:min-h-screen md:overflow-visible">
			<div className="shrink-0">
				{canViewDeployment && <LicenseBanner />}
				<AnnouncementBanners />
			</div>

			<div className="flex min-h-0 flex-1 flex-col justify-between md:min-h-screen md:flex-none">
				<SkipLink target={mainContent}>Skip to main content</SkipLink>
				<Navbar />

				<div
					role={isBelowMdViewport ? "region" : undefined}
					aria-label={isBelowMdViewport ? "Main content" : undefined}
					tabIndex={isBelowMdViewport ? 0 : undefined}
					className={cn(
						"relative flex flex-col flex-1 min-h-0",
						"overflow-y-auto md:overflow-visible",
						"focus:outline-hidden focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-content-link",
					)}
				>
					<main
						{...mainContent}
						tabIndex={-1}
						className="relative flex flex-col flex-1 min-h-0 focus:outline-hidden"
					>
						<Suspense fallback={<Loader />}>
							<Outlet />
						</Suspense>
					</main>
				</div>

				<DeploymentBanner />

				{updateCheck.isVisible && updateCheck.data && (
					<UpdateCheckNotice
						version={updateCheck.data.version}
						releaseNotesUrl={updateCheck.data.url}
						onDismiss={updateCheck.dismiss}
						aboveDeploymentBanner={Boolean(permissions.viewDeploymentStats)}
					/>
				)}
			</div>
		</div>
	);
};

export const DashboardFullPage: React.FC<React.ComponentProps<"div">> = ({
	children,
	...attrs
}) => {
	return (
		<div {...attrs} className="flex-1 flex flex-col basis-0 min-h-full">
			{children}
		</div>
	);
};
