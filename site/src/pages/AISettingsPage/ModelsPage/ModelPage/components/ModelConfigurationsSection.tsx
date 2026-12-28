import { PlusIcon } from "lucide-react";
import { useRef, useState } from "react";
import type { AIModel, ChatModel } from "#/api/typesGenerated";
import { Button } from "#/components/Button/Button";
import { SettingsSection } from "#/pages/AISettingsPage/components/SettingsSection";
import { ChatModelSharingDialog } from "../../components/ChatModelSharingDialog";
import {
	type ConfigurationEditing,
	type ConfigurationFormValues,
	configurationFormValues,
} from "../configurationRequests";
import { ModelConfigurationPanel } from "./ModelConfigurationPanel";

type ModelConfigurationsSectionProps = {
	model: AIModel;
	/** The provider is deleted or the model is retired. */
	modelUnavailable: boolean;
	/** Omitted when the user can't change Coder Agents configurations. */
	editing?: ConfigurationEditing;
	/** The configuration whose panel starts open. */
	openConfigurationId?: string;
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
> = ({
	model,
	modelUnavailable,
	editing,
	openConfigurationId,
	onUnsavedChangesChange,
}) => {
	const [drafts, setDrafts] = useState<readonly Draft[]>([]);
	const nextDraftNumber = useRef(1);
	const [sharingConfiguration, setSharingConfiguration] = useState<ChatModel>();
	const configurations = model.coder_agents_configurations;

	const addDraft = (initialValues: ConfigurationFormValues) => {
		const key = `new-${nextDraftNumber.current}`;
		nextDraftNumber.current += 1;
		setDrafts((current) => [...current, { key, initialValues }]);
	};
	const addButtonRef = useRef<HTMLButtonElement>(null);
	const listRef = useRef<HTMLDivElement>(null);
	// Removing a panel unmounts the control that had focus, so move it to a
	// control that stays.
	const focusAfterRemoval = () =>
		(addButtonRef.current ?? listRef.current)?.focus();
	const removeDraft = (key: string) => {
		setDrafts((current) => current.filter((draft) => draft.key !== key));
		focusAfterRemoval();
	};
	const panelEditing: ConfigurationEditing | undefined = editing && {
		...editing,
		onDelete: async (id) => {
			await editing.onDelete(id);
			focusAfterRemoval();
		},
	};

	return (
		<SettingsSection
			title="Coder Agents configurations"
			description="Coder Agents configurations that use this model."
			actions={
				editing?.canCreate &&
				!modelUnavailable && (
					<Button
						ref={addButtonRef}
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
			<div
				ref={listRef}
				tabIndex={-1}
				role="group"
				aria-label="Coder Agents configurations"
				className="outline-hidden"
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
								sourceValues={configurationFormValues(configuration)}
								modelUnavailable={modelUnavailable}
								editing={panelEditing}
								defaultOpen={configuration.id === openConfigurationId}
								onDuplicate={() =>
									addDraft(configurationFormValues(configuration))
								}
								onManagePermissions={() =>
									setSharingConfiguration(configuration)
								}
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
								sourceValues={draft.initialValues}
								modelUnavailable={modelUnavailable}
								editing={panelEditing}
								defaultOpen
								onDiscard={() => removeDraft(draft.key)}
								onUnsavedChangesChange={(hasUnsavedChanges) =>
									onUnsavedChangesChange?.(draft.key, hasUnsavedChanges)
								}
							/>
						))}
					</div>
				)}
			</div>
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
