import { Navigate, Outlet, useLocation, useParams } from "react-router";
import type { Organization } from "#/api/typesGenerated";
import { useDashboard } from "#/modules/dashboard/useDashboard";

export const TemplateRedirectController: React.FC = () => {
	const { organizations, showOrganizations } = useDashboard();
	const { organization } = useParams() as { organization?: string };
	const location = useLocation();
	// The path segments after /templates, kept as encoded in the URL.
	const segments = location.pathname.split("/").slice(2);

	// We redirect templates without an organization to the default organization,
	// as that's likely what any links floating around expect.
	if (showOrganizations && !organization) {
		return (
			<Navigate
				to={`/templates/${encodeURIComponent(
					getOrganizationNameByDefault(organizations) ?? "",
				)}/${segments.join("/")}${location.search}`}
				replace
			/>
		);
	}

	// `showOrganizations` can only be false when there is a single organization,
	// so it's safe to throw away the organization name.
	if (!showOrganizations && organization) {
		return (
			<Navigate
				to={`/templates/${segments.slice(1).join("/")}${location.search}`}
				replace
			/>
		);
	}

	return <Outlet />;
};

const getOrganizationNameByDefault = (
	organizations: readonly Organization[],
) => {
	return organizations.find((org) => org.is_default)?.name;
};
