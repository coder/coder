import type { AIModel } from "#/api/typesGenerated";
import { Alert, AlertDescription, AlertTitle } from "#/components/Alert/Alert";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Avatar } from "#/components/Avatar/Avatar";
import { SettingsHeaderTitle } from "#/components/SettingsHeader/SettingsHeader";
import { getProviderIcon } from "#/modules/aiModels/ProviderIcon";
import NotFoundPage from "#/pages/NotFoundPage/NotFoundPage";
import { pageTitle } from "#/utils/page";
import { ModelFormBackLink } from "../components/ModelFormHeader";
import type { ConfigurationEditing } from "./components/ModelConfigurationPanel";
import { ModelConfigurationsSection } from "./components/ModelConfigurationsSection";
import { ModelDetailsSection } from "./components/ModelDetailsSection";
import {
	type ModelPriceEditing,
	ModelPricingSection,
} from "./components/ModelPricingSection";
import { getModelPricing } from "./modelPricing";

type ModelPageViewProps =
	| { state: "error"; error: unknown }
	| { state: "notFound" }
	| {
			state: "loaded";
			model: AIModel;
			organizationName: string;
			refetchError?: unknown;
			/** Omitted when the user can't change the organization price. */
			priceEditing?: ModelPriceEditing;
			/** Omitted when the user can't change Coder Agents configurations. */
			configurationEditing?: ConfigurationEditing;
	  };

/** A refetchError is shown above the last loaded model, which stays on screen. */
const ModelPageView: React.FC<ModelPageViewProps> = (props) => {
	if (props.state === "error") {
		return (
			<div className="flex flex-col items-start gap-4">
				<ModelFormBackLink />
				<ErrorAlert error={props.error} />
			</div>
		);
	}

	if (props.state === "notFound") {
		return <NotFoundPage />;
	}

	const {
		model,
		organizationName,
		refetchError,
		priceEditing,
		configurationEditing,
	} = props;
	const title = model.display_name || model.model;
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
							</AlertDescription>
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
				<ModelPricingSection pricing={pricing} priceEditing={priceEditing} />
				<ModelConfigurationsSection
					model={model}
					modelUnavailable={pricing.kind === "unavailable"}
					editing={configurationEditing}
				/>
			</div>
		</>
	);
};

export default ModelPageView;
