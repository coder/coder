import { PlusIcon } from "lucide-react";
import { useRef, useState } from "react";
import type { AIModel, ChatModel } from "#/api/typesGenerated";
import { Button } from "#/components/Button/Button";
import { SettingsSection } from "#/pages/AISettingsPage/components/SettingsSection";
import { ChatModelSharingDialog } from "../../components/ChatModelSharingDialog";
import {
	type ConfigurationFormValues,
	configurationFormValues,
} from "../configurationRequests";
import {
	type ConfigurationEditing,
	ModelConfigurationPanel,
} from "./ModelConfigurationPanel";

type ModelConfigurationsSectionProps = {
	model: AIModel;
	/** The provider is deleted or the model is retired. */
	modelUnavailable: boolean;
	/** Omitted when the user can't change Coder Agents configurations. */
	editing?: ConfigurationEditing;
	/** Called when a panel, keyed by its panel key, gains or loses unsaved edits. */
	onUnsavedChangesChange?: (
		panelKey: string,
		hasUnsavedChanges: boolean,
	) => void;
};

type Draft = { key: string; initialValues: ConfigurationFormValues };

/** Lists every configuration that uses the model, disabled ones included. */
export const ModelConfigurationsSection: React.FC<
	ModelConfigurationsSectionProps
> = ({ model, modelUnavailable, editing, onUnsavedChangesChange }) => {
	const [drafts, setDrafts] = useState<readonly Draft[]>([]);
	const nextDraftNumber = useRef(1);
	const [sharingConfiguration, setSharingConfiguration] = useState<ChatModel>();
	const configurations = model.coder_agents_configurations;

	const addDraft = (initialValues: ConfigurationFormValues) => {
		const key = `new-${nextDraftNumber.current}`;
		nextDraftNumber.current += 1;
		setDrafts((current) => [...current, { key, initialValues }]);
	};
	const removeDraft = (key: string) =>
		setDrafts((current) => current.filter((draft) => draft.key !== key));

	return (
		<SettingsSection
			title="Coder Agents configurations"
			description="Coder Agents configurations that use this model."
			actions={
				editing?.canCreate &&
				!modelUnavailable && (
					<Button
						variant="outline"
						type="button"
						onClick={() => addDraft(configurationFormValues())}
					>
						<PlusIcon />
						Add configuration
					</Button>
				)
			}
		>
			{configurations.length === 0 && drafts.length === 0 ? (
				<p className="m-0 text-sm text-content-secondary">
					No Coder Agents configurations use this model.
				</p>
			) : (
				<div className="flex flex-col gap-2">
					{configurations.map((configuration) => (
						<ModelConfigurationPanel
							key={configuration.id}
							panelKey={configuration.id}
							model={model}
							configuration={configuration}
							initialValues={configurationFormValues(configuration)}
							modelUnavailable={modelUnavailable}
							editing={editing}
							defaultOpen={false}
							onDuplicate={addDraft}
							onManagePermissions={() => setSharingConfiguration(configuration)}
							onUnsavedChangesChange={(hasUnsavedChanges) =>
								onUnsavedChangesChange?.(configuration.id, hasUnsavedChanges)
							}
						/>
					))}
					{drafts.map((draft) => (
						<ModelConfigurationPanel
							key={draft.key}
							panelKey={draft.key}
							model={model}
							initialValues={draft.initialValues}
							modelUnavailable={modelUnavailable}
							editing={editing}
							defaultOpen
							onDiscard={() => removeDraft(draft.key)}
							onUnsavedChangesChange={(hasUnsavedChanges) =>
								onUnsavedChangesChange?.(draft.key, hasUnsavedChanges)
							}
						/>
					))}
				</div>
			)}
			{sharingConfiguration && (
				<ChatModelSharingDialog
					open
					onOpenChange={(open) => !open && setSharingConfiguration(undefined)}
					organizationId={model.organization_id}
					modelId={sharingConfiguration.id}
					modelName={
						sharingConfiguration.display_name || sharingConfiguration.model
					}
				/>
			)}
		</SettingsSection>
	);
};
