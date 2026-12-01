import { cn } from "cn";
import { useReducer } from "react";
import type {
	PreviewParameter,
	Workspace,
	WorkspaceBuildParameter,
} from "#/api/typesGenerated";
import { Alert } from "#/components/Alert/Alert";
import { Button } from "#/components/Button/Button";
import { Label } from "#/components/Label/Label";
import { Link } from "#/components/Link/Link";
import { Spinner } from "#/components/Spinner/Spinner";
import { useDebouncedFunction } from "#/hooks/debounce";
import {
	DynamicParameter,
	getInitialParameterValues,
} from "#/modules/workspaces/DynamicParameter/DynamicParameter";
import {
	initParameterValues,
	parameterValuesReducer,
	toBuildParameters,
} from "#/modules/workspaces/DynamicParameter/parameterValues";
import { docs } from "#/utils/docs";
import type { AutofillBuildParameter } from "#/utils/richParameters";

type WorkspaceParametersPageViewProps = {
	workspace: Workspace;
	autofillParameters: AutofillBuildParameter[];
	parameters: PreviewParameter[];
	diagnostics: PreviewParameter["diagnostics"];
	canChangeVersions: boolean;
	isSubmitting: boolean;
	submitLabel: string;
	onCancel: () => void;
	onSubmit: (values: {
		rich_parameter_values: WorkspaceBuildParameter[];
	}) => void;
	sendMessage: (formValues: Record<string, string>) => void;
	templateVersionId: string | undefined;
};

export const WorkspaceParametersPageView: React.FC<
	WorkspaceParametersPageViewProps
> = ({
	workspace,
	autofillParameters,
	parameters,
	diagnostics,
	canChangeVersions,
	isSubmitting,
	submitLabel,
	onSubmit,
	sendMessage,
	onCancel,
	templateVersionId,
}) => {
	const [parameterValues, dispatchParameterValues] = useReducer(
		parameterValuesReducer,
		{
			parameters,
			initialValues: getInitialParameterValues(parameters, autofillParameters),
			edited: autofillParameters.map((p) => p.name),
		},
		initParameterValues,
	);
	// Sync with a new response during render rather than in an effect, so a
	// parameter the response adds is never rendered without a value.
	if (parameterValues.parameters !== parameters) {
		dispatchParameterValues({ type: "sync", parameters });
	}

	// Users who must stay on the active version can still edit parameters
	// when the form targets the active version, since submitting it is the
	// update the template requires.
	const disabled =
		workspace.outdated &&
		workspace.template_require_active_version &&
		!canChangeVersions &&
		templateVersionId !== workspace.template_active_version_id;

	// Debounce websocket sends to avoid stale responses overwriting
	// the form while the user is still typing.
	const { debounced: sendDynamicParamsRequest } = useDebouncedFunction(
		(parameter: PreviewParameter, value: string) => {
			const formInputs = Object.fromEntries(parameterValues.values);
			formInputs[parameter.name] = value;
			sendMessage(formInputs);
		},
		(parameter: PreviewParameter, _value: string) => {
			// Return a debounce for string fields (those that involve typing) and
			// zero debounce for all others (so the UI can react immediately).
			return parameter.form_type === "input" ||
				parameter.form_type === "textarea"
				? 500
				: 0;
		},
	);

	const handleChange = (parameter: PreviewParameter, value: string) => {
		if (parameterValues.values.get(parameter.name) === value) {
			return;
		}
		dispatchParameterValues({ type: "edit", name: parameter.name, value });
		sendDynamicParamsRequest(parameter, value);
	};

	// True when the form holds values the backend hasn't evaluated
	// yet (debounce pending or WS round-trip in flight).
	const hasUnsyncedParameters = parameters.some((parameter) => {
		const responseValue = parameter.value.valid ? parameter.value.value : "";
		return parameterValues.values.get(parameter.name) !== responseValue;
	});

	const hasIncompatibleParameters = parameters.some((parameter) => {
		if (!parameter.mutable && parameter.diagnostics.length > 0) {
			return true;
		}
		return false;
	});

	return (
		<>
			{disabled && (
				<Alert severity="warning" className="mb-8" prominent>
					The template for this workspace requires automatic updates. Update the
					workspace to edit parameters.
				</Alert>
			)}

			{hasIncompatibleParameters && (
				<Alert severity="error" prominent>
					<p className="text-lg leading-normal font-bold m-0">
						Workspace update blocked
					</p>
					<p className="mb-0">
						The new template version includes parameter changes that are
						incompatible with this workspace's existing parameter values. This
						may be caused by:
					</p>
					<ul className="mb-0 pl-4 space-y-1">
						<li>
							New <strong>required</strong> parameters that cannot be provided
							after workspace creation
						</li>
						<li>
							Changes to <strong>valid options or validations</strong> for
							existing parameters
						</li>
						<li>Logic changes that conflict with previously selected values</li>
					</ul>
					<p className="mb-0">
						Please contact the <strong>template administrator</strong> to review
						the changes and ensure compatibility for existing workspaces.
					</p>
					<p className="mb-0">
						Consider supplying defaults for new parameters or validating
						conditional logic against prior workspace states.
					</p>
				</Alert>
			)}

			{diagnostics && diagnostics.length > 0 && (
				<div className="flex flex-col gap-4 mb-8">
					{diagnostics.map((diagnostic, index) => (
						<div
							key={`diagnostic-${diagnostic.summary}-${index}`}
							className={cn(
								"text-xs flex flex-col rounded-md border px-4 pb-3",
								diagnostic.severity === "error"
									? "text-content-destructive border-border-destructive"
									: "text-content-warning border-border-warning",
							)}
						>
							<div className="flex items-center m-0">
								<p className="font-medium">{diagnostic.summary}</p>
							</div>
							{diagnostic.detail && (
								<p className="m-0 pb-0">{diagnostic.detail}</p>
							)}
						</div>
					))}
				</div>
			)}

			{(templateVersionId || workspace.latest_build.template_version_id) && (
				<div className="flex flex-col gap-2">
					<Label className="text-sm text-content-secondary">Version ID</Label>
					<p className="m-0 text-xs font-mono">
						{templateVersionId ?? workspace.latest_build.template_version_id}
					</p>
				</div>
			)}

			<form
				onSubmit={(event) => {
					event.preventDefault();
					onSubmit({
						rich_parameter_values: toBuildParameters(parameterValues),
					});
				}}
				className="flex flex-col gap-8"
				data-testid="form"
			>
				{parameters.length > 0 && (
					<section className="flex flex-col gap-9">
						<hgroup>
							<h2 className="text-xl font-medium mb-0">Parameters</h2>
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
						{parameters.map((parameter) => {
							const isDisabled =
								disabled ||
								parameter.styling?.disabled ||
								!parameter.mutable ||
								isSubmitting;

							return (
								<DynamicParameter
									key={parameter.name}
									parameter={parameter}
									onChange={(value) => handleChange(parameter, value)}
									autofill={false}
									disabled={isDisabled}
									value={parameterValues.values.get(parameter.name)}
								/>
							);
						})}
					</section>
				)}

				<div className="flex justify-end gap-2">
					<Button onClick={onCancel} variant="outline" disabled={isSubmitting}>
						Cancel
					</Button>
					<Button
						type="submit"
						disabled={
							isSubmitting ||
							disabled ||
							hasUnsyncedParameters ||
							diagnostics.some(
								(diagnostic) => diagnostic.severity === "error",
							) ||
							parameters.some((parameter) =>
								parameter.diagnostics.some(
									(diagnostic) => diagnostic.severity === "error",
								),
							)
						}
					>
						<Spinner loading={isSubmitting} />
						{submitLabel}
					</Button>
				</div>
			</form>
		</>
	);
};
