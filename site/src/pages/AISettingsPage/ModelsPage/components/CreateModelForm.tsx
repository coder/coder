import { useFormik } from "formik";
import { useQuery } from "react-query";
import { Link as RouterLink } from "react-router";
import { aiModelLookup } from "#/api/queries/aiModels";
import type * as TypesGen from "#/api/typesGenerated";
import { Button } from "#/components/Button/Button";
import { UnsavedChangesDialog } from "#/components/Dialog/UnsavedChangesDialog/UnsavedChangesDialog";
import { Separator } from "#/components/Separator/Separator";
import { Spinner } from "#/components/Spinner/Spinner";
import { useDebouncedValue } from "#/hooks/debounce";
import { useUnsavedChangesPrompt } from "#/hooks/useUnsavedChangesPrompt";
import type { ProviderState } from "#/modules/aiModels/providerStates";
import {
	organizationModelPath,
	useOrganizationModels,
	useOrganizationModelsPath,
} from "../organizationModels";
import { CoderAgentsConfigurationList } from "./CoderAgentsConfigurationList";
import {
	buildCreateAIModelRequest,
	type CreateModelFormValues,
	configurationFieldErrors,
	createModelValidationSchema,
	initialCreateModelFormValues,
	newConfiguration,
} from "./createModelFormLogic";
import {
	type ExistingModelNotice,
	ModelDetailsSection,
} from "./ModelDetailsSection";
import { addModelTitle } from "./ModelForm";
import { ModelFormHeader } from "./ModelFormHeader";
import { OrgPriceFields } from "./OrgPriceFields";

const lookupDebounceMs = 300;

/** Says where the model already exists, or returns undefined when it's new. */
const existingModelNoticeFor = (
	organization: TypesGen.Organization,
	aiModel: TypesGen.AIModel | undefined,
	chatModel: TypesGen.ChatModel | undefined,
): ExistingModelNotice | undefined => {
	if (aiModel) {
		return {
			message: `This model already exists in ${organization.display_name || organization.name}.`,
			href: organizationModelPath(organization, aiModel.id),
		};
	}
	if (chatModel) {
		return {
			message:
				"Coder Agents already uses this model. Configure it on the model page.",
			href: organizationModelPath(organization, chatModel.id),
		};
	}
	return undefined;
};

type CreateModelFormProps = {
	providerStates: readonly ProviderState[];
	selectedProviderState: ProviderState;
	onProviderChange: (providerKey: string) => void;
	/** The organization's Coder Agents configurations. */
	chatModels: readonly TypesGen.ChatModel[];
	canAddConfigurations: boolean;
	isSaving: boolean;
	onCreate: (req: TypesGen.CreateAIModelRequest) => Promise<void>;
};

/**
 * Creates an AI Governance model, its organization price and its Coder
 * Agents configurations in one save.
 */
export const CreateModelForm: React.FC<CreateModelFormProps> = ({
	providerStates,
	selectedProviderState,
	onProviderChange,
	chatModels,
	canAddConfigurations,
	isSaving,
	onCreate,
}) => {
	const { organization } = useOrganizationModels();
	const modelsPath = useOrganizationModelsPath();
	const providerId = selectedProviderState.providerDescriptor.id;
	const providerType = selectedProviderState.provider;

	const form = useFormik<CreateModelFormValues>({
		initialValues: initialCreateModelFormValues,
		validationSchema: createModelValidationSchema,
		onSubmit: async (values) => {
			const hasConfigErrors = configurationFieldErrors(
				providerType,
				values.configurations,
			).some((errors) => Object.keys(errors).length > 0);
			if (hasConfigErrors) return;
			await onCreate(
				buildCreateAIModelRequest(values, { providerId, providerType }),
			);
		},
	});
	const unsavedChanges = useUnsavedChangesPrompt(
		form.dirty && !form.isSubmitting,
	);

	const model = form.values.model.trim();
	const debouncedModel = useDebouncedValue(model, lookupDebounceMs);
	const lookupQuery = useQuery({
		...aiModelLookup(organization.id, providerId, debouncedModel),
		enabled: debouncedModel !== "",
	});
	const existingModelNotice = existingModelNoticeFor(
		organization,
		debouncedModel === model ? lookupQuery.data?.at(0) : undefined,
		chatModels.find(
			(chatModel) =>
				model !== "" &&
				chatModel.ai_provider_id === providerId &&
				chatModel.model === model,
		),
	);
	const fieldErrors = configurationFieldErrors(
		providerType,
		form.values.configurations,
	);

	return (
		<>
			<ModelFormHeader
				title={addModelTitle(selectedProviderState.label)}
				selectedProviderState={selectedProviderState}
				isEditing={false}
				isSaving={isSaving}
				enabledToggleDisabled
				onRequestDelete={() => {}}
			/>
			<div className="rounded-lg border p-6 mt-6">
				<form
					onSubmit={form.handleSubmit}
					spellCheck={false}
					autoComplete="off"
					className="flex flex-col gap-6"
				>
					<ModelDetailsSection
						form={form}
						providerStates={providerStates}
						selectedProviderState={selectedProviderState}
						onProviderChange={onProviderChange}
						existingModelNotice={existingModelNotice}
						disabled={isSaving}
					/>
					<OrgPriceFields form={form} disabled={isSaving} />
					<Separator />
					<CoderAgentsConfigurationList
						form={form}
						provider={providerType}
						fieldErrors={fieldErrors}
						disabled={isSaving}
						canAdd={canAddConfigurations}
						onAdd={() =>
							void form.setFieldValue("configurations", [
								...form.values.configurations,
								newConfiguration(providerType, form.values.model),
							])
						}
					/>
					<div className="flex items-center justify-end gap-3">
						<Button asChild variant="outline">
							<RouterLink to={modelsPath}>Cancel</RouterLink>
						</Button>
						<Button
							type="submit"
							disabled={isSaving || existingModelNotice !== undefined}
						>
							{isSaving && <Spinner loading />}
							Create model
						</Button>
					</div>
				</form>
			</div>
			<UnsavedChangesDialog
				open={unsavedChanges.isOpen}
				onClose={unsavedChanges.onCancel}
				onConfirm={unsavedChanges.onConfirm}
			/>
		</>
	);
};
