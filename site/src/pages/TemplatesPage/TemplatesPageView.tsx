import { ArrowRightIcon, PlusIcon, TriangleAlertIcon } from "lucide-react";
import { Link as RouterLink, useNavigate } from "react-router";
import { hasError, isApiValidationError } from "#/api/errors";
import type {
	AuthorizationResponse,
	Template,
	TemplateExample,
} from "#/api/typesGenerated";
import { Alert, AlertDescription, AlertTitle } from "#/components/Alert/Alert";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Avatar } from "#/components/Avatar/Avatar";
import { AvatarData } from "#/components/Avatar/AvatarData";
import { AvatarDataSkeleton } from "#/components/Avatar/AvatarDataSkeleton";
import { Badge } from "#/components/Badge/Badge";
import { DeprecatedBadge } from "#/components/Badge/PresetBadges";
import { Button } from "#/components/Button/Button";
import type { UseFilterResult } from "#/components/Filter/Filter";
import { InfoTooltip } from "#/components/InfoTooltip/InfoTooltip";
import { Link } from "#/components/Link/Link";
import { Margins } from "#/components/Margins/Margins";
import {
	PageHeader,
	PageHeaderSubtitle,
	PageHeaderTitle,
} from "#/components/PageHeader/PageHeader";
import { Skeleton } from "#/components/Skeleton/Skeleton";
import {
	Table,
	TableBody,
	TableCell,
	TableHead,
	TableHeader,
	TableRow,
} from "#/components/Table/Table";
import {
	TableLoaderSkeleton,
	TableRowSkeleton,
} from "#/components/TableLoader/TableLoader";
import { TooltipMessage, TooltipTitle } from "#/components/Tooltip/Tooltip";
import { useSkipLinkTarget } from "#/modules/dashboard/SkipLinkTarget";
import { linkToTemplate, useLinks } from "#/modules/navigation";
import type { WorkspacePermissions } from "#/modules/permissions/workspaces";
import { createDayString } from "#/utils/createDayString";
import { docs } from "#/utils/docs";
import {
	formatTemplateActiveDevelopersLabel,
	formatTemplateBuildTime,
} from "#/utils/templates";
import { EmptyTemplates } from "./EmptyTemplates";
import {
	CLASSIC_PARAMETER_FLOW_FILTER,
	TemplatesFilter,
} from "./TemplatesFilter";

const CompatibilityModeAlert: React.FC<{ templates: readonly Template[] }> = ({
	templates,
}) => {
	const singleTemplate = templates.length === 1 ? templates[0] : undefined;

	return (
		<Alert
			severity="warning"
			className="mt-6"
			actions={
				<Button asChild variant="outline" size="sm">
					<RouterLink
						to={
							singleTemplate
								? `/templates/${singleTemplate.organization_name}/${singleTemplate.name}/settings/parameters`
								: `/templates?filter=${encodeURIComponent(CLASSIC_PARAMETER_FLOW_FILTER)}`
						}
					>
						{singleTemplate ? "Update template" : "Review templates"}
					</RouterLink>
				</Button>
			}
		>
			<AlertTitle>
				{singleTemplate
					? "1 template is using parameter compatibility mode"
					: `${templates.length} templates are using parameter compatibility mode`}
			</AlertTitle>
			<AlertDescription>
				Compatibility mode keeps{" "}
				{singleTemplate ? "this template" : "these templates"} on the legacy
				parameter flow, which will be removed in a future release. Switching to
				dynamic parameters takes one click in the template&apos;s parameter
				settings.{" "}
				<Link
					href={docs(
						"/templates/extending-templates/parameters/compatibility-mode#upgrade-from-parameter-compatibility-mode",
					)}
					target="_blank"
					rel="noreferrer"
				>
					How to upgrade
				</Link>
			</AlertDescription>
		</Alert>
	);
};

const TemplateHelpPopover: React.FC = () => {
	return (
		<InfoTooltip>
			<TooltipTitle>What is a template?</TooltipTitle>
			<TooltipMessage>
				With templates you can create a common configuration for your workspaces
				using Terraform.
				<br />
				<Link
					size="sm"
					href={docs("/templates")}
					target="_blank"
					rel="noreferrer"
				>
					Manage templates
				</Link>
			</TooltipMessage>
		</InfoTooltip>
	);
};

type TemplateActionsProps = {
	template: Template;
	workspacePermissions: Record<string, WorkspacePermissions> | undefined;
	templatePageLink: string;
};

const TemplateActions: React.FC<TemplateActionsProps> = ({
	template,
	workspacePermissions,
	templatePageLink,
}) => {
	if (template.deleted) {
		return null;
	}

	if (template.deprecated) {
		return <DeprecatedBadge />;
	}

	if (
		!workspacePermissions?.[template.organization_id]?.createWorkspaceForUserID
	) {
		return null;
	}

	return (
		<Button
			asChild
			variant="outline"
			size="sm"
			className="transition-none group-hover:border-border-secondary"
			title={`Create a workspace using the ${template.display_name} template`}
			onClick={(e) => {
				e.stopPropagation();
			}}
		>
			<RouterLink to={`${templatePageLink}/workspace`}>
				<ArrowRightIcon />
				Create workspace
			</RouterLink>
		</Button>
	);
};

type TemplateRowProps = {
	canUpdateTemplate: boolean;
	showOrganizations: boolean;
	template: Template;
	workspacePermissions: Record<string, WorkspacePermissions> | undefined;
};

const TemplateRow: React.FC<TemplateRowProps> = ({
	canUpdateTemplate,
	showOrganizations,
	template,
	workspacePermissions,
}) => {
	const getLink = useLinks();
	const templatePageLink = getLink(
		linkToTemplate(template.organization_name, template.name),
	);
	const navigate = useNavigate();

	const organizationLabel =
		template.organization_display_name || template.organization_name;
	const developerCount = formatTemplateActiveDevelopersLabel(
		template.active_user_count,
	);

	return (
		<TableRow
			key={template.id}
			data-testid={`template-${template.id}`}
			hover
			onClick={() => navigate(templatePageLink)}
			className="group"
		>
			<TableHead scope="row">
				<AvatarData
					title={
						<span className="flex items-center gap-2">
							<Link
								asChild
								showExternalIcon={false}
								className="pl-0 font-semibold text-inherit visited:text-inherit"
							>
								<RouterLink
									to={templatePageLink}
									onClick={(e) => e.stopPropagation()}
								>
									{template.display_name || template.name}
								</RouterLink>
							</Link>
							{canUpdateTemplate && template.use_classic_parameter_flow && (
								<Badge variant="warning" size="sm">
									<TriangleAlertIcon aria-hidden="true" />
									Compatibility mode
								</Badge>
							)}
						</span>
					}
					subtitle={template.description}
					avatar={
						<Avatar
							size="lg"
							variant="icon"
							src={template.icon}
							fallback={template.display_name || template.name}
						/>
					}
				/>
			</TableHead>

			<TableCell className="text-content-secondary">
				{showOrganizations ? (
					<AvatarData
						title={organizationLabel}
						subtitle={`Used by ${developerCount}`}
						avatar={
							<Avatar
								variant="icon"
								src={template.organization_icon}
								fallback={organizationLabel}
							/>
						}
					/>
				) : (
					developerCount
				)}
			</TableCell>

			<TableCell className="text-content-secondary">
				{formatTemplateBuildTime(template.build_time_stats.start.P50)}
			</TableCell>

			<TableCell data-pixel="ignore" className="text-content-secondary">
				{createDayString(template.updated_at)}
			</TableCell>

			<TableCell className="whitespace-nowrap">
				<TemplateActions
					template={template}
					workspacePermissions={workspacePermissions}
					templatePageLink={templatePageLink}
				/>
			</TableCell>
		</TableRow>
	);
};

type TemplatesPageViewProps = {
	error?: unknown;
	filter: UseFilterResult;
	showOrganizations: boolean;
	canCreateTemplates: boolean;
	templateBuilderEnabled: boolean;
	examples: TemplateExample[] | undefined;
	templates: Template[] | undefined;
	templateUpdatePermissions: AuthorizationResponse;
	workspacePermissions: Record<string, WorkspacePermissions> | undefined;
};

export const TemplatesPageView: React.FC<TemplatesPageViewProps> = ({
	error,
	filter,
	showOrganizations,
	canCreateTemplates,
	templateBuilderEnabled,
	examples,
	templates,
	templateUpdatePermissions,
	workspacePermissions,
}) => {
	const skipLinkTargetRef = useSkipLinkTarget();
	const isLoading = !templates;
	const isEmpty = !isLoading && templates.length === 0;
	const compatibilityModeTemplates =
		templates?.filter(
			(template) =>
				template.use_classic_parameter_flow &&
				templateUpdatePermissions[template.organization_id],
		) ?? [];
	const showCompatibilityModeAlert =
		compatibilityModeTemplates.length > 0 &&
		filter.values.compatibility_mode !== "true";

	return (
		<Margins className="pb-12">
			{showCompatibilityModeAlert && (
				<CompatibilityModeAlert templates={compatibilityModeTemplates} />
			)}

			<PageHeader
				actions={
					canCreateTemplates && (
						<Button asChild size="lg">
							<RouterLink
								to={
									templateBuilderEnabled
										? "/templates/new/builder"
										: "/starter-templates"
								}
							>
								<PlusIcon />
								New template
							</RouterLink>
						</Button>
					)
				}
			>
				<PageHeaderTitle tooltip={<TemplateHelpPopover />}>
					Templates
				</PageHeaderTitle>
				<PageHeaderSubtitle>
					Select a template to create a workspace.
				</PageHeaderSubtitle>
			</PageHeader>

			<TemplatesFilter filter={filter} error={error} />
			{/* Validation errors are shown on the filter, other errors are an alert box. */}
			{hasError(error) && !isApiValidationError(error) && (
				<ErrorAlert error={error} />
			)}

			<Table
				aria-label="Templates"
				ref={skipLinkTargetRef}
				tabIndex={-1}
				className="focus:outline-hidden"
			>
				<TableHeader>
					<TableRow>
						<TableHead className="w-[35%]">Name</TableHead>
						<TableHead className="w-[15%]">
							{showOrganizations ? "Organization" : "Used by"}
						</TableHead>
						<TableHead className="w-[10%]">Build time</TableHead>
						<TableHead className="w-[15%]">Last updated</TableHead>
						<TableHead className="w-[1%]" />
					</TableRow>
				</TableHeader>
				<TableBody>
					{isLoading ? (
						<TableLoader />
					) : isEmpty ? (
						<EmptyTemplates
							canCreateTemplates={canCreateTemplates}
							templateBuilderEnabled={templateBuilderEnabled}
							examples={examples ?? []}
							isUsingFilter={filter.used}
						/>
					) : (
						templates.map((template) => (
							<TemplateRow
								key={template.id}
								canUpdateTemplate={
									templateUpdatePermissions[template.organization_id] ?? false
								}
								showOrganizations={showOrganizations}
								template={template}
								workspacePermissions={workspacePermissions}
							/>
						))
					)}
				</TableBody>
			</Table>
		</Margins>
	);
};

const TableLoader: React.FC = () => {
	return (
		<TableLoaderSkeleton>
			<TableRowSkeleton>
				<TableCell>
					<AvatarDataSkeleton />
				</TableCell>
				<TableCell>
					<Skeleton variant="text" width="25%" />
				</TableCell>
				<TableCell>
					<Skeleton variant="text" width="25%" />
				</TableCell>
				<TableCell>
					<Skeleton variant="text" width="25%" />
				</TableCell>
				<TableCell>
					<Skeleton variant="text" width="25%" />
				</TableCell>
			</TableRowSkeleton>
		</TableLoaderSkeleton>
	);
};
