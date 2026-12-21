import type { FormikContextType } from "formik";
import { useEffect, useRef, useState } from "react";
import { reapplyKnownModelDefaults } from "./knownModels/applyKnownModelDefaults";
import {
	findKnownModelByCanonicalId,
	findKnownModelByExactAlias,
	searchKnownModels,
} from "./knownModels/catalog";
import type { KnownModel } from "./knownModels/types";
import type { ModelFormValues } from "./modelConfigFormLogic";

export type ModelIdentifierForm = Pick<
	FormikContextType<{ model: string }>,
	"values" | "setFieldValue" | "setFieldTouched"
>;

export type KnownModelDefaultsForm = Pick<
	FormikContextType<ModelFormValues>,
	"values" | "initialValues" | "setValues"
>;
export type ModelIdentifierOption = {
	model: string;
	displayName: string;
	contextLimit?: number;
	knownModel?: KnownModel;
};

const knownModelToOption = (knownModel: KnownModel): ModelIdentifierOption => ({
	model: knownModel.modelIdentifier,
	displayName: knownModel.displayName,
	contextLimit: knownModel.contextLimit,
	knownModel,
});
type KnownModelDefaults = {
	/** Says which known model's defaults were applied, or null. */
	feedback: string | null;
	/** Lets select and blur skip a repeat apply of the same model. */
	wasLastApplied: (modelIdentifier: string) => boolean;
	/** Sets the identifier and, with a defaults form, the known model's defaults. */
	apply: (knownModel: KnownModel) => void;
	/** Forgets the applied model, after the identifier leaves the catalog. */
	clear: () => void;
};

/**
 * Applies a known model's defaults to the form, and holds the feedback and
 * the last model applied.
 */
export const useKnownModelDefaults = (
	form: ModelIdentifierForm,
	knownModelDefaultsForm: KnownModelDefaultsForm | undefined,
	normalizedProvider: string,
): KnownModelDefaults => {
	const [initialFormValues] = useState(
		() => knownModelDefaultsForm?.initialValues,
	);
	const [feedback, setFeedback] = useState<string | null>(null);
	// Selecting and blurring can both observe the same canonical model. This
	// ref skips the repeat apply so feedback does not flicker or duplicate.
	const lastAppliedModelRef = useRef<string | null>(null);
	const appliedDefaultsRef = useRef<Record<string, unknown>>({});

	const apply = (knownModel: KnownModel) => {
		if (knownModel.provider !== normalizedProvider) {
			return;
		}
		lastAppliedModelRef.current = knownModel.modelIdentifier;
		if (!knownModelDefaultsForm || !initialFormValues) {
			void form.setFieldValue("model", knownModel.modelIdentifier);
			setFeedback(null);
			return;
		}

		const result = reapplyKnownModelDefaults({
			values: {
				...knownModelDefaultsForm.values,
				model: knownModel.modelIdentifier,
			},
			initialValues: initialFormValues,
			provider: normalizedProvider,
			knownModel,
			appliedDefaults: appliedDefaultsRef.current,
		});
		void knownModelDefaultsForm.setValues(result.values);
		appliedDefaultsRef.current = result.appliedDefaults;
		setFeedback(
			result.appliedFields.length > 0
				? `Defaults applied from ${knownModel.displayName}. Review and adjust before saving.`
				: null,
		);
	};

	return {
		feedback,
		wasLastApplied: (modelIdentifier) =>
			lastAppliedModelRef.current === modelIdentifier,
		apply,
		clear: () => {
			setFeedback(null);
			lastAppliedModelRef.current = null;
		},
	};
};

type KnownModelSearchOptions = {
	form: ModelIdentifierForm;
	normalizedProvider: string;
	/**
	 * False when the field is a plain input, so the wrapper handlers and the
	 * Escape listener aren't attached.
	 */
	enabled: boolean;
	defaults: KnownModelDefaults;
};

export type KnownModelSearch = ReturnType<typeof useKnownModelSearch>;

/**
 * The catalog search behind the identifier's autocomplete: what the admin
 * typed, which known models match, and what closing the list commits.
 */
export const useKnownModelSearch = ({
	form,
	normalizedProvider,
	enabled,
	defaults,
}: KnownModelSearchOptions) => {
	const [open, setOpen] = useState(false);
	const [searchValue, setSearchValue] = useState("");
	// Mirror of `open` for synchronous reads from blur handlers; React state may not have committed when Radix shifts focus on open.
	const openRef = useRef(false);
	const searchValueRef = useRef("");
	const searchDirtyRef = useRef(false);
	const justSelectedRef = useRef(false);
	const closeIntentRef = useRef<"escape" | null>(null);

	const currentModel = String(form.values.model ?? "");
	const inputValue = open ? searchValue : currentModel;
	const options = searchKnownModels(normalizedProvider, inputValue).map(
		knownModelToOption,
	);

	useEffect(() => {
		if (!enabled || !open) {
			return;
		}

		// Radix closes the popover from a document capture listener, before
		// React's handlers run, so the Escape intent is recorded on window.
		const markEscapeCloseIntent = (event: globalThis.KeyboardEvent) => {
			if (event.key === "Escape") {
				closeIntentRef.current = "escape";
			}
		};

		window.addEventListener("keydown", markEscapeCloseIntent, true);
		return () => {
			window.removeEventListener("keydown", markEscapeCloseIntent, true);
		};
	}, [open, enabled]);

	const markTouched = () => {
		void form.setFieldTouched("model", true);
	};

	const setSearchSnapshot = (value: string) => {
		setSearchValue(value);
		searchValueRef.current = value;
	};

	const clearSearchSnapshot = () => {
		setSearchSnapshot("");
		searchDirtyRef.current = false;
	};

	const markEscapeIntent = () => {
		closeIntentRef.current = "escape";
	};

	const applyDefaultsOnExactCanonicalModel = () => {
		const found = findKnownModelByCanonicalId(normalizedProvider, currentModel);
		if (!found || defaults.wasLastApplied(found.modelIdentifier)) {
			return;
		}

		// Exact canonical-id blur is safe because the submitted value already
		// matches the catalog id. Aliases stay free text and do not apply defaults.
		defaults.apply(found);
	};

	// Commits what the admin typed when the list closes. An exact alias keeps
	// the current value instead of writing what was typed.
	const commitTypedModel = (typed: string) => {
		const exactKnownModel = findKnownModelByCanonicalId(
			normalizedProvider,
			typed,
		);
		if (exactKnownModel) {
			if (!defaults.wasLastApplied(exactKnownModel.modelIdentifier)) {
				defaults.apply(exactKnownModel);
			}
			return;
		}
		if (findKnownModelByExactAlias(normalizedProvider, typed)) {
			return;
		}
		void form.setFieldValue("model", typed);
		defaults.clear();
	};

	const onChange = (option: ModelIdentifierOption | null) => {
		if (!option) {
			void form.setFieldValue("model", "");
			setSearchSnapshot("");
			defaults.clear();
			return;
		}

		if (!option.knownModel) {
			void form.setFieldValue("model", option.model);
			defaults.clear();
			return;
		}

		justSelectedRef.current = true;
		setSearchSnapshot(option.knownModel.modelIdentifier);
		defaults.apply(option.knownModel);
	};

	const onInputChange = (value: string) => {
		setSearchSnapshot(value);
		searchDirtyRef.current = true;
	};

	const onOpenChange = (nextOpen: boolean) => {
		if (nextOpen) {
			openRef.current = true;
			setSearchSnapshot(currentModel);
			searchDirtyRef.current = false;
			closeIntentRef.current = null;
			setOpen(true);
			return;
		}

		openRef.current = false;
		setOpen(false);

		const justSelected = justSelectedRef.current;
		const closeIntent = closeIntentRef.current;
		justSelectedRef.current = false;
		closeIntentRef.current = null;
		const typed = searchValueRef.current;

		// A selection already wrote the canonical model via onChange; mark
		// touched so validation reflects the committed value.
		if (justSelected) {
			markTouched();
			clearSearchSnapshot();
			return;
		}

		// Escape and open-then-close-without-typing must leave validation
		// untouched. Marking touched here would surface "Model ID is required."
		// for an admin who clicked the field, changed their mind, and clicked
		// off without ever attempting to commit a value.
		if (closeIntent === "escape" || !searchDirtyRef.current) {
			clearSearchSnapshot();
			return;
		}

		// All remaining paths commit a value, so mark touched to surface validation.
		markTouched();
		commitTypedModel(typed);
		clearSearchSnapshot();
	};

	const onBlur = (event: React.FocusEvent<HTMLDivElement>) => {
		const relatedTarget = event.relatedTarget;
		if (
			relatedTarget instanceof Node &&
			event.currentTarget.contains(relatedTarget)
		) {
			return;
		}
		// Popover is rendered, so let Radix handle the close.
		if (openRef.current && options.length > 0) {
			return;
		}
		// Popover is auto-hidden with no matches, but isOpen is still true.
		// Treat blur as close intent so close logic can commit or restore.
		if (openRef.current) {
			onOpenChange(false);
			return;
		}
		// Only mark touched once a value is in play. An empty currentModel
		// here means the user left the wrapper without committing anything,
		// so leave validation untouched (Formik flips touched on submit).
		if (currentModel !== "") {
			markTouched();
		}
		applyDefaultsOnExactCanonicalModel();
	};

	const onKeyDownCapture = (event: React.KeyboardEvent<HTMLDivElement>) => {
		if (event.key === "Escape") {
			markEscapeIntent();
		}
	};

	return {
		open,
		inputValue,
		options,
		selectedOption: selectedModelOption(normalizedProvider, currentModel),
		onChange,
		onInputChange,
		onOpenChange,
		onEscapeKeyDown: markEscapeIntent,
		/** Empty when the field is a plain input. */
		wrapperProps: enabled ? { onBlur, onKeyDownCapture } : {},
	};
};

const selectedModelOption = (
	normalizedProvider: string,
	currentModel: string,
): ModelIdentifierOption | null => {
	const knownModel = findKnownModelByCanonicalId(
		normalizedProvider,
		currentModel,
	);
	if (knownModel) {
		return knownModelToOption(knownModel);
	}
	return currentModel
		? { model: currentModel, displayName: currentModel }
		: null;
};
