import { useCallback, useEffect, useReducer, useRef, useState } from "react";

import { useQuery } from "react-query";
import { useSearchParams } from "react-router";
import { templateBuilderModules } from "#/api/queries/templateBuilder";
import type {
	TemplateBuilderBasesResponse,
	TemplateBuilderModulesResponse,
} from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Button } from "#/components/Button/Button";
import { Link } from "#/components/Link/Link";
import { Margins } from "#/components/Margins/Margins";
import {
	PageHeader,
	PageHeaderSubtitle,
	PageHeaderTitle,
} from "#/components/PageHeader/PageHeader";

import { docs } from "#/utils/docs";
import { BaseInfraSelectStep } from "./BaseInfraSelectStep";
import {
	BaseTemplateParametersStep,
	baseParametersComplete,
} from "./BaseTemplateParametersStep";
import { BuildingTemplateLoader } from "./BuildingTemplateLoader";
import { ModuleSelectStep } from "./ModuleSelectStep";
import {
	ModuleSettingsStep,
	moduleSettingsComplete,
} from "./ModuleSettingsStep";
import { SelectionSummary } from "./SelectionSummary";
import {
	findNextVisibleIndex,
	findPrevVisibleIndex,
	furthestAllowedIndex,
	nearestVisible,
	type StepId,
	WIZARD_STEPS,
} from "./steps";
import { TemplateAlternatives } from "./TemplateAlternatives";
import {
	StepHeadingRefProvider,
	useStepHeadingFocus,
} from "./TemplateBuilderHeader";
import {
	TEMPLATE_CUSTOMIZATIONS_FORM_ID,
	TemplateCustomizationsStep,
} from "./TemplateCustomizationsStep";
import {
	type CustomizationsFormValues,
	initWizardState,
	type SelectedBaseMeta,
	type TemplateBuilderWizardState,
	type WizardAction,
	wizardReducer,
} from "./wizardState";

type TemplateBuilderPageViewProps = {
	error: unknown;
	basesData: TemplateBuilderBasesResponse | undefined;
	preselectedBase?: SelectedBaseMeta;
	onCreateTemplate: (
		state: TemplateBuilderWizardState,
		customizations: CustomizationsFormValues,
	) => void;
	createError: Error | null;
	isCreating: boolean;
	onClearCreateError?: () => void;
	sessionId: string;
};

export const TemplateBuilderPageView: React.FC<
	TemplateBuilderPageViewProps
> = ({
	error,
	basesData,
	preselectedBase,
	onCreateTemplate,
	createError,
	isCreating,
	onClearCreateError,
	sessionId,
}) => {
	const [state, dispatch] = useReducer(
		wizardReducer,
		{ sessionId, preselectedBase },
		initWizardState,
	);
	const [searchParams, setSearchParams] = useSearchParams();
	const modulesQuery = useQuery(templateBuilderModules(state.selectedBase?.id));

	const moduleVarMap = Object.fromEntries(
		state.modules.map((m) => [m.id, m.variables ?? {}]),
	);

	// The ?step= search param drives the current step so that browser
	// back/forward moves between steps. The requested step is clamped to
	// what the wizard state allows and snapped to the nearest visible
	// step, keeping the URL and state in sync even when the URL points at
	// a step the user cannot be on.
	const stepParam = searchParams.get("step");
	const requestedIndex = WIZARD_STEPS.findIndex((s) => s.id === stepParam);
	const defaultIndex = preselectedBase
		? Math.max(findNextVisibleIndex(0, state), 0)
		: 0;
	const clampedIndex = Math.min(
		requestedIndex >= 0 ? requestedIndex : defaultIndex,
		furthestAllowedIndex(state),
	);
	const currentIndex = nearestVisible(clampedIndex, state);
	const currentStep = WIZARD_STEPS[currentIndex];

	// The highest sidebar group the user has reached. It never shrinks on
	// backward navigation, so completed steps stay green and clickable in the
	// SelectionSummary sidebar like a browser back-stack.
	const [maxReachedGroup, setMaxReachedGroup] = useState<1 | 2 | 3>(
		currentStep.group,
	);
	if (currentStep.group > maxReachedGroup) {
		setMaxReachedGroup(currentStep.group);
	}

	// Rewrite the URL whenever it disagrees with the resolved step.
	useEffect(() => {
		if (searchParams.get("step") === currentStep.id) {
			return;
		}
		const next = new URLSearchParams(searchParams);
		next.set("step", currentStep.id);
		setSearchParams(next, { replace: true });
	}, [currentStep.id, searchParams, setSearchParams]);

	// Reset scroll whenever the active step changes, including on browser
	// back/forward (popstate) where button click handlers would not fire.
	useEffect(() => {
		window.scrollTo(0, 0);
	}, [currentStep.id]);
	const stepHeadingRef = useStepHeadingFocus(currentStep.id);

	const nextIndex = findNextVisibleIndex(currentIndex, state);
	const prevIndex = findPrevVisibleIndex(currentIndex, state);
	const isFirstStep = prevIndex === -1;
	const isLastStep = nextIndex === -1;

	const canContinue = computeCanContinue(
		currentStep.id,
		state,
		basesData,
		modulesQuery.data,
		moduleVarMap,
	);

	const [showContinueError, setShowContinueError] = useState(false);
	const [errorStepId, setErrorStepId] = useState(currentStep.id);

	// Hide the validation message once the step's requirements are satisfied
	// or the user moves to a different step. Both are render-time state
	// adjustments rather than effects.
	if (errorStepId !== currentStep.id) {
		setErrorStepId(currentStep.id);
		setShowContinueError(false);
	} else if (showContinueError && canContinue) {
		setShowContinueError(false);
	}

	// Pushes a history entry so browser back/forward walks the steps.
	const navigateToStep = useCallback(
		(index: number) => {
			const next = new URLSearchParams(searchParams);
			next.set("step", WIZARD_STEPS[index].id);
			setSearchParams(next, { replace: false });
		},
		[searchParams, setSearchParams],
	);

	const handleBack = () => {
		if (currentStep.id === "customizations") {
			dispatch({ type: "RESET_CUSTOMIZATIONS" });
			onClearCreateError?.();
		}
		navigateToStep(prevIndex);
	};

	const handleNext = () => {
		if (!canContinue) {
			setShowContinueError(true);
			return;
		}
		navigateToStep(nextIndex);
	};

	// Sidebar step labels and the base-template row call this to jump to a
	// specific wizard step. Skipped steps resolve to the nearest visible one
	// (so jumping to base-parameters lands on base-infra when the base has no
	// parameters).
	const navigateToStepId = (stepId: StepId) => {
		const target = WIZARD_STEPS.findIndex((s) => s.id === stepId);
		if (target < 0) {
			return;
		}
		if (currentStep.id === "customizations" && stepId !== "customizations") {
			dispatch({ type: "RESET_CUSTOMIZATIONS" });
			onClearCreateError?.();
		}
		navigateToStep(nearestVisible(target, state));
	};

	// The customizations step remounts after a failed create, so it restores
	// the submitted values from here while the error is shown.
	const [submittedCustomizations, setSubmittedCustomizations] =
		useState<CustomizationsFormValues>();

	const handleCreate = (values: CustomizationsFormValues) => {
		setSubmittedCustomizations(values);
		onCreateTemplate(state, values);
	};

	const handleProvisionerStatusChange = useCallback(
		(value: boolean | undefined) => {
			dispatch({ type: "SET_HAS_PROVISIONERS", value });
		},
		[],
	);

	const handleDeselectModule = (moduleId: string) => {
		// If the only module gets deselected, go back to module selection
		if (state.modules.length === 1) {
			navigateToStep(WIZARD_STEPS.findIndex((s) => s.id === "module-select"));
		}
		dispatch({
			type: "SET_MODULES",
			modules: state.modules.filter((m) => m.id !== moduleId),
			meta: state.selectedModules.filter((m) => m.id !== moduleId),
		});
	};

	// Maps module id -> its config section node, populated by
	// ModuleSettingsStep via callback refs. Used to scroll a module into
	// view without relying on DOM ids.
	const moduleRefs = useRef(new Map<string, HTMLDivElement>());

	const registerModuleRef = useCallback(
		(moduleId: string, node: HTMLDivElement | null) => {
			if (node) {
				moduleRefs.current.set(moduleId, node);
			} else {
				moduleRefs.current.delete(moduleId);
			}
		},
		[],
	);

	// Holds the module a sidebar click wants to scroll to, so the scroll can
	// happen after the module-settings step has rendered.
	const pendingModuleScrollRef = useRef<string | null>(null);

	const scrollModuleIntoView = (moduleId: string) => {
		moduleRefs.current.get(moduleId)?.scrollIntoView({ behavior: "smooth" });
	};

	// Sidebar module rows call this to jump to a module's configuration.
	const navigateToModule = (moduleId: string) => {
		const settingsIndex = WIZARD_STEPS.findIndex(
			(s) => s.id === "module-settings",
		);
		const settingsVisible =
			settingsIndex >= 0 && !WIZARD_STEPS[settingsIndex].shouldSkip(state);

		// If module-settings is skipped (no configurable vars) there is no
		// card to scroll to, so the click is a no-op.
		if (!settingsVisible) {
			return;
		}

		if (currentStep.id === "module-settings") {
			scrollModuleIntoView(moduleId);
			return;
		}
		// Remember the target and scroll once the step has rendered.
		pendingModuleScrollRef.current = moduleId;
		navigateToStep(settingsIndex);
	};

	// Runs after the scroll-reset effect above (declared earlier, so it fires
	// first). Scrolls the requested module into view once module-settings
	// has rendered.
	useEffect(() => {
		if (currentStep.id !== "module-settings") {
			return;
		}
		const moduleId = pendingModuleScrollRef.current;
		if (!moduleId) {
			return;
		}
		pendingModuleScrollRef.current = null;
		requestAnimationFrame(() => scrollModuleIntoView(moduleId));
	}, [currentStep.id]);

	if (isCreating) {
		return <BuildingTemplateLoader />;
	}

	return (
		<Margins className="pb-12">
			<PageHeader>
				<PageHeaderTitle>Create new template</PageHeaderTitle>
				{/* A flex row keeps the link out of the sentence's text block, so it
				    reads as a separate action marked by its external-link icon. */}
				<PageHeaderSubtitle className="flex flex-wrap items-baseline gap-x-2">
					<span>A Terraform blueprint for reproducible workspaces.</span>
					<Link
						href={docs("/templates")}
						target="_blank"
						className="font-normal"
					>
						View docs
					</Link>
				</PageHeaderSubtitle>
			</PageHeader>

			{Boolean(error) && <ErrorAlert error={error} />}

			<div className="flex gap-8">
				{/* Main content area */}
				<div className="flex-1 min-w-0">
					<div className="p-6 border rounded-lg overflow-x-auto">
						<StepHeadingRefProvider value={stepHeadingRef}>
							<StepContent
								stepId={currentStep.id}
								state={state}
								dispatch={dispatch}
								moduleVarMap={moduleVarMap}
								createError={createError}
								submittedCustomizations={
									createError ? submittedCustomizations : undefined
								}
								onProvisionerStatusChange={handleProvisionerStatusChange}
								onRemoveModule={handleDeselectModule}
								registerModuleRef={registerModuleRef}
								onCreate={handleCreate}
								showValidationErrors={showContinueError}
							/>
						</StepHeadingRefProvider>
					</div>

					{/* Navigation controls */}
					<div className="flex justify-end mt-6 gap-2">
						{isFirstStep ? (
							<div />
						) : (
							<Button variant="outline" onClick={handleBack}>
								Back
							</Button>
						)}
						{isLastStep ? (
							<Button
								type="submit"
								form={TEMPLATE_CUSTOMIZATIONS_FORM_ID}
								disabled={state.hasProvisioners === false}
							>
								Create template
							</Button>
						) : (
							<Button onClick={handleNext}>Continue</Button>
						)}
					</div>

					{showContinueError && !canContinue && (
						<p className="flex justify-end mt-2 mb-0 text-xs text-content-destructive">
							{getContinueErrorMessage(currentStep.id)}
						</p>
					)}

					{currentStep.id === "base-infra" && <TemplateAlternatives />}
				</div>

				{/* Sidebar (top position is 72px so that it can sit below nav) */}
				<div className="w-64 shrink-0 hidden md:block sticky top-18 self-start">
					<SelectionSummary
						currentStep={currentStep.group}
						maxReachedStep={maxReachedGroup}
						onNavigateStep={navigateToStepId}
						onNavigateModule={navigateToModule}
						selectedTemplate={
							state.selectedBase
								? {
										name: state.selectedBase.name,
										iconUrl: state.selectedBase.iconUrl,
									}
								: undefined
						}
						selectedModules={
							state.selectedModules.length > 0
								? state.selectedModules
								: undefined
						}
					/>
				</div>
			</div>
		</Margins>
	);
};

type StepContentProps = {
	stepId: StepId;
	state: TemplateBuilderWizardState;
	dispatch: (action: WizardAction) => void;
	moduleVarMap: Record<string, Record<string, string>>;
	createError: Error | null;
	submittedCustomizations: CustomizationsFormValues | undefined;
	onProvisionerStatusChange: (value: boolean | undefined) => void;
	onRemoveModule: (moduleId: string) => void;
	registerModuleRef: (moduleId: string, node: HTMLDivElement | null) => void;
	onCreate: (values: CustomizationsFormValues) => void;
	showValidationErrors: boolean;
};

const StepContent: React.FC<StepContentProps> = ({
	stepId,
	state,
	dispatch,
	moduleVarMap,
	createError,
	submittedCustomizations,
	onProvisionerStatusChange,
	onRemoveModule,
	registerModuleRef,
	onCreate,
	showValidationErrors,
}) => {
	switch (stepId) {
		case "base-infra":
			return (
				<BaseInfraSelectStep
					selectedBaseId={state.selectedBase?.id ?? null}
					onSelectBase={(base) => dispatch({ type: "SET_BASE", base })}
				/>
			);
		case "base-parameters":
			if (!state.selectedBase) return null;
			return (
				<BaseTemplateParametersStep
					baseId={state.selectedBase.id}
					values={state.baseVariableValues}
					onChangeValues={(values) =>
						dispatch({ type: "SET_BASE_VARIABLES", values })
					}
					showErrors={showValidationErrors}
				/>
			);
		case "module-select":
			if (!state.selectedBase) return null;
			return (
				<ModuleSelectStep
					baseId={state.selectedBase.id}
					selectedModuleIds={state.modules.map((m) => m.id)}
					onChangeModules={(modules, meta) =>
						dispatch({ type: "SET_MODULES", modules, meta })
					}
				/>
			);
		case "module-settings":
			if (!state.selectedBase) return null;
			return (
				<ModuleSettingsStep
					baseId={state.selectedBase.id}
					selectedModuleIds={state.modules.map((m) => m.id)}
					moduleVariables={moduleVarMap}
					onChangeModuleVariables={(moduleId, variables) =>
						dispatch({
							type: "SET_MODULE_VARIABLES",
							moduleId,
							variables,
						})
					}
					onRemoveModule={onRemoveModule}
					registerModuleRef={registerModuleRef}
					showErrors={showValidationErrors}
				/>
			);
		case "customizations":
			return (
				<TemplateCustomizationsStep
					state={state}
					onCreate={onCreate}
					onProvisionerStatusChange={onProvisionerStatusChange}
					initialValues={submittedCustomizations}
					createError={createError}
				/>
			);
		default:
			return null;
	}
};

/**
 * Human-readable reason a step's requirements are not yet met, shown in red
 * when the user clicks Continue on an incomplete step.
 */
function getContinueErrorMessage(stepId: StepId): string {
	switch (stepId) {
		case "base-infra":
			return "Select a base template to continue.";
		case "base-parameters":
			return "Fill in all required parameters to continue.";
		case "module-settings":
			return "Fill in all required module settings to continue.";
		default:
			return "Complete this step to continue.";
	}
}

function computeCanContinue(
	stepId: StepId,
	state: TemplateBuilderWizardState,
	basesData: TemplateBuilderBasesResponse | undefined,
	modulesData: TemplateBuilderModulesResponse | undefined,
	moduleVarMap: Record<string, Record<string, string>>,
): boolean {
	switch (stepId) {
		case "base-infra":
			return state.selectedBase !== null;
		case "base-parameters":
			return baseParametersComplete(
				basesData,
				state.selectedBase?.id ?? null,
				state.baseVariableValues,
			);
		case "module-settings":
			return moduleSettingsComplete(
				modulesData,
				state.modules.map((m) => m.id),
				moduleVarMap,
			);
		case "customizations":
			return state.hasProvisioners !== false;
		default:
			return true;
	}
}
