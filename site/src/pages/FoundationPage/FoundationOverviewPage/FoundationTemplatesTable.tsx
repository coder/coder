import type {
	FoundationImpactTemplate,
	FoundationTemplate,
} from "#/api/typesGenerated";
import { Avatar } from "#/components/Avatar/Avatar";
import { AvatarData } from "#/components/Avatar/AvatarData";
import { Badge } from "#/components/Badge/Badge";
import { Skeleton } from "#/components/Skeleton/Skeleton";
import {
	Table,
	TableBody,
	TableCell,
	TableHead,
	TableHeader,
	TableRow,
} from "#/components/Table/Table";
import { TableEmpty } from "#/components/TableEmpty/TableEmpty";
import { TitleLink } from "#/modules/foundations/TitleLink";
import { linkToTemplate, useLinks } from "#/modules/navigation";

type FoundationTemplatesTableProps = {
	organizationName: string;
	templates: readonly FoundationTemplate[];
	/**
	 * Dependent workspace counts from the Apply impact. Undefined while they
	 * load or when they failed to load.
	 */
	impactTemplates: readonly FoundationImpactTemplate[] | undefined;
	impactFailed: boolean;
};

/**
 * Lists the templates attached to a foundation or included in its last Apply,
 * with their coverage and dependent workspace counts.
 */
export const FoundationTemplatesTable: React.FC<
	FoundationTemplatesTableProps
> = ({ organizationName, templates, impactTemplates, impactFailed }) => {
	return (
		<Table aria-label="Templates">
			<TableHeader>
				<TableRow>
					<TableHead className="w-[35%]">Template</TableHead>
					<TableHead>Coverage</TableHead>
					<TableHead>Running</TableHead>
					<TableHead>Stopped</TableHead>
					<TableHead>Other</TableHead>
				</TableRow>
			</TableHeader>
			<TableBody>
				{templates.length === 0 ? (
					<TableEmpty
						isCompact
						message="No templates"
						description="Templates attached to this foundation read its outputs through the coder_foundation data source."
					/>
				) : (
					templates.map((template) => (
						<TemplateRow
							key={template.id}
							organizationName={organizationName}
							template={template}
							impactTemplates={impactTemplates}
							impactFailed={impactFailed}
						/>
					))
				)}
			</TableBody>
		</Table>
	);
};

type TemplateRowProps = Pick<
	FoundationTemplatesTableProps,
	"organizationName" | "impactTemplates" | "impactFailed"
> & {
	template: FoundationTemplate;
};

const TemplateRow: React.FC<TemplateRowProps> = ({
	organizationName,
	template,
	impactTemplates,
	impactFailed,
}) => {
	const getLink = useLinks();
	const title = template.display_name || template.name;
	const counts = impactTemplates?.find(
		(row) => row.template_id === template.id,
	);

	return (
		<TableRow>
			<TableCell>
				<AvatarData
					title={
						<TitleLink
							to={getLink(linkToTemplate(organizationName, template.name))}
						>
							{title}
						</TitleLink>
					}
					avatar={
						<Avatar variant="icon" src={template.icon} fallback={title} />
					}
				/>
			</TableCell>
			<TableCell>
				<CoverageBadge template={template} />
			</TableCell>
			{(["running", "stopped", "other"] as const).map((column) => (
				<TableCell key={column}>
					<WorkspaceCount
						count={impactTemplates ? (counts?.[column] ?? 0) : undefined}
						failed={impactFailed}
					/>
				</TableCell>
			))}
		</TableRow>
	);
};

type WorkspaceCountProps = {
	/** Undefined until the counts load. */
	count: number | undefined;
	failed: boolean;
};

const WorkspaceCount: React.FC<WorkspaceCountProps> = ({ count, failed }) => {
	if (count !== undefined) {
		return count.toLocaleString("en-US");
	}
	if (failed) {
		return "Unknown";
	}
	return <Skeleton variant="text" className="w-6" />;
};

type CoverageBadgeProps = {
	template: FoundationTemplate;
};

const CoverageBadge: React.FC<CoverageBadgeProps> = ({ template }) => {
	if (template.associated && template.in_last_apply) {
		return (
			<Badge size="sm" variant="green">
				Attached and in last Apply
			</Badge>
		);
	}
	if (template.associated) {
		return (
			<div className="flex flex-col items-start gap-1">
				<Badge size="sm" variant="warning">
					Attached, pending Apply
				</Badge>
				<span>Coverage starts after the next Apply.</span>
			</div>
		);
	}
	return (
		<div className="flex flex-col items-start gap-1">
			<Badge size="sm">Detached since last Apply</Badge>
			<span>The next Apply removes its coverage.</span>
		</div>
	);
};
