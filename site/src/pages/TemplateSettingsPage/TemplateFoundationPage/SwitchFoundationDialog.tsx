import { useQuery } from "react-query";
import { Link as RouterLink } from "react-router";
import { templateFoundationSwitchImpact } from "#/api/queries/foundations";
import { templateVersions } from "#/api/queries/templates";
import type { Foundation, Template } from "#/api/typesGenerated";
import { Alert, AlertDescription, AlertTitle } from "#/components/Alert/Alert";
import {
	Dialog,
	DialogActions,
	DialogContent,
	DialogDescription,
	DialogFooter,
	DialogHeader,
	DialogTitle,
} from "#/components/Dialog/Dialog";
import { Link } from "#/components/Link/Link";
import {
	Table,
	TableBody,
	TableCell,
	TableHead,
	TableHeader,
	TableRow,
} from "#/components/Table/Table";
import { ImpactSection } from "#/modules/foundations/FoundationImpactDetails";
import {
	diffFoundationOutputs,
	isOutputsDiffEmpty,
	type OutputChangeCell,
	outputChangeRows,
} from "#/modules/foundations/outputs";
import { useOpenerFocusReturn } from "#/modules/foundations/useOpenerFocusReturn";
import { linkToTemplate, useLinks } from "#/modules/navigation";
import { SwitchReferenceScan } from "./SwitchReferenceScan";
import { TemplateFoundationErrorAlert } from "./TemplateFoundationErrorAlert";
import {
	WorkspaceProvisionerAlert,
	type WorkspaceProvisioners,
} from "./WorkspaceProvisionerAlert";

type SwitchFoundationDialogProps = {
	template: Template;
	/** Undefined when the user cannot read the current foundation. */
	current: Foundation | undefined;
	target: Foundation;
	workspaceProvisioners: WorkspaceProvisioners;
	open: boolean;
	onClose: () => void;
	onConfirm: () => void;
	isSwitching: boolean;
	/** Why the last switch failed, if it did. */
	error: unknown;
};

/**
 * Confirms switching a template to another foundation after comparing the
 * outputs each foundation publishes now, scanning the template's versions in
 * use for outputs the target lacks or changes, and explaining what keeps the
 * old foundation's outputs or infrastructure.
 */
export const SwitchFoundationDialog: React.FC<SwitchFoundationDialogProps> = ({
	template,
	current,
	target,
	workspaceProvisioners,
	open,
	onClose,
	onConfirm,
	isSwitching,
	error,
}) => {
	const focusReturn = useOpenerFocusReturn();
	const getLink = useLinks();
	const currentName = current
		? current.display_name || current.name
		: undefined;
	const targetName = target.display_name || target.name;
	const templateLink = getLink(
		linkToTemplate(template.organization_name, template.name),
	);
	// Disabled once closed, since the server rejects the assessment after the
	// switch makes the target the current foundation.
	const impactQuery = useQuery({
		...templateFoundationSwitchImpact(template.id, target.id),
		enabled: open,
	});
	const versionsQuery = useQuery({
		...templateVersions(template.id),
		enabled: open && Boolean(impactQuery.data?.references.length),
	});
	const versionNames = versionsQuery.data
		? new Map(versionsQuery.data.map((version) => [version.id, version.name]))
		: undefined;

	return (
		<Dialog
			open={open}
			onOpenChange={(nextOpen) => {
				if (!nextOpen) {
					onClose();
				}
			}}
		>
			<DialogContent className="max-w-3xl" {...focusReturn}>
				<DialogHeader>
					<DialogTitle>Switch to {targetName}?</DialogTitle>
					<DialogDescription>
						No Terraform runs when you switch. New workspace builds get{" "}
						{targetName}&apos;s outputs, and {targetName}&apos;s next Apply
						covers this template.
					</DialogDescription>
				</DialogHeader>

				<div className="flex flex-col gap-6 text-sm">
					<ImpactSection title="Output changes">
						{current ? (
							<OutputChanges current={current} target={target} />
						) : (
							<p className="m-0 text-content-secondary">
								You can&apos;t view the current foundation, so its outputs
								can&apos;t be compared with {targetName}&apos;s.
							</p>
						)}
					</ImpactSection>

					<ImpactSection title="Template versions that use incompatible outputs">
						<SwitchReferenceScan
							templateLink={templateLink}
							activeVersionId={template.active_version_id}
							targetName={targetName}
							impact={impactQuery.data}
							impactError={impactQuery.error}
							versionNames={versionNames}
							versionsError={versionsQuery.error}
						/>
					</ImpactSection>

					<ImpactSection title="What changes when">
						<ul className="m-0 flex list-disc flex-col gap-1 pl-5 text-content-secondary">
							<li>
								Running workspaces keep the outputs they started with until they
								restart.
							</li>
							<li>
								{currentName ? `${currentName}'s` : "The current foundation's"}{" "}
								infrastructure, such as network policies keyed by template,
								keeps applying to this template&apos;s workspaces until{" "}
								{currentName ?? "it"} is applied again.
							</li>
							<li>
								Workspaces on older template versions also build with{" "}
								{targetName}&apos;s outputs, which those versions may not
								expect.
							</li>
						</ul>
					</ImpactSection>

					<WorkspaceProvisionerAlert
						template={template}
						{...workspaceProvisioners}
					/>

					{!template.require_active_version && (
						<Alert severity="warning">
							<AlertTitle>Consider requiring the active version</AlertTitle>
							<AlertDescription>
								Requiring workspaces to update to the active version on start
								keeps older template versions from building against {targetName}
								&apos;s outputs. You can turn it on in{" "}
								<Link asChild showExternalIcon={false}>
									<RouterLink to={`${templateLink}/settings`}>
										general settings
									</RouterLink>
								</Link>
								.
							</AlertDescription>
						</Alert>
					)}

					{error !== null && <TemplateFoundationErrorAlert error={error} />}
				</div>

				<DialogFooter>
					<DialogActions
						onCancel={onClose}
						onConfirm={onConfirm}
						confirmText="Switch foundation"
						confirmLoading={isSwitching}
					/>
				</DialogFooter>
			</DialogContent>
		</Dialog>
	);
};

type OutputChangesProps = {
	current: Foundation;
	target: Foundation;
};

const OutputChanges: React.FC<OutputChangesProps> = ({ current, target }) => {
	const diff = diffFoundationOutputs(current.outputs, target.outputs);
	if (isOutputsDiffEmpty(diff)) {
		return (
			<p className="m-0 text-content-secondary">
				Both foundations publish the same outputs with the same public values.
			</p>
		);
	}

	const mayBreakVersions =
		diff.removed.length > 0 ||
		diff.typeChanged.length > 0 ||
		diff.sensitivityChanged.length > 0;

	return (
		<>
			{mayBreakVersions && (
				<p className="m-0 text-content-secondary">
					Template versions that read removed outputs, or outputs whose type or
					sensitivity changed, may fail to build after the switch.
				</p>
			)}
			<Table aria-label="Output changes">
				<TableHeader>
					<TableRow>
						<TableHead className="w-1/5">Output</TableHead>
						<TableHead className="w-1/5">Change</TableHead>
						<TableHead>{current.display_name || current.name}</TableHead>
						<TableHead>{target.display_name || target.name}</TableHead>
					</TableRow>
				</TableHeader>
				<TableBody>
					{outputChangeRows(diff).map((row) => (
						<TableRow key={`${row.name}-${row.change}`}>
							<TableCell className="font-mono text-content-primary">
								{row.name}
							</TableCell>
							<TableCell>{row.change}</TableCell>
							<TableCell>
								<OutputChangeValue cell={row.current} />
							</TableCell>
							<TableCell>
								<OutputChangeValue cell={row.target} />
							</TableCell>
						</TableRow>
					))}
				</TableBody>
			</Table>
			<p className="m-0 text-content-secondary">
				Sensitive values are never shown or compared.
			</p>
		</>
	);
};

type OutputChangeValueProps = {
	cell: OutputChangeCell;
};

/** Sets values in code type so they can't be mistaken for a status. */
const OutputChangeValue: React.FC<OutputChangeValueProps> = ({ cell }) => {
	if ("status" in cell) {
		return <span className="text-content-secondary">{cell.status}</span>;
	}
	return <span className="font-mono break-all">{cell.value}</span>;
};
