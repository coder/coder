import { useQuery } from "react-query";
import { useParams } from "react-router";
import { checkAuthorization } from "#/api/queries/authCheck";
import { foundations } from "#/api/queries/foundations";
import { provisionerDaemons } from "#/api/queries/organizations";
import { templateVersion } from "#/api/queries/templates";
import { foundationUsePermissionChecks } from "#/modules/permissions/foundations";
import { organizationPermissionChecks } from "#/modules/permissions/organizations";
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
	// The provisioner daemons endpoint authorizes on provisioner jobs.
	const provisionerPermissionsQuery = useQuery(
		checkAuthorization({
			checks: {
				viewProvisionerDaemons: organizationPermissionChecks(
					template.organization_id,
				).viewProvisionerJobs,
			},
		}),
	);
	// Approximates workspace build tags with the active version's import job
	// tags. Builds can differ through coder_workspace_tags, the owner of
	// user-scoped tags, or an older template version.
	const activeVersionQuery = useQuery({
		...templateVersion(template.active_version_id),
		enabled: Boolean(provisionerPermissionsQuery.data?.viewProvisionerDaemons),
	});
	const activeVersionJobTags = activeVersionQuery.data?.job.tags;
	// The server matches daemon tags the same way job acquisition does.
	const daemonsQuery = useQuery({
		...provisionerDaemons(template.organization_id, {
			tags: JSON.stringify(activeVersionJobTags),
		}),
		enabled: activeVersionJobTags !== undefined,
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
				workspaceProvisioners={{
					tags: activeVersionJobTags,
					daemons: daemonsQuery.data,
					error: daemonsQuery.data
						? undefined
						: (provisionerPermissionsQuery.error ??
							activeVersionQuery.error ??
							daemonsQuery.error),
				}}
			/>
		</>
	);
};

export default TemplateFoundationPage;
