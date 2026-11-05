import { useFormik } from "formik";
import { useId, useState } from "react";
import { useMutation, useQueryClient } from "react-query";
import type { Foundation, Template } from "#/api/typesGenerated";
import { Alert, AlertDescription, AlertTitle } from "#/components/Alert/Alert";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Avatar } from "#/components/Avatar/Avatar";
import { Badge } from "#/components/Badge/Badge";
import { Label } from "#/components/Label/Label";
import { Loader } from "#/components/Loader/Loader";
import {
	SettingsHeader,
	SettingsHeaderDescription,
	SettingsHeaderTitle,
} from "#/components/SettingsHeader/SettingsHeader";
import { toast } from "#/components/Toaster/toast";
import { BuildActionButton } from "#/modules/foundations/BuildActionButton";
import { FoundationSelect } from "#/modules/foundations/FoundationSelect";
import { FoundationStatusBadge } from "#/modules/foundations/FoundationStatusBadge";
import { TitleLink } from "#/modules/foundations/TitleLink";
import { linkToFoundation } from "#/modules/navigation";
import { DetachFoundationDialog } from "./DetachFoundationDialog";
import { SwitchFoundationDialog } from "./SwitchFoundationDialog";
import { TemplateFoundationErrorAlert } from "./TemplateFoundationErrorAlert";
import {
	attachSettingsTemplateFoundation,
	detachSettingsTemplateFoundation,
} from "./templateFoundationMutations";
import {
	WorkspaceProvisionerAlert,
	type WorkspaceProvisioners,
} from "./WorkspaceProvisionerAlert";

type TemplateFoundationPageViewProps = {
	template: Template;
	/** The organization segment of the settings URL. */
	organizationName: string;
	/**
	 * The foundations in the template's organization that the user can read.
	 * Undefined until they load.
	 */
	foundations: readonly Foundation[] | undefined;
	foundationsError: unknown;
	/**
	 * Whether the user may use each foundation, keyed by foundation ID.
	 * Undefined until the checks load.
	 */
	canUseByFoundationId: Readonly<Record<string, boolean>> | undefined;
	canUseError: unknown;
	canUpdateTemplate: boolean;
	workspaceProvisioners: WorkspaceProvisioners;
};

/**
 * Shows the template's foundation and lets users who may change it attach,
 * switch, or detach it.
 */
export const TemplateFoundationPageView: React.FC<
	TemplateFoundationPageViewProps
> = ({
	template,
	organizationName,
	foundations,
	foundationsError,
	canUseByFoundationId,
	canUseError,
	canUpdateTemplate,
	workspaceProvisioners,
}) => {
	const errorWithFoundations = foundationsError ?? canUseError;

	return (
		<div className="flex flex-col gap-10">
			<SettingsHeader>
				<SettingsHeaderTitle>Foundation</SettingsHeaderTitle>
				<SettingsHeaderDescription>
					Workspaces of a template attached to a foundation read its outputs
					through the coder_foundation data source, and its infrastructure can
					cover them.
				</SettingsHeaderDescription>
			</SettingsHeader>

			{!canUpdateTemplate && (
				<Alert severity="info">
					You need permission to update this template to change its foundation.
				</Alert>
			)}

			{foundations ? (
				<>
					{Boolean(errorWithFoundations) && (
						<ErrorAlert error={errorWithFoundations} />
					)}
					<FoundationSettings
						template={template}
						organizationName={organizationName}
						foundations={foundations}
						canUseByFoundationId={canUseByFoundationId}
						canUseError={canUseError}
						canUpdateTemplate={canUpdateTemplate}
						workspaceProvisioners={workspaceProvisioners}
					/>
				</>
			) : foundationsError ? (
				<ErrorAlert error={foundationsError} />
			) : (
				<Loader />
			)}
		</div>
	);
};

type FoundationSettingsProps = Omit<
	TemplateFoundationPageViewProps,
	"foundations" | "foundationsError"
> & {
	foundations: readonly Foundation[];
};

/**
 * Returns why the user can't attach, switch, or detach the template's
 * foundation, if they can't.
 */
const getChangeBlockedReason = (
	{
		template,
		canUpdateTemplate,
		canUseByFoundationId,
		canUseError,
	}: Pick<
		FoundationSettingsProps,
		"template" | "canUpdateTemplate" | "canUseByFoundationId" | "canUseError"
	>,
	currentName: string,
	action: string,
): string | undefined => {
	if (!canUpdateTemplate) {
		return `You need permission to update this template to ${action}.`;
	}
	if (!template.foundation_id) {
		return undefined;
	}
	if (canUseError) {
		return "Your permission to use the current foundation could not be checked.";
	}
	if (!canUseByFoundationId) {
		return "Checking your permission to use the current foundation.";
	}
	if (!canUseByFoundationId[template.foundation_id]) {
		return `You need permission to use ${currentName} to ${action}.`;
	}
	return undefined;
};

const FoundationSettings: React.FC<FoundationSettingsProps> = (props) => {
	const { template, organizationName, foundations, workspaceProvisioners } =
		props;
	const queryClient = useQueryClient();
	const detachMutation = useMutation(
		detachSettingsTemplateFoundation(queryClient, organizationName),
	);
	const [isDetachDialogOpen, setIsDetachDialogOpen] = useState(false);
	// Kept while the dialog closes, after the detach clears the foundation.
	const [detachName, setDetachName] = useState("");
	const current = foundations.find(
		(foundation) => foundation.id === template.foundation_id,
	);
	const currentName = current
		? current.display_name || current.name
		: "the current foundation";

	return (
		<>
			<section className="flex flex-col gap-4">
				<SettingsHeaderTitle level="h2" hierarchy="secondary">
					Current foundation
				</SettingsHeaderTitle>
				<CurrentFoundation
					template={template}
					foundation={current}
					workspaceProvisioners={workspaceProvisioners}
					detachBlockedReason={getChangeBlockedReason(
						props,
						currentName,
						"detach it",
					)}
					onDetach={() => {
						detachMutation.reset();
						setDetachName(currentName);
						setIsDetachDialogOpen(true);
					}}
				/>
			</section>

			<FoundationPicker
				template={template}
				organizationName={organizationName}
				foundations={foundations}
				canUseByFoundationId={props.canUseByFoundationId}
				workspaceProvisioners={workspaceProvisioners}
				current={current}
				pickerBlockedReason={getChangeBlockedReason(
					props,
					currentName,
					template.foundation_id
						? "switch its foundation"
						: "attach it to a foundation",
				)}
			/>

			<DetachFoundationDialog
				foundationName={detachName}
				open={isDetachDialogOpen}
				onClose={() => setIsDetachDialogOpen(false)}
				isDetaching={detachMutation.isPending}
				error={detachMutation.error}
				onConfirm={() =>
					detachMutation.mutate(template.id, {
						onSuccess: () => {
							setIsDetachDialogOpen(false);
							toast.success(`Detached the template from ${detachName}.`);
						},
					})
				}
			/>
		</>
	);
};

type CurrentFoundationProps = {
	template: Template;
	/** Undefined when there is none or the user cannot read it. */
	foundation: Foundation | undefined;
	workspaceProvisioners: WorkspaceProvisioners;
	detachBlockedReason: string | undefined;
	onDetach: () => void;
};

const CurrentFoundation: React.FC<CurrentFoundationProps> = ({
	template,
	foundation,
	workspaceProvisioners,
	detachBlockedReason,
	onDetach,
}) => {
	const coverage = foundation?.templates.find(
		(item) => item.id === template.id,
	);
	// A template attached since the last Apply may not be listed yet.
	const isPendingApply =
		foundation !== undefined &&
		(coverage === undefined ||
			(coverage.associated && !coverage.in_last_apply));
	const name = foundation?.display_name || foundation?.name;

	return (
		<div className="flex flex-col gap-4">
			<div className="flex flex-wrap items-center justify-between gap-4 rounded-lg border border-solid border-border p-4 text-sm">
				{!template.foundation_id ? (
					<div>
						<p className="m-0 font-medium text-content-primary">None</p>
						<p className="m-0 text-content-secondary">
							New workspaces of this template get no foundation outputs.
						</p>
					</div>
				) : foundation ? (
					<div className="flex flex-wrap items-center gap-3">
						<Avatar variant="icon" src={foundation.icon} fallback={name} />
						<TitleLink
							to={linkToFoundation(template.organization_name, foundation.name)}
						>
							{name}
						</TitleLink>
						<FoundationStatusBadge status={foundation.status} />
						{isPendingApply && (
							<Badge size="sm" variant="warning">
								Pending Apply
							</Badge>
						)}
					</div>
				) : (
					<p className="m-0 text-content-secondary">
						Attached to a foundation you can&apos;t view.
					</p>
				)}
				{template.foundation_id && (
					<BuildActionButton
						variant="outline"
						disabledReason={detachBlockedReason}
						onClick={onDetach}
					>
						Detach&hellip;
					</BuildActionButton>
				)}
			</div>
			{isPendingApply && (
				<Alert severity="info">
					<AlertTitle>Coverage starts after the next Apply</AlertTitle>
					<AlertDescription>
						New workspaces get {name}&apos;s outputs now. Coverage from its
						infrastructure, for example network policies keyed by template,
						starts only after {name}&apos;s next Apply.
					</AlertDescription>
				</Alert>
			)}
			{template.foundation_id && (
				<WorkspaceProvisionerAlert
					template={template}
					{...workspaceProvisioners}
				/>
			)}
		</div>
	);
};

type FoundationPickerProps = Pick<
	FoundationSettingsProps,
	| "template"
	| "organizationName"
	| "foundations"
	| "canUseByFoundationId"
	| "workspaceProvisioners"
> & {
	current: Foundation | undefined;
	/** Why the user can't attach or switch, if they can't. */
	pickerBlockedReason: string | undefined;
};

type FoundationPickerValues = {
	foundation_id: string | undefined;
};

const FoundationPicker: React.FC<FoundationPickerProps> = ({
	template,
	organizationName,
	current,
	foundations,
	canUseByFoundationId,
	workspaceProvisioners,
	pickerBlockedReason,
}) => {
	const queryClient = useQueryClient();
	const selectId = useId();
	const helpId = useId();
	const attachMutation = useMutation(
		attachSettingsTemplateFoundation(queryClient, organizationName),
	);
	// The dialog keeps the foundations it compares while it closes and after
	// the switch makes the target the current foundation.
	const [switchFoundations, setSwitchFoundations] = useState<{
		current: Foundation | undefined;
		target: Foundation;
	}>();
	const [isSwitchDialogOpen, setIsSwitchDialogOpen] = useState(false);
	const isAttached = template.foundation_id !== undefined;
	const options = foundations.filter(
		(foundation) => foundation.id !== template.foundation_id,
	);

	const form = useFormik<FoundationPickerValues>({
		initialValues: { foundation_id: undefined },
		onSubmit: ({ foundation_id }) => {
			const selected = options.find(
				(foundation) => foundation.id === foundation_id,
			);
			if (!selected || getSubmitBlockedReason() || attachMutation.isPending) {
				return;
			}
			attachMutation.reset();
			if (isAttached) {
				setSwitchFoundations({ current, target: selected });
				setIsSwitchDialogOpen(true);
				return;
			}
			attachMutation.mutate(
				{ templateId: template.id, foundationId: selected.id },
				{
					onSuccess: () => {
						form.resetForm();
						toast.success(
							`Attached the template to ${selected.display_name || selected.name}.`,
						);
					},
				},
			);
		},
	});
	// An attach or switch makes the selection the current foundation, which
	// leaves the options before the form resets.
	const isSelectionListed = options.some(
		(foundation) => foundation.id === form.values.foundation_id,
	);
	const getSubmitBlockedReason = (): string | undefined => {
		if (pickerBlockedReason) {
			return pickerBlockedReason;
		}
		if (isSelectionListed) {
			return undefined;
		}
		return isAttached
			? "Select a foundation to switch to."
			: "Select a foundation to attach.";
	};

	const getHelp = (): string => {
		if (pickerBlockedReason) {
			return pickerBlockedReason;
		}
		if (options.length === 0) {
			return isAttached
				? "There are no other foundations in this organization to switch to."
				: "There are no foundations in this organization yet.";
		}
		if (isAttached) {
			return "Compare the outputs of both foundations before you confirm the switch.";
		}
		return "Attaching runs no Terraform. New workspaces get the foundation's outputs, and its next Apply covers this template.";
	};

	return (
		<section className="flex flex-col gap-4">
			<SettingsHeaderTitle level="h2" hierarchy="secondary">
				{isAttached ? "Switch foundation" : "Attach a foundation"}
			</SettingsHeaderTitle>
			<form className="flex flex-col gap-2" onSubmit={form.handleSubmit}>
				<Label htmlFor={selectId}>Foundation</Label>
				<div className="flex flex-wrap items-center gap-2">
					<FoundationSelect
						id={selectId}
						className="max-w-md"
						aria-describedby={helpId}
						foundations={options}
						canUseByFoundationId={canUseByFoundationId}
						value={isSelectionListed ? form.values.foundation_id : undefined}
						onValueChange={(foundationId) =>
							form.setFieldValue("foundation_id", foundationId)
						}
						disabled={options.length === 0}
					/>
					<BuildActionButton
						type="submit"
						disabledReason={getSubmitBlockedReason()}
						isLoading={attachMutation.isPending && !isSwitchDialogOpen}
					>
						{isAttached ? <>Switch&hellip;</> : "Attach"}
					</BuildActionButton>
				</div>
				<p id={helpId} className="m-0 text-sm text-content-secondary">
					{getHelp()}
				</p>
			</form>
			{!isAttached && isSelectionListed && (
				<WorkspaceProvisionerAlert
					template={template}
					{...workspaceProvisioners}
				/>
			)}
			{!isAttached && attachMutation.error !== null && (
				<TemplateFoundationErrorAlert error={attachMutation.error} />
			)}

			{switchFoundations && (
				<SwitchFoundationDialog
					template={template}
					current={switchFoundations.current}
					target={switchFoundations.target}
					workspaceProvisioners={workspaceProvisioners}
					open={isSwitchDialogOpen}
					onClose={() => setIsSwitchDialogOpen(false)}
					isSwitching={attachMutation.isPending}
					error={attachMutation.error}
					onConfirm={() =>
						attachMutation.mutate(
							{
								templateId: template.id,
								foundationId: switchFoundations.target.id,
							},
							{
								onSuccess: () => {
									setIsSwitchDialogOpen(false);
									form.resetForm();
									toast.success(
										`Switched the template to ${switchFoundations.target.display_name || switchFoundations.target.name}.`,
									);
								},
							},
						)
					}
				/>
			)}
		</section>
	);
};
