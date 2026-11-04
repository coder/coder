import {
	createContext,
	Suspense,
	useContext,
	useEffect,
	useState,
} from "react";
import { useQuery } from "react-query";
import {
	Outlet,
	useLocation,
	useNavigate,
	useParams,
	useResolvedPath,
} from "react-router";
import { getErrorStatus } from "#/api/errors";
import { checkAuthorization } from "#/api/queries/authCheck";
import { foundation, foundations } from "#/api/queries/foundations";
import type { Foundation } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Loader } from "#/components/Loader/Loader";
import { Margins } from "#/components/Margins/Margins";
import { LinkTabs, LinkTabsList, TabLink } from "#/components/Tabs/Tabs";
import { toast } from "#/components/Toaster/toast";
import { foundationBuildRefetchInterval } from "#/modules/foundations/builds";
import {
	type FoundationPermissions,
	foundationPermissionChecks,
} from "#/modules/permissions/foundations";
import NotFoundPage from "#/pages/NotFoundPage/NotFoundPage";
import { FoundationBuildButtons } from "./FoundationBuildButtons";
import { FoundationPageHeader } from "./FoundationPageHeader";

type FoundationLayoutContextValue = {
	foundation: Foundation;
	/** The organization segment of the URL, its name. */
	organizationName: string;
	permissions: FoundationPermissions;
};

const FoundationLayoutContext = createContext<
	FoundationLayoutContextValue | undefined
>(undefined);

/** Returns the foundation that the enclosing FoundationLayout resolved. */
export const useFoundationLayoutContext = (): FoundationLayoutContextValue => {
	const context = useContext(FoundationLayoutContext);
	if (!context) {
		throw new Error(
			"useFoundationLayoutContext only can be used inside of FoundationLayout",
		);
	}
	return context;
};

/**
 * Resolves the foundation named in the URL and renders its header and tabs
 * around the active tab's page.
 */
export const FoundationLayout: React.FC = () => {
	const {
		organization: organizationName = "",
		foundation: foundationName = "",
	} = useParams();
	const location = useLocation();
	const navigate = useNavigate();
	const layoutPath = useResolvedPath(".").pathname;

	// The API addresses foundations by ID, so the name in the URL is resolved
	// through the organization's list.
	const foundationsQuery = useQuery(foundations(organizationName));
	const listed = foundationsQuery.data?.find(
		(item) => item.name === foundationName,
	);
	// A refetched list drops a foundation that was just renamed or deleted, so
	// keep following the one this URL resolved to until the URL changes.
	const routeKey = `${organizationName}/${foundationName}`;
	const [lastResolved, setLastResolved] = useState<{
		routeKey: string;
		foundation: Foundation;
	}>();
	if (
		listed &&
		(lastResolved?.routeKey !== routeKey ||
			lastResolved.foundation.id !== listed.id)
	) {
		setLastResolved({ routeKey, foundation: listed });
	}
	const routeFoundation =
		listed ??
		(lastResolved?.routeKey === routeKey ? lastResolved.foundation : undefined);

	const foundationQuery = useQuery({
		...foundation(routeFoundation?.id ?? ""),
		enabled: Boolean(routeFoundation),
		placeholderData: routeFoundation,
		// An Apply or Destroy changes the foundation's status, outputs, and fence
		// when it finishes, and only the build page follows its log stream.
		refetchInterval: ({ state }) =>
			state.data?.active_build_id ? foundationBuildRefetchInterval : false,
	});
	const permissionsQuery = useQuery({
		...checkAuthorization<FoundationPermissions>({
			checks: foundationPermissionChecks({
				id: routeFoundation?.id ?? "",
				organization_id: routeFoundation?.organization_id ?? "",
			}),
		}),
		enabled: Boolean(routeFoundation),
	});

	// A Destroy queued by deleting the foundation removes it when it succeeds.
	const isDeleted = getErrorStatus(foundationQuery.error) === 404;
	useEffect(() => {
		if (!isDeleted) {
			return;
		}
		toast.success(`Foundation "${foundationName}" was deleted.`);
		navigate("/foundations", { replace: true });
	}, [isDeleted, foundationName, navigate]);

	const error =
		foundationsQuery.error ?? foundationQuery.error ?? permissionsQuery.error;
	if (isDeleted) {
		return <Loader />;
	}
	if (foundationsQuery.data && !routeFoundation) {
		// The cached list can predate a foundation that was just created, so
		// wait for its refetch before deciding the foundation is missing.
		return foundationsQuery.isFetching ? <Loader /> : <NotFoundPage />;
	}
	if (!foundationQuery.data || !permissionsQuery.data) {
		return error ? (
			<Margins className="py-12">
				<ErrorAlert error={error} />
			</Margins>
		) : (
			<Loader />
		);
	}

	const permissions = permissionsQuery.data;
	const activeTab =
		location.pathname.slice(layoutPath.length).split("/").find(Boolean) ??
		"overview";

	return (
		<div className="pb-12">
			<FoundationPageHeader
				foundation={foundationQuery.data}
				actions={
					(permissions.updateFoundation || permissions.applyFoundation) && (
						<FoundationBuildButtons
							foundation={foundationQuery.data}
							organizationName={organizationName}
							permissions={permissions}
						/>
					)
				}
			/>

			{Boolean(error) && (
				<Margins className="mb-6">
					<ErrorAlert error={error} />
				</Margins>
			)}

			<LinkTabs active={activeTab} className="mb-10 -mt-3">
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
						{(permissions.updateFoundation || permissions.deleteFoundation) && (
							<TabLink to="settings" value="settings">
								Settings
							</TabLink>
						)}
					</LinkTabsList>
				</Margins>
			</LinkTabs>

			<Margins>
				<FoundationLayoutContext.Provider
					value={{
						foundation: foundationQuery.data,
						organizationName,
						permissions,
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
