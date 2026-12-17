import { Link as RouterLink } from "react-router";
import type {
	Foundation,
	FoundationBuild,
	FoundationTemplate,
	FoundationVersion,
} from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Badge } from "#/components/Badge/Badge";
import { Link } from "#/components/Link/Link";
import { Skeleton } from "#/components/Skeleton/Skeleton";
import { Stats, StatsItem } from "#/components/Stats/Stats";
import {
	Table,
	TableBody,
	TableCell,
	TableHead,
	TableHeader,
	TableRow,
} from "#/components/Table/Table";
import { TableEmpty } from "#/components/TableEmpty/TableEmpty";
import { FoundationOutputsTable } from "#/modules/foundations/FoundationOutputsTable";
import { foundationBuildName } from "#/modules/foundations/foundationBuildName";
import { foundationBuildFinishedAt } from "#/modules/foundations/foundationBuildStatus";
import {
	foundationVersionLabel,
	latestFoundationVersionId,
} from "#/modules/foundations/foundationVersions";
import type { QueryRead } from "#/modules/foundations/queryRead";
import { linkToTemplate, useLinks } from "#/modules/navigation";
import { timeFrom } from "#/utils/time";
import { FoundationOverviewBanners } from "./FoundationOverviewBanners";
import {
	type OverviewBanner,
	outputsState,
	type UnappliedVersionPlanState,
} from "./overview";

type FoundationOverviewPageViewProps = {
	foundation: Foundation;
	organizationName: string;
	banners: readonly OverviewBanner[];
	appliedBuild: QueryRead<FoundationBuild>;
	latestVersion: QueryRead<FoundationVersion>;
	inProgressBuild: QueryRead<FoundationBuild>;
	/** The first page of the foundation's builds, newest first. */
	builds: QueryRead<FoundationBuild[]>;
	planState: UnappliedVersionPlanState;
	/** The single read of the unapplied version's plan, for its error. */
	planError: unknown;
	now: Date;
};

/** The Overview of a foundation: banners, summary, outputs and templates. */
export const FoundationOverviewPageView: React.FC<
	FoundationOverviewPageViewProps
> = ({
	foundation,
	organizationName,
	banners,
	appliedBuild,
	latestVersion,
	inProgressBuild,
	builds,
	planState,
	planError,
	now,
}) => {
	const readError =
		appliedBuild.error ??
		latestVersion.error ??
		inProgressBuild.error ??
		builds.error ??
		planError;
	const tags = Object.entries(foundation.provisioner_tags);

	return (
		<div className="flex flex-col gap-10">
			{(Boolean(readError) || banners.length > 0) && (
				<div className="flex flex-col gap-4">
					{Boolean(readError) && <ErrorAlert error={readError} />}
					<FoundationOverviewBanners
						banners={banners}
						latestVersion={latestVersion}
						inProgressBuild={inProgressBuild}
						planState={planState}
						now={now}
					/>
				</div>
			)}

			<Stats>
				<StatsItem
					label="Applied version"
					value={
						<AppliedVersion
							foundation={foundation}
							appliedBuild={appliedBuild}
							now={now}
						/>
					}
				/>
				<StatsItem
					label="Latest version"
					value={
						<LatestVersion
							foundation={foundation}
							latestVersion={latestVersion}
							now={now}
						/>
					}
				/>
				<StatsItem
					label="Provisioner tags"
					value={
						tags.length > 0 ? (
							<span className="flex flex-wrap gap-2 font-mono">
								{tags.map(([key, value]) => (
									<span key={key}>
										{key}={value}
									</span>
								))}
							</span>
						) : (
							"None"
						)
					}
				/>
				<StatsItem
					label="Destroy protection"
					value={foundation.prevent_destroy_with_workspaces ? "On" : "Off"}
				/>
			</Stats>

			<section className="flex flex-col gap-4">
				<SectionHeading
					title="Outputs"
					description={
						foundation.applied_build_id ? (
							<PublishedBy appliedBuild={appliedBuild} />
						) : undefined
					}
				/>
				<OverviewOutputs foundation={foundation} builds={builds} />
			</section>

			<section className="flex flex-col gap-4">
				<SectionHeading
					title="Templates"
					description="Workspaces whose latest build uses this foundation's outputs."
				/>
				<Table aria-label="Templates">
					<TableHeader>
						<TableRow>
							<TableHead className="w-2/5">Template</TableHead>
							<TableHead className="w-1/4">Status</TableHead>
							<TableHead className="w-1/5">Running</TableHead>
							<TableHead>Stopped</TableHead>
						</TableRow>
					</TableHeader>
					<TableBody>
						{foundation.templates && foundation.templates.length > 0 ? (
							foundation.templates.map((template) => (
								<TemplateRow
									key={template.id}
									template={template}
									organizationName={organizationName}
								/>
							))
						) : (
							<TableEmpty message="No template is attached." isCompact />
						)}
					</TableBody>
				</Table>
			</section>
		</div>
	);
};

type SectionHeadingProps = {
	title: string;
	description: React.ReactNode;
};

const SectionHeading: React.FC<SectionHeadingProps> = ({
	title,
	description,
}) => {
	return (
		<div className="flex flex-col gap-1">
			<h2 className="m-0 text-base font-semibold text-content-primary">
				{title}
			</h2>
			{description && (
				<p className="m-0 text-sm text-content-secondary">{description}</p>
			)}
		</div>
	);
};

type AppliedVersionProps = {
	foundation: Foundation;
	appliedBuild: QueryRead<FoundationBuild>;
	now: Date;
};

const AppliedVersion: React.FC<AppliedVersionProps> = ({
	foundation,
	appliedBuild,
	now,
}) => {
	if (!foundation.applied_build_id) {
		return "None";
	}
	if (appliedBuild.data) {
		const build = appliedBuild.data;
		return (
			<>
				{foundationVersionLabel({ name: build.foundation_version_name })}
				<span className="ml-1 text-content-secondary">
					({foundationBuildName(build)},{" "}
					{timeFrom(foundationBuildFinishedAt(build), now)})
				</span>
			</>
		);
	}
	if (appliedBuild.error) {
		return "Unknown";
	}
	return <Skeleton variant="text" width={160} />;
};

type LatestVersionProps = {
	foundation: Foundation;
	latestVersion: QueryRead<FoundationVersion>;
	now: Date;
};

const LatestVersion: React.FC<LatestVersionProps> = ({
	foundation,
	latestVersion,
	now,
}) => {
	if (latestFoundationVersionId(foundation) === undefined) {
		return "None";
	}
	if (latestVersion.data) {
		return (
			<>
				{foundationVersionLabel(latestVersion.data)}
				<span className="ml-1 text-content-secondary">
					({timeFrom(latestVersion.data.created_at, now)})
				</span>
			</>
		);
	}
	if (latestVersion.error) {
		return "Unknown";
	}
	return <Skeleton variant="text" width={160} />;
};

type PublishedByProps = {
	appliedBuild: QueryRead<FoundationBuild>;
};

const PublishedBy: React.FC<PublishedByProps> = ({ appliedBuild }) => {
	if (appliedBuild.data) {
		return `Published by ${foundationBuildName(appliedBuild.data)}. Workspaces receive them on their next start.`;
	}
	return "Workspaces receive them on their next start.";
};

type OverviewOutputsProps = {
	foundation: Foundation;
	builds: QueryRead<FoundationBuild[]>;
};

const OverviewOutputs: React.FC<OverviewOutputsProps> = ({
	foundation,
	builds,
}) => {
	if (!foundation.applied_build_id && !builds.data && !builds.error) {
		return <FoundationOutputsTable outputs={undefined} emptyMessage="" />;
	}

	const state = outputsState(foundation, builds.data ?? []);
	switch (state.type) {
		case "withdrawn":
			return (
				<FoundationOutputsTable
					outputs={[]}
					emptyMessage={`Outputs are withdrawn since ${foundationBuildName(state.destroy)} was created.`}
				/>
			);
		case "noApply":
			return (
				<FoundationOutputsTable
					outputs={[]}
					emptyMessage="No apply is in effect."
				/>
			);
		case "published":
			return (
				<FoundationOutputsTable
					outputs={foundation.outputs ?? []}
					emptyMessage="This foundation publishes no outputs."
				/>
			);
	}
};

type TemplateRowProps = {
	template: FoundationTemplate;
	organizationName: string;
};

const TemplateRow: React.FC<TemplateRowProps> = ({
	template,
	organizationName,
}) => {
	const getLink = useLinks();

	return (
		<TableRow>
			<TableCell>
				<Link
					asChild
					showExternalIcon={false}
					className="pl-0 text-content-primary visited:text-content-primary"
				>
					<RouterLink
						to={getLink(linkToTemplate(organizationName, template.name))}
					>
						{template.name}
					</RouterLink>
				</Link>
			</TableCell>
			<TableCell>
				{template.attached ? (
					<Badge variant="green">Attached</Badge>
				) : (
					<Badge>Not attached</Badge>
				)}
			</TableCell>
			<TableCell className="text-content-primary">
				{template.running_workspaces}
			</TableCell>
			<TableCell className="text-content-primary">
				{template.stopped_workspaces}
			</TableCell>
		</TableRow>
	);
};
