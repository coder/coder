import { useId, useRef } from "react";
import { getErrorStatus } from "#/api/errors";
import type { Foundation } from "#/api/typesGenerated";
import { Alert } from "#/components/Alert/Alert";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Avatar } from "#/components/Avatar/Avatar";
import { AvatarData } from "#/components/Avatar/AvatarData";
import { AvatarDataSkeleton } from "#/components/Avatar/AvatarDataSkeleton";
import { Button } from "#/components/Button/Button";
import { ConfirmDialog } from "#/components/Dialog/ConfirmDialog/ConfirmDialog";
import { Label } from "#/components/Label/Label";
import { Loader } from "#/components/Loader/Loader";
import {
	Select,
	SelectContent,
	SelectItem,
	SelectTrigger,
	SelectValue,
} from "#/components/Select/Select";
import {
	SettingsHeader,
	SettingsHeaderDescription,
	SettingsHeaderTitle,
} from "#/components/SettingsHeader/SettingsHeader";
import { Spinner } from "#/components/Spinner/Spinner";
import { FoundationStatusBadge } from "#/modules/foundations/FoundationStatusBadge";
import { SecondaryText } from "#/modules/foundations/SecondaryText";
import type { FoundationPermissions } from "#/modules/permissions/foundations";

/** A change of the template's foundation that drops outputs. */
export type FoundationChange = {
	from: Foundation;
	/** Undefined when the template is detached. */
	to: Foundation | undefined;
	droppedOutputs: readonly string[];
};

type TemplateFoundationPageViewProps = {
	currentFoundationId: string | undefined;
	currentFoundation: Foundation | undefined;
	currentFoundationError: unknown;
	isLoadingCurrentFoundation: boolean;
	chosenFoundationId: string | undefined;
	chosenFoundation: Foundation | undefined;
	chosenFoundationError: unknown;
	isLoadingChosenFoundation: boolean;
	foundations: readonly Foundation[] | undefined;
	foundationPermissions: FoundationPermissions | undefined;
	error: unknown;
	isSaving: boolean;
	isDetaching: boolean;
	pendingChange: FoundationChange | undefined;
	onChooseFoundation: (foundationId: string) => void;
	onSave: () => void;
	onDetach: () => void;
	onConfirmChange: (change: FoundationChange) => void;
	onCancelChange: () => void;
};

/** The foundation a template is attached to, and the controls to change it. */
export const TemplateFoundationPageView: React.FC<
	TemplateFoundationPageViewProps
> = ({
	currentFoundationId,
	currentFoundation,
	currentFoundationError,
	isLoadingCurrentFoundation,
	chosenFoundationId,
	chosenFoundation,
	chosenFoundationError,
	isLoadingChosenFoundation,
	foundations,
	foundationPermissions,
	error,
	isSaving,
	isDetaching,
	pendingChange,
	onChooseFoundation,
	onSave,
	onDetach,
	onConfirmChange,
	onCancelChange,
}) => {
	const selectId = useId();
	const saveRef = useRef<HTMLButtonElement>(null);
	const detachRef = useRef<HTMLButtonElement>(null);
	const selectTriggerRef = useRef<HTMLButtonElement>(null);
	const isChanging = isSaving || isDetaching;
	const unappliedFoundations = new Map<string, Foundation>();
	for (const foundation of [currentFoundation, chosenFoundation]) {
		if (foundation && !foundation.applied_build_id) {
			unappliedFoundations.set(foundation.id, foundation);
		}
	}

	return (
		<div className="flex flex-col gap-8">
			<SettingsHeader>
				<SettingsHeaderTitle>Foundation</SettingsHeaderTitle>
				<SettingsHeaderDescription>
					Attaching, switching and detaching run no Terraform. Workspaces get
					the new outputs at their next start.
				</SettingsHeaderDescription>
			</SettingsHeader>

			{Boolean(error) && <ErrorAlert error={error} />}
			{!error && (!foundations || !foundationPermissions) && <Loader />}
			{foundations && foundationPermissions && (
				<div className="flex flex-col gap-6">
					{Boolean(currentFoundationError) &&
						getErrorStatus(currentFoundationError) !== 404 && (
							<ErrorAlert error={currentFoundationError} />
						)}
					{chosenFoundationId !== currentFoundationId &&
						Boolean(chosenFoundationError) && (
							<ErrorAlert error={chosenFoundationError} />
						)}

					{[...unappliedFoundations.values()].map((foundation) => (
						<Alert key={foundation.id} severity="warning" prominent>
							{foundationTitle(foundation)} has no apply in effect. Workspaces
							of this template start without its outputs until it is applied.
						</Alert>
					))}

					<section className="flex flex-col gap-2">
						<h2 className="m-0 text-sm font-medium text-content-primary">
							Current foundation
						</h2>
						<div className="flex items-center justify-between gap-4 rounded-lg border p-4">
							<CurrentFoundation
								foundationId={currentFoundationId}
								foundation={currentFoundation}
								isLoading={isLoadingCurrentFoundation}
							/>
							{currentFoundationId !== undefined && (
								<Button
									ref={detachRef}
									variant="outline"
									disabled={
										!foundationPermissions.canAttachFoundation ||
										isChanging ||
										isLoadingCurrentFoundation
									}
									onClick={onDetach}
								>
									<Spinner loading={isDetaching} />
									Detach
								</Button>
							)}
						</div>
					</section>

					<div className="flex flex-col gap-2">
						<Label htmlFor={selectId}>Foundation</Label>
						<Select
							value={
								foundations.some(
									(foundation) => foundation.id === chosenFoundationId,
								)
									? chosenFoundationId
									: ""
							}
							onValueChange={onChooseFoundation}
							disabled={
								!foundationPermissions.canAttachFoundation ||
								isChanging ||
								foundations.length === 0
							}
						>
							<SelectTrigger
								ref={selectTriggerRef}
								id={selectId}
								className="max-w-md"
							>
								<SelectValue
									placeholder={
										foundations.length === 0
											? "No foundations"
											: "Select a foundation"
									}
								/>
							</SelectTrigger>
							<SelectContent>
								{foundations.map((foundation) => (
									<SelectItem key={foundation.id} value={foundation.id}>
										{foundationTitle(foundation)}
									</SelectItem>
								))}
							</SelectContent>
						</Select>
					</div>

					<div className="flex flex-col items-start gap-2">
						<Button
							ref={saveRef}
							disabled={
								!foundationPermissions.canAttachFoundation ||
								isChanging ||
								isLoadingCurrentFoundation ||
								isLoadingChosenFoundation ||
								chosenFoundationId === undefined ||
								chosenFoundationId === currentFoundationId
							}
							onClick={onSave}
						>
							<Spinner loading={isSaving} />
							Save
						</Button>
						{!foundationPermissions.canAttachFoundation && (
							<SecondaryText>
								Changing the foundation needs the attach permission.
							</SecondaryText>
						)}
					</div>
				</div>
			)}

			{pendingChange && (
				<ConfirmDialog
					open
					type="delete"
					title={
						pendingChange.to === undefined
							? "Detach the foundation?"
							: "Switch the foundation?"
					}
					confirmText={pendingChange.to === undefined ? "Detach" : "Switch"}
					confirmLoading={isChanging}
					onConfirm={() => onConfirmChange(pendingChange)}
					onClose={onCancelChange}
					onCloseAutoFocus={(event) => {
						event.preventDefault();
						const opener = (
							pendingChange.to === undefined ? detachRef : saveRef
						).current;
						const target =
							opener && !opener.disabled ? opener : selectTriggerRef.current;
						target?.focus();
					}}
					description={
						<>
							{pendingChange.to === undefined ? (
								<p>
									Workspaces of this template stop getting these outputs of{" "}
									<strong>{foundationTitle(pendingChange.from)}</strong> at
									their next start:
								</p>
							) : (
								<p>
									Workspaces of this template get the outputs of{" "}
									<strong>{foundationTitle(pendingChange.to)}</strong> at their
									next start. It does not publish these outputs of{" "}
									<strong>{foundationTitle(pendingChange.from)}</strong> with
									the same name, type and sensitivity:
								</p>
							)}
							<ul className="m-0 mt-2 list-disc pl-5">
								{pendingChange.droppedOutputs.map((name) => (
									<li key={name} className="font-mono">
										{name}
									</li>
								))}
							</ul>
						</>
					}
				/>
			)}
		</div>
	);
};

type CurrentFoundationProps = {
	foundationId: string | undefined;
	foundation: Foundation | undefined;
	isLoading: boolean;
};

const CurrentFoundation: React.FC<CurrentFoundationProps> = ({
	foundationId,
	foundation,
	isLoading,
}) => {
	if (foundationId === undefined) {
		return (
			<SecondaryText>
				This template is not attached to a foundation.
			</SecondaryText>
		);
	}
	if (isLoading) {
		return <AvatarDataSkeleton />;
	}
	if (!foundation) {
		return (
			<div className="flex flex-col gap-1">
				<span className="font-mono text-sm">{foundationId}</span>
				<span className="text-sm text-content-secondary">
					This foundation can't be read. The outputs a change drops are checked
					when it is saved.
				</span>
			</div>
		);
	}

	const title = foundationTitle(foundation);
	return (
		<div className="flex items-center gap-3">
			<AvatarData
				title={title}
				subtitle={foundation.name}
				avatar={
					<Avatar
						size="lg"
						variant="icon"
						src={foundation.icon}
						fallback={title}
					/>
				}
			/>
			<FoundationStatusBadge status={foundation.status} />
		</div>
	);
};

const foundationTitle = (foundation: Foundation) =>
	foundation.display_name || foundation.name;
