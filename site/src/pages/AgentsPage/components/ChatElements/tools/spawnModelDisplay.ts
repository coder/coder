import type * as TypesGen from "#/api/typesGenerated";
import { ChatModelReasoningEffortNone } from "#/api/typesGenerated";
import { resolveReasoningEffort } from "../../../utils/reasoningEffort";

export type SpawnModelDisplay = {
	modelLabel?: string;
	effortLabel?: string;
};

export const resolveSpawnModelDisplay = ({
	models,
	modelId,
	reasoningEffort,
}: {
	models: readonly TypesGen.ChatModel[] | undefined;
	modelId?: string;
	reasoningEffort?: string;
}): SpawnModelDisplay => {
	const model = modelId
		? models?.find((model) => model.id === modelId)
		: undefined;
	if (!model) {
		return {};
	}

	const modelLabel = model.display_name.trim() || model.model.trim();
	// The tool result does not carry the level the sub-agent ran at, so the
	// card resolves the requested level the way the server does.
	const effort = resolveReasoningEffort(
		reasoningEffort,
		model.reasoning_efforts,
		model.default_reasoning_effort,
	);
	if (!effort || effort === ChatModelReasoningEffortNone) {
		return { modelLabel };
	}
	return { modelLabel, effortLabel: effort };
};
