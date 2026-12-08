import { useState } from "react";
import type { ChatMessage } from "#/api/typesGenerated";
import type { ModelSelectorOption } from "#/modules/aiModels/ModelSelector";
import { resolveModelOptionId } from "../utils/modelOptions";

/** Keeps edit choices separate from the next turn's model and Fast preference. */
export const useChatTurnOptions = ({
	draftModel,
	isEditing,
	editedMessage,
	modelOptions,
	lastModelConfigID,
	lastFastMode,
	onDraftModelChange,
}: {
	draftModel: string;
	isEditing: boolean;
	editedMessage: Pick<ChatMessage, "model_config_id" | "fast_mode"> | undefined;
	modelOptions: readonly ModelSelectorOption[];
	lastModelConfigID: string | undefined;
	lastFastMode: boolean | undefined;
	onDraftModelChange: (model: string) => void;
}) => {
	const [selectedEditModel, setSelectedEditModel] = useState("");
	const [draftFastSelection, setDraftFastSelection] = useState<{
		model: string;
		enabled: boolean;
	}>();
	const [editFastSelection, setEditFastSelection] = useState<{
		model: string;
		enabled: boolean;
	}>();

	// Edits default to the original row's choices. Unavailable models use
	// the draft fallback, but never carry Fast over to a different model.
	const model = isEditing
		? resolveModelOptionId(selectedEditModel, modelOptions) ||
			resolveModelOptionId(editedMessage?.model_config_id, modelOptions) ||
			draftModel
		: draftModel;
	const modelOption = modelOptions.find((option) => option.id === model);
	if (draftFastSelection && draftFastSelection.model !== draftModel) {
		setDraftFastSelection({ model: draftModel, enabled: false });
	}
	if (isEditing && editFastSelection && editFastSelection.model !== model) {
		setEditFastSelection({ model, enabled: false });
	}
	const fastSelection = isEditing ? editFastSelection : draftFastSelection;
	const inheritedFastMode = isEditing
		? model === editedMessage?.model_config_id &&
			editedMessage?.fast_mode === true
		: model === lastModelConfigID && lastFastMode === true;
	const fastMode = Boolean(
		modelOption?.fastModeAvailable &&
			(fastSelection
				? fastSelection.model === model && fastSelection.enabled
				: inheritedFastMode),
	);

	return {
		model,
		fastMode,
		isEditFastModeDirty: editFastSelection !== undefined,
		resetEditChoices: () => {
			setSelectedEditModel("");
			setEditFastSelection(undefined);
		},
		selectModel: (value: string) => {
			if (isEditing) {
				setSelectedEditModel(value);
				setEditFastSelection({ model: value, enabled: false });
			} else {
				onDraftModelChange(value);
				setDraftFastSelection({ model: value, enabled: false });
			}
		},
		selectFastMode: (value: boolean) => {
			if (isEditing) {
				setEditFastSelection({ model, enabled: value });
			} else {
				setDraftFastSelection({ model, enabled: value });
			}
		},
	};
};
