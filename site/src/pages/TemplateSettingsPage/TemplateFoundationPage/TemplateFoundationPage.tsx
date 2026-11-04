import { useQuery } from "react-query";
import { useParams } from "react-router";
import { checkAuthorization } from "#/api/queries/authCheck";
import { foundations } from "#/api/queries/foundations";
import { foundationUsePermissionChecks } from "#/modules/permissions/foundations";
import { pageTitle } from "#/utils/page";
import { useTemplateSettings } from "../TemplateSettingsLayout";
import { TemplateFoundationPageView } from "./TemplateFoundationPageView";

const TemplateFoundationPage: React.FC = () => {
	const { organization: organizationName = "default" } = useParams() as {
		organization?: string;
	};
	const { template, permissions } = useTemplateSettings();
	const foundationsQuery = useQuery(foundations(template.organization_id));
	// The current foundation is checked even when the user cannot read it, so
	// the page can still explain why switching or detaching is unavailable.
	const checkedFoundations = [
		...(foundationsQuery.data ?? []),
		...(template.foundation_id
			? [
					{
						id: template.foundation_id,
						organization_id: template.organization_id,
					},
				]
			: []),
	];
	const canUseQuery = useQuery({
		...checkAuthorization({
			checks: foundationUsePermissionChecks(checkedFoundations),
		}),
		enabled: foundationsQuery.isSuccess && checkedFoundations.length > 0,
	});

	return (
		<>
			<title>{pageTitle(template.name, "Foundation")}</title>
			<TemplateFoundationPageView
				template={template}
				organizationName={organizationName}
				foundations={foundationsQuery.data}
				foundationsError={foundationsQuery.error}
				canUseByFoundationId={canUseQuery.data}
				canUseError={canUseQuery.error}
				canUpdateTemplate={permissions.canUpdateTemplate}
			/>
		</>
	);
};

export default TemplateFoundationPage;
