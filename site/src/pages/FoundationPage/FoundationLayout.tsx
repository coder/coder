import { createContext, Suspense, useContext } from "react";
import { useQuery } from "react-query";
import { Outlet, useLocation, useParams } from "react-router";
import { checkAuthorization } from "#/api/queries/authCheck";
import { foundation, foundations } from "#/api/queries/foundations";
import type { Foundation } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Loader } from "#/components/Loader/Loader";
import { Margins } from "#/components/Margins/Margins";
import { LinkTabs, LinkTabsList, TabLink } from "#/components/Tabs/Tabs";
import {
	type FoundationPermissions,
	foundationPermissionChecks,
} from "#/modules/permissions/foundations";
import NotFoundPage from "#/pages/NotFoundPage/NotFoundPage";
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
	const { organization: organizationName = "", foundation: foundationName } =
		useParams();
	const location = useLocation();

	// The API addresses foundations by ID, so the name in the URL is resolved
	// through the organization's list.
	const foundationsQuery = useQuery(foundations(organizationName));
	const listed = foundationsQuery.data?.find(
		(item) => item.name === foundationName,
	);
	const foundationQuery = useQuery({
		...foundation(listed?.id ?? ""),
		enabled: Boolean(listed),
		placeholderData: listed,
	});
	const permissionsQuery = useQuery({
		...checkAuthorization<FoundationPermissions>({
			checks: foundationPermissionChecks({
				id: listed?.id ?? "",
				organization_id: listed?.organization_id ?? "",
			}),
		}),
		enabled: Boolean(listed),
	});

	const error =
		foundationsQuery.error ?? foundationQuery.error ?? permissionsQuery.error;
	if (foundationsQuery.data && !listed) {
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
	const lastSegment = location.pathname.split("/").filter(Boolean).at(-1);
	const activeTab =
		lastSegment && lastSegment !== foundationName ? lastSegment : "overview";

	return (
		<div className="pb-12">
			<FoundationPageHeader foundation={foundationQuery.data} />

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
