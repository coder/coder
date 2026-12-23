import { Navigate, Outlet, useLocation, useParams } from "react-router";
import type { Organization } from "#/api/typesGenerated";
import { useDashboard } from "#/modules/dashboard/useDashboard";

export const TemplateRedirectController: React.FC = () => {
	const { organizations, showOrganizations } = useDashboard();
	const { organization } = useParams() as { organization?: string };
	const location = useLocation();
	// ["", "templates", ...], each segment still encoded as in the URL.
	const pathSegments = location.pathname.split("/");

	// We redirect templates without an organization to the default organization,
	// as that's likely what any links floating around expect.
	if (showOrganizations && !organization) {
		// "/templates/:template/*" without the "/templates/" prefix.
		const templatePath = pathSegments.slice(2).join("/");
		const defaultOrganization = String(
			getOrganizationNameByDefault(organizations),
		);
		return (
			<Navigate
				to={`/templates/${encodeURIComponent(defaultOrganization)}/${templatePath}${location.search}${location.hash}`}
				replace
			/>
		);
	}

	// `showOrganizations` can only be false when there is a single organization,
	// so it's safe to throw away the organization name.
	if (!showOrganizations && organization) {
		// "/templates/:organization/:template/*" without the "/templates/:organization/" prefix.
		const templatePath = pathSegments.slice(3).join("/");
		return (
			<Navigate
				to={`/templates/${templatePath}${location.search}${location.hash}`}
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
