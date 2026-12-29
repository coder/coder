import { cn } from "cn";
import { CheckIcon } from "lucide-react";
import { Autocomplete } from "#/components/Autocomplete/Autocomplete";
import { Input } from "#/components/Input/Input";
import { Label } from "#/components/Label/Label";
import { normalizeProvider } from "#/modules/aiModels/helpers";
import type { FormHelpers } from "#/utils/formUtils";
import {
	formatContextBadge,
	getKnownModelsForProvider,
} from "./knownModels/catalog";
import {
	type KnownModelDefaultsForm,
	type KnownModelSearch,
	type ModelIdentifierForm,
	type ModelIdentifierOption,
	useKnownModelDefaults,
	useKnownModelSearch,
} from "./useKnownModelSearch";

type ModelFormMode = "add" | "edit" | "duplicate";

type ModelIdentifierFieldProps = {
	form: ModelIdentifierForm;
	/**
	 * Receives the known model's defaults, such as display name and context
	 * limit, when the admin picks a known model. Without it, picking a known
	 * model sets only the identifier. Read on mount, so pass it from the
	 * first render.
	 */
	knownModelDefaultsForm?: KnownModelDefaultsForm;
	modelField: FormHelpers;
	mode: ModelFormMode;
	selectedProvider: string | null;
	disabled: boolean;
	controlClassName?: string;
	/** Where the help text sits relative to the input. Defaults to above. */
	descriptionPosition?: "above" | "below";
};
/**
 * The model identifier input. When adding a model, it also offers a
 * searchable list of the selected provider's known models.
 */
export const ModelIdentifierField: React.FC<ModelIdentifierFieldProps> = (
	props,
) => (
	// Search, feedback and applied defaults belong to one provider's catalog,
	// so changing the provider starts the field over.
	<ProviderModelIdentifierField
		key={normalizeProvider(props.selectedProvider ?? "")}
		{...props}
	/>
);

const ProviderModelIdentifierField: React.FC<ModelIdentifierFieldProps> = ({
	form,
	knownModelDefaultsForm,
	modelField,
	mode,
	selectedProvider,
	disabled,
	controlClassName,
	descriptionPosition = "above",
}) => {
	const normalizedProvider = normalizeProvider(selectedProvider ?? "");
	const usesKnownModelCatalog =
		mode === "add" && getKnownModelsForProvider(normalizedProvider).length > 0;
	const defaults = useKnownModelDefaults(
		form,
		knownModelDefaultsForm,
		normalizedProvider,
	);
	const search = useKnownModelSearch({
		form,
		normalizedProvider,
		enabled: usesKnownModelCatalog,
		defaults,
	});
	const hasError = Boolean(modelField.error);
	const errorId = hasError ? `${modelField.id}-error` : undefined;
	const controlProps = {
		id: modelField.id,
		className: cn(
			"placeholder:text-content-disabled",
			controlClassName,
			hasError && "border-content-destructive",
		),
		placeholder: "e.g. gpt-5, claude-sonnet-4-5",
		disabled,
	};
	const description = (
		<p className="m-0 text-xs text-content-secondary">
			The model identifier sent to the provider API.
		</p>
	);

	return (
		<div className="grid gap-1.5" {...search.wrapperProps}>
			<Label
				htmlFor={modelField.id}
				className="flex items-center gap-1 leading-6 text-content-primary"
			>
				Model identifier{" "}
				<span className="text-xs font-bold text-content-destructive">*</span>
			</Label>
			{descriptionPosition === "above" && description}
			{usesKnownModelCatalog ? (
				<KnownModelAutocomplete
					{...controlProps}
					search={search}
					hasError={hasError}
					errorId={errorId}
				/>
			) : (
				<Input
					{...controlProps}
					name={modelField.name}
					value={modelField.value}
					onChange={modelField.onChange}
					onBlur={modelField.onBlur}
					aria-invalid={hasError}
					aria-describedby={errorId}
				/>
			)}
			{descriptionPosition === "below" && description}
			{hasError && (
				<p id={errorId} className="m-0 text-xs text-content-destructive">
					{modelField.helperText}
				</p>
			)}
			{defaults.feedback && (
				<p
					className="m-0 text-xs text-content-secondary"
					role="status"
					aria-live="polite"
				>
					{defaults.feedback}
				</p>
			)}
		</div>
	);
};
type KnownModelAutocompleteProps = {
	id: string;
	className: string;
	placeholder: string;
	disabled: boolean;
	search: KnownModelSearch;
	hasError: boolean;
	errorId: string | undefined;
};

const KnownModelAutocomplete: React.FC<KnownModelAutocompleteProps> = ({
	search,
	hasError,
	errorId,
	...controlProps
}) => (
	// Required field; off-catalog typing is the supported clear or replace path.
	<Autocomplete
		{...controlProps}
		clearable={false}
		value={search.selectedOption}
		onChange={search.onChange}
		options={search.options}
		getOptionValue={(option) => option.model}
		getOptionLabel={(option) => option.model}
		isOptionEqualToValue={(option, value) => option.model === value.model}
		renderOption={(option, isSelected) => (
			<KnownModelOption option={option} isSelected={isSelected} />
		)}
		open={search.open}
		onOpenChange={search.onOpenChange}
		inputValue={search.inputValue}
		onInputChange={search.onInputChange}
		onEscapeKeyDown={search.onEscapeKeyDown}
		inlineSearch
		onEnterEmpty={() => search.onOpenChange(false)}
		triggerAriaInvalid={hasError}
		triggerAriaDescribedBy={errorId}
	/>
);

type KnownModelOptionProps = {
	option: ModelIdentifierOption;
	isSelected: boolean;
};

const KnownModelOption: React.FC<KnownModelOptionProps> = ({
	option,
	isSelected,
}) => (
	<div className="flex w-full min-w-0 items-center justify-between gap-3">
		<div className="min-w-0">
			<div className="truncate text-sm text-content-primary">
				{option.displayName}
			</div>
			<div className="truncate text-xs text-content-secondary">
				{option.model}
			</div>
		</div>
		<div className="flex shrink-0 items-center gap-2 text-xs text-content-secondary">
			{option.contextLimit !== undefined && (
				<span>{formatContextBadge(option.contextLimit)}</span>
			)}
			{isSelected && <CheckIcon className="size-4 shrink-0" />}
		</div>
	</div>
);
