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
import { ModelConfigurationMenu } from "./ModelConfigurationMenu";
import { useReportUnsavedChanges } from "./useReportUnsavedChanges";

type ModelConfigurationPanelProps = {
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
export const ModelConfigurationPanel: React.FC<
	ModelConfigurationPanelProps
> = ({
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
	const [menuPending, setMenuPending] = useState(false);
	const [error, setError] = useState<unknown>();
	const panelRef = useRef<HTMLDivElement>(null);
	const triggerRef = useRef<HTMLButtonElement>(null);
	const isDraft = configuration === undefined;
	// A new draft is added below the existing panels, often off screen.
	useEffect(() => {
		if (isDraft) {
			panelRef.current?.scrollIntoView({ block: "nearest" });
		}
	}, [isDraft]);

	const runMenuAction = async (task: () => Promise<unknown>) => {
		setMenuPending(true);
		setError(undefined);
		try {
			await task();
		} catch (err) {
			setError(err);
		} finally {
			setMenuPending(false);
		}
	};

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
			setError(undefined);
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
					onDiscard?.();
				}
			} catch (err) {
				setError(err);
			}
		},
	});
	const values = form.values[panelKey];
	const pending = menuPending || form.isSubmitting;
	// Another admin's change, or the server's reply to this panel's save,
	// replaces the form only when it has no edits, so unsaved edits aren't lost.
	if (!form.dirty && !pending && !isEqual(sourceValues, baselineValues)) {
		setBaselineValues(sourceValues);
	}
	useReportUnsavedChanges(isDraft || form.dirty, onUnsavedChangesChange);
	// A draft keeps Save and Cancel, so it can be saved or removed.
	const showEditActions = isDraft || form.dirty || form.isSubmitting;

	const canEditFields =
		!modelUnavailable &&
		Boolean(isDraft ? editing?.canCreate : editing?.canUpdate);
	const fieldErrors = buildModelConfigFromForm(
		model.provider.type,
		values.config,
	).fieldErrors;
	const canSubmit =
		canEditFields &&
		!pending &&
		form.isValid &&
		Object.keys(fieldErrors).length === 0 &&
		(isDraft || form.dirty);

	const title =
		configuration?.display_name ||
		values.displayName.trim() ||
		configuration?.model ||
		model.model;
	// A draft often shares its title with the configuration it duplicates.
	const accessibleTitle = isDraft ? `${title} (not saved)` : title;

	return (
		<Collapsible
			open={open}
			ref={panelRef}
			onOpenChange={setOpen}
			className="rounded-lg border"
		>
			<div className="flex items-center gap-2 px-4 py-3">
				<CollapsibleTrigger
					ref={triggerRef}
					className="flex min-w-0 flex-1 cursor-pointer items-center gap-2 bg-transparent p-0 text-left"
				>
					{open ? (
						<ChevronDownIcon className="size-4 shrink-0 text-content-secondary" />
					) : (
						<ChevronRightIcon className="size-4 shrink-0 text-content-secondary" />
					)}
					<span
						className={cn(
							"truncate text-sm font-medium",
							configuration?.enabled === false && "text-content-secondary",
						)}
					>
						{title}
					</span>
					{isDraft && <span className="sr-only"> (not saved)</span>}
				</CollapsibleTrigger>
				{isDraft && (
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
				<ModelConfigurationMenu
					model={model}
					configuration={configuration}
					title={accessibleTitle}
					modelUnavailable={modelUnavailable}
					editing={editing}
					disabled={pending}
					onRun={runMenuAction}
					onDuplicate={onDuplicate}
					onManagePermissions={onManagePermissions}
					onDiscard={onDiscard}
				/>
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
					{canEditFields && showEditActions && (
						<div className="flex items-center justify-end gap-3">
							<Button
								variant="outline"
								type="button"
								disabled={pending}
								onClick={
									isDraft
										? onDiscard
										: () => {
												form.resetForm();
												// Cancel unmounts itself, so move focus to the panel header.
												triggerRef.current?.focus();
											}
								}
							>
								Cancel
							</Button>
							<Button type="submit" disabled={!canSubmit}>
								{form.isSubmitting && <Spinner loading />}
								Save configuration
							</Button>
						</div>
					)}
				</form>
			</CollapsibleContent>
		</Collapsible>
	);
};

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
