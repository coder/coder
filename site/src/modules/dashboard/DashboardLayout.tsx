import { cn } from "cn";
import { Suspense, useRef } from "react";
import { Outlet } from "react-router";
import { Loader } from "#/components/Loader/Loader";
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
	const mainRef = useRef<HTMLElement>(null);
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
				<a
					href="#main-content"
					onClick={(e) => {
						e.preventDefault();
						mainRef.current?.focus();
					}}
					className="sr-only focus-visible:not-sr-only focus-visible:absolute focus-visible:z-50 focus-visible:p-4 focus-visible:bg-surface-primary focus-visible:text-content-primary"
				>
					Skip to main content
				</a>
				<Navbar />

				<div
					role={isBelowMdViewport ? "group" : undefined}
					aria-label={isBelowMdViewport ? "Main content" : undefined}
					// oxlint-disable-next-line jsx-a11y/no-noninteractive-tabindex -- keyboard users scroll dashboard content from this group.
					tabIndex={isBelowMdViewport ? 0 : undefined}
					className={cn(
						"relative flex flex-col flex-1 min-h-0",
						"overflow-y-auto md:overflow-visible",
						"focus:outline-hidden focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-content-link",
					)}
				>
					<main
						ref={mainRef}
						id="main-content"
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
