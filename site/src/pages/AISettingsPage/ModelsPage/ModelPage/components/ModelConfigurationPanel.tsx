import { cn } from "cn";
import { type FormikContextType, useFormik } from "formik";
import isEqual from "lodash/isEqual";
import { ChevronDownIcon, ChevronRightIcon } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import * as Yup from "yup";
import type { AIModel, ChatModel } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Badge } from "#/components/Badge/Badge";
import { Button } from "#/components/Button/Button";
import {
	Collapsible,
	CollapsibleContent,
	CollapsibleTrigger,
} from "#/components/Collapsible/Collapsible";
import { Spinner } from "#/components/Spinner/Spinner";
import { buildModelConfigFromForm } from "#/modules/aiModels/modelConfigFormLogic";
import { getFormHelpers } from "#/utils/formUtils";
import {
	ConfigurationTuningSections,
	ContextLimitField,
	DisplayNameField,
} from "../../components/CoderAgentsConfigurationFields";
import {
	type ConfigurationEditing,
	type ConfigurationFormValues,
	configurationCreateRequest,
	configurationUpdateRequest,
	configurationValidationSchema,
} from "../configurationRequests";
import {
	DraftConfigurationMenu,
	ModelConfigurationMenu,
} from "./ModelConfigurationMenu";
import { useReportUnsavedChanges } from "./useReportUnsavedChanges";

type ConfigurationPanelProps = {
	/** Unique on the page. Prefixes the field names, so field IDs don't collide. */
	panelKey: string;
	model: AIModel;
	/** Omitted for a configuration that isn't saved yet. */
	configuration?: ChatModel;
	/** A saved configuration's stored values, or a draft's starting values. */
	sourceValues: ConfigurationFormValues;
	/** The provider is deleted or the model is retired. Only Delete stays. */
	modelUnavailable: boolean;
	/** Omitted when the user can't change Coder Agents configurations. */
	editing?: ConfigurationEditing;
	defaultOpen: boolean;
	onDuplicate?: () => void;
	onManagePermissions?: () => void;
	/** Removes a configuration that isn't saved yet. */
	onDiscard?: () => void;
	/** A draft always counts as unsaved. */
	onUnsavedChangesChange: (hasUnsavedChanges: boolean) => void;
};

/**
 * One Coder Agents configuration, edited in place and saved on its own. Menu
 * actions apply at once; edits in the form are kept while they run.
 */
// fallow-ignore-next-line complexity -- the remaining score is its hooks and props; the section toggles must outlive the collapsible content, which unmounts when closed
export const ModelConfigurationPanel: React.FC<ConfigurationPanelProps> = ({
	panelKey,
	model,
	configuration,
	sourceValues,
	modelUnavailable,
	editing,
	defaultOpen,
	onDuplicate,
	onManagePermissions,
	onDiscard,
	onUnsavedChangesChange,
}) => {
	const [open, setOpen] = useState(defaultOpen);
	const [showProviderConfig, setShowProviderConfig] = useState(false);
	const [showAdvanced, setShowAdvanced] = useState(false);
	const [error, setError] = useState<unknown>();
	const panelRef = useRef<HTMLDivElement>(null);
	const triggerRef = useRef<HTMLButtonElement>(null);
	const isDraft = configuration === undefined;
	// A panel that opens on mount, such as a new draft below the existing
	// panels, is often off screen.
	useEffect(() => {
		if (defaultOpen) {
			panelRef.current?.scrollIntoView({ block: "nearest" });
		}
	}, [defaultOpen]);

	const menuAction = useMenuAction(setError);
	const canEditFields =
		!modelUnavailable &&
		Boolean(isDraft ? editing?.canCreate : editing?.canUpdate);
	const { form, values, fieldErrors, pending, canSubmit } =
		useConfigurationForm({
			panelKey,
			model,
			configuration,
			sourceValues,
			editing,
			canEditFields,
			menuPending: menuAction.pending,
			onError: setError,
			onCreated: onDiscard,
			onUnsavedChangesChange,
		});

	const title = configurationTitle(model, configuration, values);
	// A draft often shares its title with the configuration it duplicates.
	const accessibleTitle = isDraft ? `${title} (not saved)` : title;
	const cancelEdits = isDraft
		? onDiscard
		: () => {
				form.resetForm();
				// Cancel unmounts itself, so move focus to the panel header.
				triggerRef.current?.focus();
			};

	return (
		<Collapsible
			open={open}
			ref={panelRef}
			onOpenChange={setOpen}
			className="rounded-lg border"
		>
			<div className="flex items-center gap-2 px-4 py-3">
				<PanelTrigger
					triggerRef={triggerRef}
					open={open}
					title={title}
					isDraft={isDraft}
					dimmed={configuration?.enabled === false}
				/>
				<ConfigurationBadges configuration={configuration} />
				{configuration === undefined ? (
					<DraftConfigurationMenu
						title={accessibleTitle}
						disabled={pending}
						onDiscard={onDiscard}
					/>
				) : (
					editing && (
						<ModelConfigurationMenu
							model={model}
							configuration={configuration}
							title={accessibleTitle}
							modelUnavailable={modelUnavailable}
							editing={editing}
							disabled={pending}
							onRun={menuAction.run}
							onDuplicate={onDuplicate}
							onManagePermissions={onManagePermissions}
						/>
					)
				)}
			</div>
			{error !== undefined && (
				<div className="border-t px-4 py-3">
					<ErrorAlert error={error} />
				</div>
			)}
			<CollapsibleContent>
				<form
					onSubmit={form.handleSubmit}
					spellCheck={false}
					autoComplete="off"
					aria-label={accessibleTitle}
					className="flex flex-col gap-6 border-t p-4"
				>
					<ConfigurationFields
						form={form}
						panelKey={panelKey}
						model={model}
						fieldErrors={fieldErrors}
						disabled={!canEditFields || pending}
						showProviderConfig={showProviderConfig}
						setShowProviderConfig={setShowProviderConfig}
						showAdvanced={showAdvanced}
						setShowAdvanced={setShowAdvanced}
					/>
					{/* A draft keeps Save and Cancel, so it can be saved or removed. */}
					{canEditFields && (isDraft || form.dirty || form.isSubmitting) && (
						<PanelEditActions
							pending={pending}
							canSubmit={canSubmit}
							isSubmitting={form.isSubmitting}
							onCancel={cancelEdits}
						/>
					)}
				</form>
			</CollapsibleContent>
		</Collapsible>
	);
};

type UseConfigurationFormOptions = {
	panelKey: string;
	model: AIModel;
	configuration: ChatModel | undefined;
	sourceValues: ConfigurationFormValues;
	editing: ConfigurationEditing | undefined;
	canEditFields: boolean;
	/** A menu action is running, so the form mustn't be replaced yet. */
	menuPending: boolean;
	onError: (error: unknown) => void;
	/** Called once a draft is saved as a new configuration. */
	onCreated?: () => void;
	/** A draft always counts as unsaved. */
	onUnsavedChangesChange: (hasUnsavedChanges: boolean) => void;
};

/**
 * The panel's form. Another admin's change, or the server's reply to this
 * panel's save, replaces the form only when it has no edits, so unsaved edits
 * aren't lost.
 */
const useConfigurationForm = ({
	panelKey,
	model,
	configuration,
	sourceValues,
	editing,
	canEditFields,
	menuPending,
	onError,
	onCreated,
	onUnsavedChangesChange,
}: UseConfigurationFormOptions) => {
	// The values the form was last reset to.
	const [baselineValues, setBaselineValues] = useState(sourceValues);
	const form = useFormik<Record<string, ConfigurationFormValues>>({
		initialValues: { [panelKey]: baselineValues },
		enableReinitialize: true,
		validationSchema: Yup.object({
			[panelKey]: configurationValidationSchema(configuration),
		}),
		validateOnMount: true,
		validateOnBlur: false,
		onSubmit: async (values, helpers) => {
			if (!editing) {
				return;
			}
			const panelValues = values[panelKey];
			onError(undefined);
			try {
				if (configuration) {
					const request = configurationUpdateRequest(
						model,
						baselineValues,
						panelValues,
					);
					if (request) {
						await editing.onUpdate(configuration.id, request);
						helpers.resetForm({ values });
					}
					return;
				}
				const request = configurationCreateRequest(model, panelValues);
				if (request) {
					await editing.onCreate(request);
					onCreated?.();
				}
			} catch (err) {
				onError(err);
			}
		},
	});
	const pending = menuPending || form.isSubmitting;
	if (!form.dirty && !pending && !isEqual(sourceValues, baselineValues)) {
		setBaselineValues(sourceValues);
	}
	const isDraft = configuration === undefined;
	useReportUnsavedChanges(isDraft || form.dirty, onUnsavedChangesChange);

	const values = form.values[panelKey];
	const fieldErrors = buildModelConfigFromForm(
		model.provider.type,
		values.config,
	).fieldErrors;
	const canSubmit = canSaveConfiguration({
		canEditFields,
		pending,
		isValid: form.isValid && Object.keys(fieldErrors).length === 0,
		hasChanges: isDraft || form.dirty,
	});
	return { form, values, fieldErrors, pending, canSubmit };
};

const canSaveConfiguration = (state: {
	canEditFields: boolean;
	pending: boolean;
	isValid: boolean;
	hasChanges: boolean;
}): boolean =>
	state.canEditFields && !state.pending && state.isValid && state.hasChanges;

/** Tracks whether a menu action is running, and reports its error. */
const useMenuAction = (onError: (error: unknown) => void) => {
	const [pending, setPending] = useState(false);
	const run = async (task: () => Promise<unknown>) => {
		setPending(true);
		onError(undefined);
		try {
			await task();
		} catch (err) {
			onError(err);
		} finally {
			setPending(false);
		}
	};
	return { pending, run };
};

const configurationTitle = (
	model: AIModel,
	configuration: ChatModel | undefined,
	values: ConfigurationFormValues,
): string =>
	configuration?.display_name ||
	values.displayName.trim() ||
	configuration?.model ||
	model.model;

type PanelTriggerProps = {
	triggerRef: React.Ref<HTMLButtonElement>;
	open: boolean;
	title: string;
	isDraft: boolean;
	/** The configuration is disabled, so its title is dimmed. */
	dimmed: boolean;
};

const PanelTrigger: React.FC<PanelTriggerProps> = ({
	triggerRef,
	open,
	title,
	isDraft,
	dimmed,
}) => {
	const Chevron = open ? ChevronDownIcon : ChevronRightIcon;
	return (
		<CollapsibleTrigger
			ref={triggerRef}
			className="flex min-w-0 flex-1 cursor-pointer items-center gap-2 bg-transparent p-0 text-left"
		>
			<Chevron className="size-4 shrink-0 text-content-secondary" />
			<span
				className={cn(
					"truncate text-sm font-medium",
					dimmed && "text-content-secondary",
				)}
			>
				{title}
			</span>
			{isDraft && <span className="sr-only"> (not saved)</span>}
		</CollapsibleTrigger>
	);
};

type ConfigurationBadgesProps = {
	/** Undefined for a configuration that isn't saved yet. */
	configuration: ChatModel | undefined;
};

const ConfigurationBadges: React.FC<ConfigurationBadgesProps> = ({
	configuration,
}) => (
	<>
		{!configuration && (
			<Badge variant="default" className="shrink-0">
				Not saved
			</Badge>
		)}
		{configuration?.is_default && (
			<Badge variant="default" className="shrink-0">
				Default
			</Badge>
		)}
		{configuration?.enabled === false && (
			<Badge variant="default" className="shrink-0">
				Disabled
			</Badge>
		)}
	</>
);

type PanelEditActionsProps = {
	pending: boolean;
	canSubmit: boolean;
	isSubmitting: boolean;
	onCancel?: () => void;
};

const PanelEditActions: React.FC<PanelEditActionsProps> = ({
	pending,
	canSubmit,
	isSubmitting,
	onCancel,
}) => (
	<div className="flex items-center justify-end gap-3">
		<Button
			variant="outline"
			type="button"
			disabled={pending}
			onClick={onCancel}
		>
			Cancel
		</Button>
		<Button type="submit" disabled={!canSubmit}>
			{isSubmitting && <Spinner loading />}
			Save configuration
		</Button>
	</div>
);

type ConfigurationFieldsProps = {
	form: FormikContextType<Record<string, ConfigurationFormValues>>;
	panelKey: string;
	model: AIModel;
	fieldErrors: Record<string, string>;
	disabled: boolean;
	showProviderConfig: boolean;
	setShowProviderConfig: (open: boolean) => void;
	showAdvanced: boolean;
	setShowAdvanced: (open: boolean) => void;
};

/** The fields of one configuration's panel, named under its panel key. */
const ConfigurationFields: React.FC<ConfigurationFieldsProps> = ({
	form,
	panelKey,
	model,
	fieldErrors,
	disabled,
	showProviderConfig,
	setShowProviderConfig,
	showAdvanced,
	setShowAdvanced,
}) => {
	const prefix = `${panelKey}.`;
	const getFieldHelpers = getFormHelpers(form);

	return (
		<>
			<div className="grid items-start gap-4 sm:grid-cols-2">
				<DisplayNameField
					field={getFieldHelpers(`${prefix}displayName`)}
					disabled={disabled}
					placeholder={model.model}
				/>
				<ContextLimitField
					field={getFieldHelpers(`${prefix}contextLimit`)}
					disabled={disabled}
				/>
			</div>
			<div className="overflow-hidden rounded-lg border">
				<ConfigurationTuningSections
					provider={model.provider.type}
					form={form}
					fieldErrors={fieldErrors}
					disabled={disabled}
					namePrefix={prefix}
					compressionThresholdField={getFieldHelpers(
						`${prefix}compressionThreshold`,
					)}
					showProviderConfig={showProviderConfig}
					setShowProviderConfig={setShowProviderConfig}
					showAdvanced={showAdvanced}
					setShowAdvanced={setShowAdvanced}
				/>
			</div>
		</>
	);
};
