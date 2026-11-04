import type { FoundationImpactAction } from "#/api/api";
import type {
	FoundationImpactTemplate,
	FoundationOutputReference,
} from "#/api/typesGenerated";
import { Alert, AlertDescription, AlertTitle } from "#/components/Alert/Alert";
import { Badge } from "#/components/Badge/Badge";
import {
	Table,
	TableBody,
	TableCell,
	TableHead,
	TableHeader,
	TableRow,
} from "#/components/Table/Table";
import { TableEmpty } from "#/components/TableEmpty/TableEmpty";
import { pluralize } from "#/utils/text";

const getTemplateName = (name: string | undefined): string =>
	name || "Unknown template";

const countWorkspaces = (template: FoundationImpactTemplate): number =>
	template.running + template.stopped + template.other;

/** Counts the workspaces whose state was built with the foundation. */
export const countDependentWorkspaces = (
	templates: readonly FoundationImpactTemplate[],
): number =>
	templates.reduce((total, template) => total + countWorkspaces(template), 0);

type ImpactSectionProps = {
	title: string;
	children: React.ReactNode;
};

/** Titles one part of an impact assessment inside a dialog. */
export const ImpactSection: React.FC<ImpactSectionProps> = ({
	title,
	children,
}) => {
	return (
		<section className="flex flex-col gap-2">
			<h3 className="m-0 text-sm font-semibold">{title}</h3>
			{children}
		</section>
	);
};

type DependentWorkspacesTableProps = {
	action: FoundationImpactAction;
	templates: readonly FoundationImpactTemplate[];
};

/** Counts the foundation's dependent workspaces per template. */
export const DependentWorkspacesTable: React.FC<
	DependentWorkspacesTableProps
> = ({ action, templates }) => {
	return (
		<Table aria-label="Dependent workspaces">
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
						message="No dependent workspaces"
						description="No workspace was built with this foundation's outputs."
					/>
				) : (
					templates.map((template) => (
						<TableRow key={template.template_id}>
							<TableCell className="font-medium">
								{getTemplateName(template.template_name)}
							</TableCell>
							<TableCell>
								<ImpactCoverageBadge action={action} template={template} />
							</TableCell>
							<TableCell>{template.running.toLocaleString("en-US")}</TableCell>
							<TableCell>{template.stopped.toLocaleString("en-US")}</TableCell>
							<TableCell>{template.other.toLocaleString("en-US")}</TableCell>
						</TableRow>
					))
				)}
			</TableBody>
		</Table>
	);
};

type ImpactCoverageBadgeProps = {
	action: FoundationImpactAction;
	template: FoundationImpactTemplate;
};

const ImpactCoverageBadge: React.FC<ImpactCoverageBadgeProps> = ({
	action,
	template,
}) => {
	if (template.associated) {
		return (
			<Badge size="sm" variant="green">
				Attached
			</Badge>
		);
	}
	// Only an Apply drops detached templates from coverage; a Destroy removes
	// coverage for every template.
	if (action === "apply" && template.in_last_apply) {
		return (
			<Badge size="sm" variant="warning">
				Loses coverage
			</Badge>
		);
	}
	return <Badge size="sm">Detached</Badge>;
};

type CoverageChangeAlertsProps = {
	templates: readonly FoundationImpactTemplate[];
};

/**
 * Warns about the templates an Apply drops from the foundation's coverage, and
 * notes detached templates whose workspaces still depend on it.
 */
export const CoverageChangeAlerts: React.FC<CoverageChangeAlertsProps> = ({
	templates,
}) => {
	const losingCoverage = templates.filter(
		(template) => template.in_last_apply && !template.associated,
	);
	const retained = templates.filter(
		(template) =>
			!template.associated &&
			!template.in_last_apply &&
			countWorkspaces(template) > 0,
	);

	return (
		<>
			{losingCoverage.length > 0 && (
				<Alert severity="warning" prominent>
					<AlertTitle>
						{pluralize(
							losingCoverage.length,
							"template loses",
							"templates lose",
						)}{" "}
						coverage
					</AlertTitle>
					<AlertDescription>
						<p className="m-0">
							These templates were detached since the last Apply. Once this
							Apply completes, their workspaces lose this foundation's coverage,
							such as its network policies.
						</p>
						<ul className="m-0 mt-2 list-disc pl-5">
							{losingCoverage.map((template) => (
								<li key={template.template_id}>
									<strong>{getTemplateName(template.template_name)}</strong>:{" "}
									{pluralize(
										template.running,
										"running workspace",
										"running workspaces",
									)}
								</li>
							))}
						</ul>
					</AlertDescription>
				</Alert>
			)}
			{retained.length > 0 && (
				<Alert severity="info">
					<AlertTitle>
						Detached templates still have dependent workspaces
					</AlertTitle>
					<AlertDescription>
						{retained
							.map((template) => getTemplateName(template.template_name))
							.join(", ")}{" "}
						{retained.length === 1 ? "is" : "are"} no longer attached, but some
						of {retained.length === 1 ? "its" : "their"} workspaces were built
						with this foundation and use its infrastructure until they are
						rebuilt.
					</AlertDescription>
				</Alert>
			)}
		</>
	);
};

type OutputReferencesProps = {
	references: readonly FoundationOutputReference[];
	templateNames: ReadonlyMap<string, string>;
};

/**
 * Lists the templates whose versions in use read outputs the Apply changes,
 * and warns about templates whose references could not be resolved.
 */
export const OutputReferences: React.FC<OutputReferencesProps> = ({
	references,
	templateNames,
}) => {
	const unresolved = groupReferencesByTemplate(
		references.filter((reference) => !reference.resolved),
	);
	const resolved = groupReferencesByTemplate(
		references.filter((reference) => reference.resolved),
	);
	const templateName = (templateId: string) =>
		getTemplateName(templateNames.get(templateId));

	return (
		<>
			{unresolved.length > 0 && (
				<Alert severity="warning" prominent>
					<AlertTitle>
						Coder could not tell which outputs{" "}
						{pluralize(unresolved.length, "template reads", "templates read")}
					</AlertTitle>
					<AlertDescription>
						<p className="m-0">
							Their versions in use may read changed outputs, for example
							through modules or dynamic indexing. Check them before you apply.
						</p>
						<ul className="m-0 mt-2 list-disc pl-5">
							{unresolved.map((group) => (
								<li key={group.templateId}>
									{templateName(group.templateId)}
									{group.versionCount > 1 &&
										` (${group.versionCount.toLocaleString("en-US")} versions)`}
								</li>
							))}
						</ul>
					</AlertDescription>
				</Alert>
			)}
			{resolved.length > 0 && (
				<ImpactSection title="Templates that read changed outputs">
					<Table aria-label="Templates that read changed outputs">
						<TableHeader>
							<TableRow>
								<TableHead className="w-[35%]">Template</TableHead>
								<TableHead>Changed outputs its versions in use read</TableHead>
							</TableRow>
						</TableHeader>
						<TableBody>
							{resolved.map((group) => (
								<TableRow key={group.templateId}>
									<TableCell className="font-medium">
										{templateName(group.templateId)}
									</TableCell>
									<TableCell className="font-mono">
										{group.outputNames.join(", ")}
									</TableCell>
								</TableRow>
							))}
						</TableBody>
					</Table>
				</ImpactSection>
			)}
		</>
	);
};

type TemplateReferences = {
	templateId: string;
	versionCount: number;
	/** Sorted and without duplicates. */
	outputNames: string[];
};

/**
 * Merges the references of each template's versions in use, which would
 * otherwise show as rows with the same template name.
 */
const groupReferencesByTemplate = (
	references: readonly FoundationOutputReference[],
): TemplateReferences[] =>
	[...Map.groupBy(references, (reference) => reference.template_id)].map(
		([templateId, templateReferences]) => ({
			templateId,
			versionCount: templateReferences.length,
			outputNames: [
				...new Set(
					templateReferences.flatMap((reference) => reference.output_names),
				),
			].sort(),
		}),
	);
