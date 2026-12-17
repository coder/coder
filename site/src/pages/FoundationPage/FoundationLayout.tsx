import { createContext, Suspense, useContext } from "react";
import { useQuery, useQueryClient } from "react-query";
import { Outlet, useMatch, useParams } from "react-router";
import { getErrorStatus } from "#/api/errors";
import { checkAuthorization } from "#/api/queries/authCheck";
import { foundation, foundationBuild } from "#/api/queries/foundations";
import type { Foundation } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Loader } from "#/components/Loader/Loader";
import { Margins } from "#/components/Margins/Margins";
import { LinkTabs, LinkTabsList, TabLink } from "#/components/Tabs/Tabs";
import {
	canStartFoundationDestroyPlan,
	canStartFoundationPlan,
} from "#/modules/foundations/foundationState";
import { latestFoundationVersionId } from "#/modules/foundations/foundationVersions";
import { useStartFoundationPlan } from "#/modules/foundations/useStartFoundationPlan";
import {
	type FoundationPermissions,
	foundationPermissionChecks,
} from "#/modules/permissions/foundations";
import NotFoundPage from "#/pages/NotFoundPage/NotFoundPage";
import { FoundationPageHeader } from "./FoundationPageHeader";

type FoundationLayoutContextValue = {
	foundation: Foundation;
	/** The organization as the URL names it. */
	organizationName: string;
	/** The foundation as the URL names it; query keys use it. */
	foundationName: string;
	permissions: FoundationPermissions;
};

const FoundationLayoutContext = createContext<
	FoundationLayoutContextValue | undefined
>(undefined);

/** The foundation and the checks on it, for the tabs of `FoundationLayout`. */
export const useFoundationLayoutContext = (): FoundationLayoutContextValue => {
	const context = useContext(FoundationLayoutContext);
	if (!context) {
		throw new Error(
			"useFoundationLayoutContext only can be used inside of FoundationLayout",
		);
	}
	return context;
};

/** The header and tabs of a foundation's pages, around the active tab. */
const FoundationLayout: React.FC = () => {
	const queryClient = useQueryClient();
	const { organization = "", foundation: foundationName = "" } = useParams();
	const tabMatch = useMatch("/foundations/:organization/:foundation/:tab/*");
	const buildMatch = useMatch(
		"/foundations/:organization/:foundation/builds/:buildNumber",
	);
	const shownBuildNumber = buildMatch?.params.buildNumber;
	const foundationQuery = useQuery(
		foundation(queryClient, organization, foundationName),
	);
	const permissionsQuery = useQuery({
		...checkAuthorization<FoundationPermissions>({
			checks: foundationPermissionChecks(
				foundationQuery.data?.organization_id ?? "",
			),
		}),
		enabled: Boolean(foundationQuery.data),
	});
	const inProgressBuildId = foundationQuery.data?.in_progress_build_id;
	// Keeps the in-progress build polling on every tab; when it completes, its
	// read reads the foundation again.
	useQuery({
		...foundationBuild(
			queryClient,
			organization,
			foundationName,
			inProgressBuildId ?? "",
		),
		enabled: Boolean(inProgressBuildId),
	});
	const shownBuildQuery = useQuery({
		...foundationBuild(
			queryClient,
			organization,
			foundationName,
			shownBuildNumber ?? "",
		),
		enabled: Boolean(shownBuildNumber),
	});
	const { startPlan, isPlanning } = useStartFoundationPlan(
		organization,
		foundationName,
	);

	if (getErrorStatus(foundationQuery.error) === 404) {
		return <NotFoundPage />;
	}

	const error = foundationQuery.error ?? permissionsQuery.error;
	if (!foundationQuery.data || !permissionsQuery.data) {
		if (error) {
			return (
				<Margins className="py-12">
					<ErrorAlert error={error} />
				</Margins>
			);
		}
		return <Loader />;
	}

	// A Plan's page offers "Plan again" in place of the header's Plan, so on a
	// build's page the header shows Plan only once the build is read.
	const isPlanPage = shownBuildQuery.data?.action === "plan";
	const isShownBuildUnread =
		shownBuildNumber !== undefined && !shownBuildQuery.data;

	return (
		<div className="pb-12">
			<FoundationPageHeader
				foundation={foundationQuery.data}
				organizationName={organization}
				canPlan={
					canStartFoundationPlan(foundationQuery.data, permissionsQuery.data) &&
					latestFoundationVersionId(foundationQuery.data) !== undefined &&
					!isPlanPage &&
					!isShownBuildUnread
				}
				canPlanDestroy={canStartFoundationDestroyPlan(
					foundationQuery.data,
					permissionsQuery.data,
				)}
				isPlanning={isPlanning}
				onPlan={(planMode) => startPlan(planMode)}
			/>

			<LinkTabs
				active={tabMatch?.params.tab ?? "overview"}
				className="mb-10 -mt-3"
			>
				<Margins>
					<LinkTabsList>
						<TabLink to="." value="overview">
							Overview
						</TabLink>
						<TabLink to="files" value="files">
							Files
						</TabLink>
						<TabLink to="versions" value="versions">
							Versions
						</TabLink>
						<TabLink to="builds" value="builds">
							Builds
						</TabLink>
						{(permissionsQuery.data.canUpdateFoundation ||
							permissionsQuery.data.canDeleteFoundation) && (
							<TabLink to="settings" value="settings">
								Settings
							</TabLink>
						)}
					</LinkTabsList>
				</Margins>
			</LinkTabs>

			<Margins>
				{error && <ErrorAlert error={error} className="mb-6" />}
				<FoundationLayoutContext.Provider
					value={{
						foundation: foundationQuery.data,
						organizationName: organization,
						foundationName,
						permissions: permissionsQuery.data,
					}}
				>
					<Suspense fallback={<Loader />}>
						<Outlet />
					</Suspense>
				</FoundationLayoutContext.Provider>
			</Margins>
		</div>
	);
};

export default FoundationLayout;
