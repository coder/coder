import {
	type FormikContextType,
	type FormikErrors,
	useFormik,
	yupToFormErrors,
} from "formik";
import { ArrowLeftIcon, ExternalLinkIcon } from "lucide-react";
import {
	useCallback,
	useEffect,
	useId,
	useReducer,
	useRef,
	useState,
} from "react";
import { Link as RouterLink } from "react-router";
import * as Yup from "yup";
import type * as TypesGen from "#/api/typesGenerated";
import type {
	FriendlyDiagnostic,
	PreviewParameter,
} from "#/api/typesGenerated";
import { Alert, AlertDescription, AlertTitle } from "#/components/Alert/Alert";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { WorkspaceUserAutocomplete } from "#/components/Autocomplete/WorkspaceUserAutocomplete";
import { Avatar } from "#/components/Avatar/Avatar";
import { Badge } from "#/components/Badge/Badge";
import { Button } from "#/components/Button/Button";
import {
	Combobox,
	ComboboxButton,
	ComboboxContent,
	ComboboxItem,
	ComboboxTrigger,
} from "#/components/Combobox/Combobox";
import { ExternalImage } from "#/components/ExternalImage/ExternalImage";
import { InfoTooltip } from "#/components/InfoTooltip/InfoTooltip";
import { Input } from "#/components/Input/Input";
import { Label } from "#/components/Label/Label";
import { Link } from "#/components/Link/Link";
import { Spinner } from "#/components/Spinner/Spinner";
import { Switch } from "#/components/Switch/Switch";
import { TooltipMessage } from "#/components/Tooltip/Tooltip";
import { useDebouncedFunction } from "#/hooks/debounce";
import type { ExternalAuthPollingState } from "#/hooks/useExternalAuth";
import {
	Diagnostics,
	DynamicParameter,
	getInitialParameterValues,
	useValidationSchemaForDynamicParameters,
} from "#/modules/workspaces/DynamicParameter/DynamicParameter";
import {
	initParameterValues,
	parameterValuesReducer,
	toBuildParameters,
} from "#/modules/workspaces/DynamicParameter/parameterValues";
import { generateWorkspaceName } from "#/modules/workspaces/generateWorkspaceName";
import { docs } from "#/utils/docs";
import { nameValidator } from "#/utils/formUtils";
import type { AutofillBuildParameter } from "#/utils/richParameters";
import type { CreateWorkspaceMode } from "./CreateWorkspacePage";
import { ExternalAuthButton } from "./ExternalAuthButton";
import type { CreateWorkspacePermissions } from "./permissions";

type CreateWorkspacePageViewProps = {
	autofillParameters: AutofillBuildParameter[];
	canUpdateTemplate?: boolean;
	creatingWorkspace: boolean;
	defaultName?: string | null;
	defaultOwner: TypesGen.MinimalUser;
	diagnostics: readonly FriendlyDiagnostic[];
	disabledParams?: string[];
	error: unknown;
	externalAuth: TypesGen.TemplateVersionExternalAuth[];
	externalAuthPollingState: Record<string, ExternalAuthPollingState>;
	hasAllRequiredExternalAuth: boolean;
	hasIgnoredUrlParams?: boolean;
	/**
	 * True while the latest dynamic parameters request has not been answered,
	 * so the form values may not reflect the latest evaluation yet.
	 */
	isEvaluatingParameters: boolean;
	mode: CreateWorkspaceMode;
	parameters: PreviewParameter[];
	permissions: CreateWorkspacePermissions;
	presets: readonly TypesGen.Preset[];
	template: TypesGen.Template;
	urlPreset?: TypesGen.Preset;
	urlPresetError?: string;
	versionId?: string;
	versionName?: string;
	onCancel: () => void;
	onSubmit: (
		req: TypesGen.CreateWorkspaceRequest,
		owner: TypesGen.MinimalUser,
	) => void;
	resetMutation: () => void;
	sendMessage: (message: Record<string, string>, ownerId?: string) => void;
	startPollingExternalAuth: (providerId: string) => void;
	owner: TypesGen.MinimalUser;
	setOwner: (user: TypesGen.MinimalUser) => void;
};

export const CreateWorkspacePageView: React.FC<
	CreateWorkspacePageViewProps
> = ({
	autofillParameters,
	canUpdateTemplate,
	creatingWorkspace,
	defaultName,
	defaultOwner,
	diagnostics,
	disabledParams,
	error,
	externalAuth,
	externalAuthPollingState,
	hasAllRequiredExternalAuth,
	hasIgnoredUrlParams,
	isEvaluatingParameters,
	mode,
	parameters,
	permissions,
	presets = [],
	template,
	urlPreset,
	urlPresetError,
	versionId,
	versionName,
	onSubmit,
	onCancel,
	resetMutation,
	sendMessage,
	startPollingExternalAuth,
	owner,
	setOwner,
}) => {
	const [suggestedName, setSuggestedName] = useState(generateWorkspaceName);
	const [showPresetParameters, setShowPresetParameters] = useState(false);
	const id = useId();
	const workspaceNameInputRef = useRef<HTMLInputElement>(null);
	const rerollSuggestedName = useCallback(() => {
		setSuggestedName(() => generateWorkspaceName());
	}, []);

	const autofillByName = Object.fromEntries(
		autofillParameters.map((param) => [param.name, param]),
	);

	// The working values of the parameters, which are submitted when creating
	// the workspace. Only edited parameters (set by the user, autofill or a
	// preset) are sent to the websocket, and syncing with a response keeps their
	// values while the rest take the evaluated values.
	const [parameterValues, dispatchParameterValues] = useReducer(
		parameterValuesReducer,
		{
			parameters,
			initialValues: getInitialParameterValues(parameters, autofillParameters),
			edited: parameters
				.filter((p) => autofillByName[p.name])
				.map((p) => p.name),
		},
		initParameterValues,
	);
	// Sync with a new response during render rather than in an effect, so a
	// parameter the response adds is never rendered without a value.
	if (parameterValues.parameters !== parameters) {
		dispatchParameterValues({ type: "sync", parameters });
	}
	const parameterValidationSchema = Yup.object({
		rich_parameter_values: useValidationSchemaForDynamicParameters(parameters),
	});

	const initialTouched: Record<string, boolean> = {};
	if (defaultName) {
		initialTouched.name = true;
	}

	// True from the moment a parameter changes until its debounced request is
	// sent. Together with isEvaluatingParameters, this keeps the form from being
	// submitted before the latest values have been evaluated.
	const [hasPendingParameterInput, setHasPendingParameterInput] =
		useState(false);
	const isParameterUpdatePending =
		hasPendingParameterInput || isEvaluatingParameters;

	const form: FormikContextType<TypesGen.CreateWorkspaceRequest> =
		useFormik<TypesGen.CreateWorkspaceRequest>({
			initialValues: {
				name: defaultName ?? "",
				template_id: template.id,
			},
			initialTouched,
			validationSchema: Yup.object({
				name: nameValidator("Workspace name"),
			}),
			// Parameter values live outside of Formik, so validate them here.
			validate: () => {
				try {
					parameterValidationSchema.validateSync(
						{ rich_parameter_values: toBuildParameters(parameterValues) },
						{ abortEarly: false },
					);
					return {};
				} catch (error) {
					const errors: FormikErrors<{
						rich_parameter_values: TypesGen.WorkspaceBuildParameter[];
					}> = yupToFormErrors(error);
					return { rich_parameter_values: errors.rich_parameter_values };
				}
			},
			enableReinitialize: false,
			validateOnChange: true,
			validateOnBlur: true,
			onSubmit: (request) => {
				if (!hasAllRequiredExternalAuth || isParameterUpdatePending) {
					return;
				}

				onSubmit(
					{
						...request,
						rich_parameter_values: toBuildParameters(parameterValues),
					},
					owner,
				);
			},
		});
	// Formik keeps this stable across renders, unlike `form` itself.
	const { setFieldValue } = form;

	useEffect(() => {
		if (error) {
			window.scrollTo(0, 0);
		}
	}, [error]);

	useEffect(() => {
		if (form.submitCount > 0 && Object.keys(form.errors).length > 0) {
			workspaceNameInputRef.current?.scrollIntoView({
				behavior: "smooth",
				block: "center",
			});
			workspaceNameInputRef.current?.focus();
		}
	}, [form.submitCount, form.errors]);

	const [presetOptions, setPresetOptions] = useState([
		{ label: "None", value: "undefined", icon: "", description: "" },
	]);
	const [selectedPresetIndex, setSelectedPresetIndex] = useState(0);
	// Build options and keep default label/value in sync
	useEffect(() => {
		const options = [
			{ label: "None", value: "undefined", icon: "", description: "" },
			...presets.map((preset) => ({
				label: preset.Default ? `${preset.Name} (Default)` : preset.Name,
				value: preset.ID,
				icon: preset.Icon,
				description: preset.Description,
			})),
		];
		setPresetOptions(options);

		// URL preset takes precedence over default preset.
		if (urlPreset) {
			const idx = presets.findIndex((p) => p.ID === urlPreset.ID) + 1;
			setSelectedPresetIndex(idx);
			setFieldValue("template_version_preset_id", urlPreset.ID);
			return;
		}

		const defaultPreset = presets.find((p) => p.Default);
		if (defaultPreset) {
			const idx = presets.indexOf(defaultPreset) + 1; // +1 for "None"
			setSelectedPresetIndex(idx);
			setFieldValue("template_version_preset_id", defaultPreset.ID);
		} else {
			setSelectedPresetIndex(0); // Explicitly set to "None"
			setFieldValue("template_version_preset_id", undefined);
		}
	}, [presets, setFieldValue, urlPreset]);

	const [presetParameterNames, setPresetParameterNames] = useState<string[]>(
		[],
	);

	// include any modified parameters and all edited parameters to the websocket request
	const { debounced: debouncedSendDynamicParamsRequest } = useDebouncedFunction(
		(
			parameters: Array<{ parameter: PreviewParameter; value: string }>,
			ownerId?: string,
		) => {
			setHasPendingParameterInput(false);
			const formInputs: Record<string, string> = {};

			for (const { parameter, value } of parameters) {
				formInputs[parameter.name] = value;
			}

			for (const name of parameterValues.edited) {
				if (parameters.some((p) => p.parameter.name === name)) {
					continue;
				}
				const value = parameterValues.values.get(name);
				// Empty values are sent too, so that a cleared field is evaluated
				// as empty instead of falling back to its default.
				if (value !== undefined) {
					formInputs[name] = value;
				}
			}

			sendMessage(formInputs, ownerId);
		},
		(
			parameters: Array<{ parameter: PreviewParameter; value: string }>,
			_ownerId?: string,
		) => {
			// Return a debounce for string fields (those that involve typing) and
			// zero debounce for all others (so the UI can react immediately).
			return parameters.some(
				({ parameter }) =>
					parameter.form_type === "input" || parameter.form_type === "textarea",
			)
				? 500
				: 0;
		},
	);
	const sendDynamicParamsRequest = useCallback(
		(
			parameters: Array<{ parameter: PreviewParameter; value: string }>,
			ownerId?: string,
		) => {
			setHasPendingParameterInput(true);
			debouncedSendDynamicParamsRequest(parameters, ownerId);
		},
		[debouncedSendDynamicParamsRequest],
	);

	useEffect(() => {
		const selectedPresetOption = presetOptions[selectedPresetIndex];
		let selectedPreset: TypesGen.Preset | undefined;
		for (const preset of presets) {
			if (preset.ID === selectedPresetOption.value) {
				selectedPreset = preset;
				break;
			}
		}

		if (!selectedPreset?.Parameters) {
			setPresetParameterNames([]);
			return;
		}

		setPresetParameterNames(selectedPreset.Parameters.map((p) => p.Name));

		const updates: Array<{ parameter: PreviewParameter; value: string }> = [];
		for (const presetParameter of selectedPreset.Parameters) {
			const parameter = parameters.find((p) => p.name === presetParameter.Name);
			if (
				parameter &&
				parameterValues.values.get(parameter.name) !== presetParameter.Value
			) {
				updates.push({ parameter, value: presetParameter.Value });
			}
		}

		if (updates.length > 0) {
			for (const { parameter, value } of updates) {
				dispatchParameterValues({ type: "edit", name: parameter.name, value });
			}
			sendDynamicParamsRequest(updates);
		}
	}, [
		presetOptions,
		selectedPresetIndex,
		presets,
		parameters,
		parameterValues.values,
		sendDynamicParamsRequest,
	]);

	const handleOwnerChange = (user: TypesGen.MinimalUser) => {
		setOwner(user);
		sendDynamicParamsRequest([], user.id);
	};

	const handleChange = (parameter: PreviewParameter, value: string) => {
		if (parameterValues.values.get(parameter.name) === value) {
			return;
		}
		dispatchParameterValues({ type: "edit", name: parameter.name, value });
		sendDynamicParamsRequest([{ parameter, value }]);
	};

	const disabled =
		creatingWorkspace ||
		isParameterUpdatePending ||
		!hasAllRequiredExternalAuth ||
		diagnostics.some((diagnostic) => diagnostic.severity === "error") ||
		parameters.some((parameter) =>
			parameter.diagnostics.some(
				(diagnostic) => diagnostic.severity === "error",
			),
		);

	// External auth is connected to the workspace owner. When creating a
	// workspace for another user, the form reflects that owner's auth state and
	// the requester cannot authenticate on their behalf.
	const isCreatingForSelf = owner.id === defaultOwner.id;

	return (
		<section className="px-4 sm:px-6 lg:px-10 py-6 lg:py-10 grid grid-cols-1 lg:grid-cols-[1fr_minmax(0,800px)_1fr] gap-x-4 gap-y-6">
			<div>
				<Button variant="subtle" onClick={onCancel} className="-ml-3">
					<ArrowLeftIcon />
					<span>Go back</span>
				</Button>
			</div>
			<div className="flex flex-col gap-6 w-full max-w-(--breakpoint-md) mx-auto pb-96">
				<header className="flex flex-col items-start gap-3 mt-10">
					<div className="flex items-center gap-2 justify-between w-full">
						<span className="flex items-center gap-2">
							<Avatar
								variant="icon"
								size="md"
								src={template.icon}
								fallback={template.name}
							/>
							<p className="text-base font-medium m-0">
								{template.display_name.length > 0
									? template.display_name
									: template.name}
							</p>
							{template.deprecated && (
								<Badge variant="warning" size="sm">
									Deprecated
								</Badge>
							)}
						</span>
						{canUpdateTemplate && versionName && (
							<Button asChild size="sm" variant="outline">
								<RouterLink
									to={`/templates/${template.organization_name}/${template.name}/versions/${versionName}/edit`}
								>
									<ExternalLinkIcon />
									View source
								</RouterLink>
							</Button>
						)}
					</div>
					<span className="flex items-center gap-2">
						<h1 className="text-3xl font-semibold m-0">New workspace</h1>

						<InfoTooltip>
							<TooltipMessage>
								Dynamic Parameters enhances Coder's existing parameter system
								with real-time validation, conditional parameter behavior, and
								richer input types.
								<br />
								<Link
									size="sm"
									href={docs("/templates/extending-templates/parameters")}
									target="_blank"
									rel="noreferrer"
								>
									View docs
								</Link>
							</TooltipMessage>
						</InfoTooltip>
					</span>
				</header>

				<form
					onSubmit={form.handleSubmit}
					aria-label="Create workspace form"
					className="flex flex-col gap-10 w-full border rounded-lg p-6"
					data-testid="form"
				>
					{Boolean(error) && <ErrorAlert error={error} />}

					{template.use_classic_parameter_flow && (
						<Alert
							severity="warning"
							prominent
							actions={
								canUpdateTemplate && (
									<Button asChild size="sm">
										<RouterLink
											to={`/templates/${template.organization_name}/${template.name}/settings/parameters`}
										>
											Open template settings
										</RouterLink>
									</Button>
								)
							}
						>
							<AlertTitle>This template uses deprecated parameters</AlertTitle>
							<AlertDescription>
								Some features like real-time validation and conditional
								parameters won&apos;t work here until the template is switched
								to dynamic parameters.{" "}
								<Link
									href={docs(
										"/templates/extending-templates/parameters/compatibility-mode",
									)}
									target="_blank"
									rel="noreferrer"
								>
									View docs
								</Link>
							</AlertDescription>
						</Alert>
					)}

					{urlPresetError && (
						<Alert severity="warning" dismissible>
							{urlPresetError}
						</Alert>
					)}

					{hasIgnoredUrlParams && urlPreset && (
						<Alert severity="info" dismissible>
							Preset selected. <code>param.*</code> URL parameters have been
							ignored. Use either <code>preset</code> or <code>param.*</code>,
							not both.
						</Alert>
					)}

					{mode === "duplicate" && (
						<Alert
							severity="info"
							dismissible
							data-testid="duplication-warning"
						>
							Duplicating a workspace only copies its parameters. No state from
							the old workspace is copied over.
						</Alert>
					)}

					<section className="flex flex-col gap-4">
						<hgroup>
							<h2 className="text-xl font-semibold m-0">General</h2>
							<p className="text-sm text-content-secondary mt-0">
								{permissions.createWorkspaceForAny
									? "Only admins can create workspaces for other users."
									: "The name of your new workspace."}
							</p>
						</hgroup>
						<div>
							{versionId && versionId !== template.active_version_id && (
								<div className="flex flex-col gap-2 pb-4">
									<Label className="text-sm" htmlFor={`${id}-version-id`}>
										Version ID
									</Label>
									<Input id={`${id}-version-id`} value={versionId} disabled />
									<span className="text-xs text-content-secondary">
										This parameter has been preset, and cannot be modified.
									</span>
								</div>
							)}
							<div className="flex gap-4 flex-wrap">
								<div className="flex flex-col gap-2 flex-1">
									<Label className="text-sm" htmlFor={`${id}-workspace-name`}>
										Workspace name
									</Label>
									<div className="flex flex-col">
										<Input
											id={`${id}-workspace-name`}
											ref={workspaceNameInputRef}
											value={form.values.name}
											onChange={(e) => {
												form.setFieldValue("name", e.target.value.trim());
												resetMutation();
											}}
											disabled={creatingWorkspace}
										/>
										{form.touched.name && form.errors.name && (
											<div className="text-content-destructive text-xs mt-2">
												{form.errors.name}
											</div>
										)}
										<div className="flex gap-2 text-xs text-content-secondary items-center">
											Need a suggestion?
											<Button
												variant="subtle"
												size="sm"
												onClick={async () => {
													await form.setFieldValue("name", suggestedName);
													rerollSuggestedName();
												}}
											>
												{suggestedName}
											</Button>
										</div>
									</div>
								</div>
								{permissions.createWorkspaceForAny && (
									<div className="flex flex-col gap-2 flex-1">
										<Label className="text-sm" htmlFor={`${id}-workspace-name`}>
											Owner
										</Label>
										<WorkspaceUserAutocomplete
											organizationId={template.organization_id}
											value={owner}
											onChange={(user) => {
												handleOwnerChange(user ?? defaultOwner);
											}}
										/>
									</div>
								)}
							</div>
						</div>
					</section>

					{externalAuth && externalAuth.length > 0 && (
						<section>
							<hgroup>
								<h2 className="text-xl font-semibold m-0">
									External authentication
								</h2>
								<p className="text-sm text-content-secondary mt-0">
									This template uses external services for authentication.
								</p>
							</hgroup>
							<div className="flex flex-col gap-4">
								{Boolean(error) && !hasAllRequiredExternalAuth && (
									<Alert severity="error" prominent>
										To create a workspace using this template, please connect to
										all required external authentication providers listed below.
									</Alert>
								)}
								{!isCreatingForSelf && (
									<Alert severity="info">
										This shows the external authentication state for{" "}
										{owner.username}. They must connect any required providers
										themselves; you can't authenticate on their behalf.
									</Alert>
								)}
								{externalAuth.map((auth) => (
									<ExternalAuthButton
										key={auth.id}
										error={error}
										auth={auth}
										canAuthenticate={isCreatingForSelf}
										isLoading={externalAuthPollingState[auth.id] === "polling"}
										onStartPolling={() => startPollingExternalAuth(auth.id)}
										displayRetry={
											externalAuthPollingState[auth.id] === "abandoned"
										}
									/>
								))}
							</div>
						</section>
					)}

					{parameters.length === 0 && diagnostics.length > 0 && (
						<Diagnostics diagnostics={diagnostics} />
					)}

					{parameters.length > 0 && (
						<section className="flex flex-col gap-9">
							<hgroup>
								<h2 className="text-xl font-semibold m-0">Parameters</h2>
								<p className="text-sm text-content-secondary m-0">
									These are the settings used by your template. Immutable
									parameters cannot be modified once the workspace is created.
									<Link
										href={docs("/templates/extending-templates/parameters")}
										target="_blank"
										rel="noreferrer"
									>
										View docs
									</Link>
								</p>
							</hgroup>
							{diagnostics.length > 0 && (
								<Diagnostics diagnostics={diagnostics} />
							)}
							{presets.length > 0 && (
								<div className="flex flex-col gap-2">
									<div className="flex gap-2 items-center">
										<Label className="text-sm">Preset</Label>
									</div>
									<div className="flex flex-col gap-4">
										<div className="max-w-lg">
											<Combobox
												value={presetOptions[selectedPresetIndex]?.value}
												onValueChange={(value) => {
													const index = presetOptions.findIndex(
														(preset) => preset.value === value,
													);
													if (index === -1) {
														return;
													}
													setSelectedPresetIndex(index);
													form.setFieldValue(
														"template_version_preset_id",
														// "undefined" string is equivalent to using None option.
														// Combobox requires a value in order to correctly
														// highlight the None option.
														presetOptions[index].value === "undefined"
															? undefined
															: presetOptions[index].value,
													);
												}}
											>
												<ComboboxTrigger asChild>
													<ComboboxButton
														selectedOption={{
															label:
																presetOptions[selectedPresetIndex]?.label || "",
															value:
																presetOptions[selectedPresetIndex]?.value || "",
														}}
														placeholder="Select a preset"
													/>
												</ComboboxTrigger>
												<ComboboxContent align="start">
													{presetOptions.map((preset) => (
														<ComboboxItem
															key={preset.value}
															value={preset.value}
														>
															{preset.icon && (
																<ExternalImage
																	src={preset.icon}
																	alt={preset.label}
																	className="size-4"
																/>
															)}
															{preset.label}
														</ComboboxItem>
													))}
												</ComboboxContent>
											</Combobox>
										</div>
										{/* Only show the preset parameter visibility toggle if preset parameters are actually being modified, otherwise it is ineffectual */}
										{presetParameterNames.length > 0 && (
											<span className="flex items-center gap-3">
												<Switch
													id="show-preset-parameters"
													checked={showPresetParameters}
													onCheckedChange={setShowPresetParameters}
												/>
												<Label htmlFor="show-preset-parameters">
													Show preset parameters
												</Label>
											</span>
										)}
									</div>
								</div>
							)}

							<div className="flex flex-col gap-9">
								{parameters.map((parameter) => {
									const isPresetParameter = presetParameterNames.includes(
										parameter.name,
									);
									const isDisabled =
										disabledParams?.includes(
											parameter.name.toLowerCase().replace(/ /g, "_"),
										) ||
										parameter.styling?.disabled ||
										creatingWorkspace ||
										isPresetParameter;

									// Always show preset parameters if they have any diagnostics
									if (
										!showPresetParameters &&
										isPresetParameter &&
										parameter.diagnostics.length === 0
									) {
										return null;
									}

									return (
										<DynamicParameter
											key={parameter.name}
											parameter={parameter}
											onChange={(value) => handleChange(parameter, value)}
											disabled={isDisabled}
											isPreset={isPresetParameter}
											autofill={
												!isPresetParameter &&
												autofillByName[parameter.name] !== undefined
											}
											value={parameterValues.values.get(parameter.name)}
										/>
									);
								})}
							</div>
						</section>
					)}

					<div className="flex justify-end">
						<Button type="submit" disabled={disabled}>
							<Spinner
								loading={creatingWorkspace || isParameterUpdatePending}
							/>
							Create workspace
						</Button>
					</div>
				</form>
			</div>
		</section>
	);
};
