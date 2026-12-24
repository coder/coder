import type { FormikContextType } from "formik";
import { useFormik } from "formik";
import { useQuery } from "react-query";
import { Link as RouterLink } from "react-router";
import { aiModelLookup } from "#/api/queries/aiProviders";
import type * as TypesGen from "#/api/typesGenerated";
import { Button } from "#/components/Button/Button";
import { UnsavedChangesDialog } from "#/components/Dialog/UnsavedChangesDialog/UnsavedChangesDialog";
import { Separator } from "#/components/Separator/Separator";
import { Spinner } from "#/components/Spinner/Spinner";
import { useDebouncedValue } from "#/hooks/debounce";
import { useUnsavedChangesPrompt } from "#/hooks/useUnsavedChangesPrompt";
import { buildInitialModelFormValues } from "#/modules/aiModels/modelConfigFormLogic";
import {
	canManageProviderModels,
	type ProviderState,
} from "#/modules/aiModels/providerStates";
import type {
	KnownModelDefaultsForm,
	ModelIdentifierForm,
} from "#/modules/aiModels/useKnownModelSearch";
import {
	organizationAIModelPath,
	useOrganizationModels,
	useOrganizationModelsPath,
} from "../organizationModels";
import { CoderAgentsConfigurationList } from "./CoderAgentsConfigurationList";
import {
	CreateModelDetailsFields,
	type ExistingModelNotice,
} from "./CreateModelDetailsFields";
import {
	applyModelDefaults,
	buildCreateAIModelRequest,
	type CreateModelFormAccess,
	type CreateModelFormValues,
	configurationFieldErrors,
	createModelValidationSchema,
	initialCreateModelFormValues,
	newConfiguration,
	withoutHiddenValues,
} from "./createModelFormLogic";
import { addModelTitle } from "./ModelForm";
import { ModelFormHeader } from "./ModelFormHeader";
import { OrgPriceFields } from "./OrgPriceFields";

const lookupDebounceMs = 300;

const blankModelFormValues = buildInitialModelFormValues();

/** Says where the model already exists, or returns undefined when it's new. */
const existingModelNoticeFor = (
	organization: TypesGen.Organization,
	aiModel: TypesGen.AIModel | undefined,
): ExistingModelNotice | undefined =>
	aiModel && {
		message: `This model already exists in ${organization.display_name || organization.name}.`,
		href: organizationAIModelPath(organization, aiModel.id),
	};

/**
 * Lets the identifier field fill the model's display name and every card
 * with a known model's defaults when the admin picks one, as `ModelForm` does.
 * The form tracks which values still hold defaults itself, because the field
 * forgets them when a provider switch remounts it.
 */
const knownModelDefaultsFormFor = (
	form: FormikContextType<CreateModelFormValues>,
	providerType: string,
): KnownModelDefaultsForm => {
	const values = { ...blankModelFormValues, model: form.values.model };
	return {
		values,
		initialValues: blankModelFormValues,
		setValues: async (update) => {
			const { model } = typeof update === "function" ? update(values) : update;
			await form.setValues(
				applyModelDefaults(form.values, providerType, model),
			);
		},
	};
};

/**
 * Lets the identifier field commit an identifier outside the catalog, and
 * clears the defaults an earlier known model wrote when it does.
 */
const identifierFormFor = (
	form: FormikContextType<CreateModelFormValues>,
	providerType: string,
): ModelIdentifierForm => ({
	values: form.values,
	setFieldTouched: form.setFieldTouched,
	setFieldValue: async (field, value) => {
		if (field !== "model") {
			await form.setFieldValue(field, value);
			return;
		}
		await form.setValues(
			applyModelDefaults(form.values, providerType, String(value)),
		);
	},
});

/**
 * Refills the display name and every card for the provider the admin
 * switched to, so nothing keeps the previous provider's known-model defaults.
 */
const applyProviderDefaults = (
	form: FormikContextType<CreateModelFormValues>,
	providerStates: readonly ProviderState[],
	providerKey: string,
) => {
	const provider = providerStates.find(
		(ps) => ps.key === providerKey,
	)?.provider;
	if (provider === undefined) {
		return;
	}
	void form.setValues(
		applyModelDefaults(form.values, provider, form.values.model),
	);
};

/** Says whether a Coder Agents configuration already uses the model. */
const matchesChatModel = (
	chatModels: readonly TypesGen.ChatModel[],
	providerId: string,
	model: string,
): boolean =>
	model !== "" &&
	chatModels.some(
		(chatModel) =>
			chatModel.ai_provider_id === providerId && chatModel.model === model,
	);

/**
 * Looks up the model in the organization after the admin stops typing. A
 * Coder Agents configuration always has an AI Governance model, so a match
 * means the lookup will find it, and saving waits for the lookup.
 */
const useExistingModelLookup = (
	organization: TypesGen.Organization,
	providerId: string,
	model: string,
	chatModels: readonly TypesGen.ChatModel[],
) => {
	const debouncedModel = useDebouncedValue(model, lookupDebounceMs);
	const lookupQuery = useQuery({
		...aiModelLookup(organization.id, providerId, debouncedModel),
		enabled: debouncedModel !== "",
	});
	const settled = debouncedModel === model;
	return {
		existingModelNotice: existingModelNoticeFor(
			organization,
			settled ? lookupQuery.data?.at(0) : undefined,
		),
		awaitingLookup:
			matchesChatModel(chatModels, providerId, model) &&
			(!settled || !lookupQuery.isSuccess),
	};
};

/**
 * Says whether saving must wait: the model exists, the lookup for a model
 * Coder Agents already uses hasn't returned, or a card sits on a provider
 * without a usable API key.
 */
const saveBlocked = ({
	existingModelNotice,
	awaitingLookup,
	providerHasKey,
	configurationCount,
}: {
	existingModelNotice: ExistingModelNotice | undefined;
	awaitingLookup: boolean;
	providerHasKey: boolean;
	configurationCount: number;
}): boolean =>
	existingModelNotice !== undefined ||
	awaitingLookup ||
	(!providerHasKey && configurationCount > 0);

/**
 * Says why "Add configuration" is hidden, or returns undefined when it shows.
 */
const cannotAddConfigurationReason = (
	canAddConfigurations: boolean,
	providerHasKey: boolean,
): string | undefined => {
	if (!canAddConfigurations) {
		return "You can't create Coder Agents configurations in this organization.";
	}
	if (!providerHasKey) {
		return "Set an API key for this provider before adding Coder Agents configurations.";
	}
	return undefined;
};

type CreateModelFormProps = {
	providerStates: readonly ProviderState[];
	selectedProviderState: ProviderState;
	onProviderChange: (providerKey: string) => void;
	/** The organization's Coder Agents configurations. */
	chatModels: readonly TypesGen.ChatModel[];
	/** The sections that the user's permissions show. */
	access: CreateModelFormAccess;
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
	access,
	isSaving,
	onCreate,
}) => {
	const { organization } = useOrganizationModels();
	const modelsPath = useOrganizationModelsPath();
	const providerId = selectedProviderState.providerDescriptor.id;
	const providerType = selectedProviderState.provider;

	const form = useFormik<CreateModelFormValues>({
		initialValues: initialCreateModelFormValues,
		validationSchema: createModelValidationSchema(access),
		onSubmit: async (values) => {
			// A switch to an organization that hides a section keeps its values,
			// so leave them out here.
			const req = buildCreateAIModelRequest(
				withoutHiddenValues(values, access),
				{
					providerId,
					providerType,
				},
			);
			if (req) {
				await onCreate(req);
			}
		},
	});
	const unsavedChanges = useUnsavedChangesPrompt(
		form.dirty && !form.isSubmitting,
	);

	const model = form.values.model.trim();
	const { existingModelNotice, awaitingLookup } = useExistingModelLookup(
		organization,
		providerId,
		model,
		chatModels,
	);
	const providerHasKey = canManageProviderModels(selectedProviderState);
	const { configurations } = withoutHiddenValues(form.values, access);
	const fieldErrors = configurationFieldErrors(providerType, configurations);
	const cannotAddReason = cannotAddConfigurationReason(
		access.canAddConfigurations,
		providerHasKey,
	);
	const priceFields = access.canSetPrice && (
		<OrgPriceFields form={form} disabled={isSaving} />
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
					<CreateModelDetailsFields
						form={form}
						providerStates={providerStates}
						selectedProviderState={selectedProviderState}
						onProviderChange={(providerKey) => {
							applyProviderDefaults(form, providerStates, providerKey);
							onProviderChange(providerKey);
						}}
						identifierForm={identifierFormFor(form, providerType)}
						knownModelDefaultsForm={knownModelDefaultsFormFor(
							form,
							providerType,
						)}
						existingModelNotice={existingModelNotice}
						disabled={isSaving}
					/>
					{priceFields}
					<Separator />
					<CoderAgentsConfigurationList
						form={form}
						configurations={configurations}
						provider={providerType}
						fieldErrors={fieldErrors}
						disabled={isSaving}
						cannotAddReason={cannotAddReason}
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
							disabled={
								isSaving ||
								saveBlocked({
									existingModelNotice,
									awaitingLookup,
									providerHasKey,
									configurationCount: configurations.length,
								})
							}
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
