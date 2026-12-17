import { ExternalLinkIcon } from "lucide-react";
import { useEffect } from "react";
import { useQuery } from "react-query";
import { useLocation, useNavigate, useParams } from "react-router";
import {
	previousTemplateVersion,
	templateFiles,
} from "#/api/queries/templates";
import { Alert, AlertDescription, AlertTitle } from "#/components/Alert/Alert";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Button } from "#/components/Button/Button";
import { Loader } from "#/components/Loader/Loader";
import { linkToTemplate, useLinks } from "#/modules/navigation";
import { RequirePermission } from "#/modules/permissions/RequirePermission";
import { TemplateFiles } from "#/modules/templates/TemplateFiles/TemplateFiles";
import { useTemplateLayoutContext } from "#/pages/TemplatePage/TemplateLayout";
import { docs } from "#/utils/docs";
import { getTemplatePageTitle } from "../utils";

const TemplateFilesPage: React.FC = () => {
	const { organization: organizationName = "default" } = useParams() as {
		organization?: string;
	};
	const location = useLocation();
	const navigate = useNavigate();
	const getLink = useLinks();
	const locationState = location.state as { justCreated?: boolean } | null;
	const justCreated = locationState?.justCreated === true;

	useEffect(() => {
		if (justCreated) {
			navigate(location.pathname, { replace: true, state: {} });
		}
	}, [justCreated, navigate, location.pathname]);
	const { template, activeVersion, permissions } = useTemplateLayoutContext();
	const currentFilesQuery = useQuery({
		...templateFiles(activeVersion.job.file_id),
		enabled: permissions.canUpdateTemplate,
	});
	const currentFiles = currentFilesQuery.data;
	const previousVersionQuery = useQuery({
		...previousTemplateVersion(
			organizationName,
			template.name,
			activeVersion.name,
		),
		enabled: permissions.canUpdateTemplate,
	});
	const previousVersion = previousVersionQuery.data;
	const hasPreviousVersion =
		previousVersionQuery.isSuccess && previousVersion !== null;
	const previousFilesQuery = useQuery({
		...templateFiles(previousVersion?.job.file_id ?? ""),
		enabled: permissions.canUpdateTemplate && hasPreviousVersion,
	});
	const previousFiles = previousFilesQuery.data;
	const error =
		currentFilesQuery.error ??
		previousVersionQuery.error ??
		previousFilesQuery.error;
	const shouldDisplayFiles =
		currentFiles && (!hasPreviousVersion || previousFiles);

	return (
		<RequirePermission isFeatureVisible={permissions.canUpdateTemplate}>
			<title>{getTemplatePageTitle("Source code", template)}</title>

			{Boolean(error) && <ErrorAlert error={error} />}

			{justCreated && (
				<Alert severity="info" dismissible className="mb-6">
					<AlertTitle className="font-semibold">
						Awesome, you just created a new template!
					</AlertTitle>
					<AlertDescription>
						To customize it further you can edit the Terraform or Coder template
						directly. You can use our template agent skill to help you.
					</AlertDescription>
					<div className="flex items-center gap-2 mt-4">
						<Button asChild size="sm" variant="default">
							<a
								href="https://registry.coder.com/skills/coder-templates"
								target="_blank"
								rel="noopener noreferrer"
								className="flex items-center"
							>
								View agent skill
								<ExternalLinkIcon className="size-icon-sm ml-1" />
							</a>
						</Button>
						<Button asChild size="sm" variant="outline">
							<a
								href={docs("/templates/creating-templates")}
								target="_blank"
								rel="noopener noreferrer"
								className="flex items-center"
							>
								View docs
								<ExternalLinkIcon className="size-icon-sm ml-1" />
							</a>
						</Button>
					</div>
				</Alert>
			)}

			{shouldDisplayFiles ? (
				<TemplateFiles
					currentFiles={currentFiles}
					baseFiles={previousFiles}
					getEditLink={(filename) =>
						`${getLink(linkToTemplate(template.organization_name, template.name))}/versions/${activeVersion.name}/edit?path=${filename}`
					}
				/>
			) : !error ? (
				<Loader />
			) : null}
		</RequirePermission>
	);
};

export default TemplateFilesPage;
