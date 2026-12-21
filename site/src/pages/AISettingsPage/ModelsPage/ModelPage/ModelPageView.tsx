import { useState } from "react";
import { Link as RouterLink, useSearchParams } from "react-router";
import type { AIModel } from "#/api/typesGenerated";
import { Alert, AlertDescription, AlertTitle } from "#/components/Alert/Alert";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Avatar } from "#/components/Avatar/Avatar";
import { UnsavedChangesDialog } from "#/components/Dialog/UnsavedChangesDialog/UnsavedChangesDialog";
import { Link } from "#/components/Link/Link";
import { SettingsHeaderTitle } from "#/components/SettingsHeader/SettingsHeader";
import { useUnsavedChangesPrompt } from "#/hooks/useUnsavedChangesPrompt";
import { getProviderIcon } from "#/modules/aiModels/ProviderIcon";
import NotFoundPage from "#/pages/NotFoundPage/NotFoundPage";
import { pageTitle } from "#/utils/page";
import {
	ModelFormBackLink,
	ModelLoadError,
} from "../components/ModelFormHeader";
import { aiModelDisplayName } from "../modelsList";
import {
	CONFIGURATION_SEARCH_PARAM,
	organizationModelPath,
	useOrganizationModels,
} from "../organizationModels";
import { ModelConfigurationsSection } from "./components/ModelConfigurationsSection";
import { ModelDetailsSection } from "./components/ModelDetailsSection";
import {
	type ModelPriceEditing,
	ModelPricingSection,
} from "./components/ModelPricingSection";
import type { ConfigurationEditing } from "./configurationRequests";
import { getModelPricing } from "./modelPricing";

type LoadedModelPageProps = {
	state: "loaded";
	model: AIModel;
	organizationName: string;
	refetchError?: unknown;
	/** Omitted when the user can't change the organization price. */
	priceEditing?: ModelPriceEditing;
	/** Omitted when the user can't change Coder Agents configurations. */
	configurationEditing?: ConfigurationEditing;
	/** The configuration whose panel starts open. */
	openConfigurationId?: string;
};

/** The page states that don't show a model. */
export type ModelPageUnloadedState =
	| { state: "error"; error: unknown }
	| { state: "notFound" };

type ModelPageViewProps = ModelPageUnloadedState | LoadedModelPageProps;

/** A refetchError is shown above the last loaded model, which stays on screen. */
const ModelPageView: React.FC<ModelPageViewProps> = (props) => {
	if (props.state === "error") {
		return <ModelLoadError error={props.error} />;
	}

	if (props.state === "notFound") {
		return <NotFoundPage />;
	}

	return <LoadedModelPage {...props} />;
};

/** Warns before leaving while any section has unsaved edits. */
const LoadedModelPage: React.FC<LoadedModelPageProps> = ({
	model,
	organizationName,
	refetchError,
	priceEditing,
	configurationEditing,
	openConfigurationId,
}) => {
	// Keys of the sections with unsaved edits: "price" and each panel key.
	const [unsavedSections, setUnsavedSections] = useState<ReadonlySet<string>>(
		() => new Set(),
	);
	const setSectionUnsaved = (section: string, hasUnsavedChanges: boolean) =>
		setUnsavedSections((current) => {
			if (current.has(section) === hasUnsavedChanges) {
				return current;
			}
			const next = new Set(current);
			if (hasUnsavedChanges) {
				next.add(section);
			} else {
				next.delete(section);
			}
			return next;
		});
	const unsavedChanges = useUnsavedChangesPrompt(unsavedSections.size > 0);
	const title = aiModelDisplayName(model);
	const pricing = getModelPricing(model);

	return (
		<>
			<title>{pageTitle(title, "AI settings")}</title>
			<div className="flex flex-col gap-6">
				<ModelFormBackLink />
				{Boolean(refetchError) && <ErrorAlert error={refetchError} />}
				<div className="flex min-w-0 items-center gap-4">
					<Avatar
						variant="icon"
						size="lg"
						src={getProviderIcon(model.provider.type)}
					/>
					<SettingsHeaderTitle>
						<span className="block min-w-0 truncate">{title}</span>
					</SettingsHeaderTitle>
				</div>
				{pricing.kind === "unavailable" &&
					pricing.reason === "providerDeleted" && (
						<Alert severity="warning">
							<AlertTitle>Provider deleted</AlertTitle>
							<AlertDescription>
								The provider connected to this model has been deleted.
								{model.coder_agents_configurations.some(
									(configuration) => configuration.is_default,
								) &&
									" To delete the organization's default configuration, first set another default from the Coder Agents page."}
							</AlertDescription>
							{configurationEditing?.canUpdate && (
								<ConfigurationEditorLinks model={model} />
							)}
						</Alert>
					)}
				{pricing.kind === "unavailable" && pricing.reason === "retired" && (
					<Alert severity="info">
						<AlertTitle>Model retired</AlertTitle>
						<AlertDescription>
							This model is kept for history and can't be priced.
						</AlertDescription>
					</Alert>
				)}
				<ModelDetailsSection
					model={model}
					organizationName={organizationName}
				/>
				<ModelPricingSection
					pricing={pricing}
					priceEditing={priceEditing}
					onUnsavedChangesChange={(hasUnsavedChanges) =>
						setSectionUnsaved("price", hasUnsavedChanges)
					}
				/>
				<ModelConfigurationsSection
					model={model}
					modelUnavailable={pricing.kind === "unavailable"}
					editing={configurationEditing}
					openConfigurationId={openConfigurationId}
					onUnsavedChangesChange={setSectionUnsaved}
				/>
			</div>
			<UnsavedChangesDialog
				open={unsavedChanges.isOpen}
				onClose={unsavedChanges.onCancel}
				onConfirm={unsavedChanges.onConfirm}
			/>
		</>
	);
};

type ConfigurationEditorLinksProps = {
	model: AIModel;
};

/**
 * Links to each configuration's own editor, which can connect it to another
 * provider. The model page can't, because the model belongs to the deleted
 * provider.
 */
const ConfigurationEditorLinks: React.FC<ConfigurationEditorLinksProps> = ({
	model,
}) => {
	const { organization } = useOrganizationModels();
	const [searchParams] = useSearchParams();
	const configurations = model.coder_agents_configurations;
	if (configurations.length === 0) {
		return null;
	}
	// Keep the list's filters, but not the panel this page opened.
	const editorSearchParams = new URLSearchParams(searchParams);
	editorSearchParams.delete(CONFIGURATION_SEARCH_PARAM);
	return (
		<>
			<p className="m-0 mt-2">
				To connect a configuration to another provider, open it in the
				configuration editor:
			</p>
			<ul className="m-0 mt-1 list-disc pl-5">
				{configurations.map((configuration) => (
					<li key={configuration.id}>
						<Link asChild>
							<RouterLink
								to={organizationModelPath(
									organization,
									configuration.id,
									editorSearchParams,
								)}
							>
								{configuration.display_name || configuration.model}
							</RouterLink>
						</Link>
					</li>
				))}
			</ul>
		</>
	);
};

export default ModelPageView;
