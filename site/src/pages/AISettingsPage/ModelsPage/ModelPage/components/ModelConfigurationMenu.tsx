import {
	CopyIcon,
	EllipsisVerticalIcon,
	PowerIcon,
	ShieldIcon,
	StarIcon,
	TrashIcon,
} from "lucide-react";
import { useState } from "react";
import type { AIModel, ChatModel } from "#/api/typesGenerated";
import { Button } from "#/components/Button/Button";
import { ConfirmDialog } from "#/components/Dialog/ConfirmDialog/ConfirmDialog";
import {
	DropdownMenu,
	DropdownMenuContent,
	DropdownMenuItem,
	DropdownMenuSeparator,
	DropdownMenuTrigger,
} from "#/components/DropdownMenu/DropdownMenu";
import type { ConfigurationEditing } from "./ModelConfigurationPanel";

type ModelConfigurationMenuProps = {
	model: AIModel;
	/** Omitted for a configuration that isn't saved yet. */
	configuration?: ChatModel;
	title: string;
	/** The provider is deleted or the model is retired. Only Delete stays. */
	modelUnavailable: boolean;
	editing?: ConfigurationEditing;
	/** Another change to the configuration is still running. */
	disabled: boolean;
	onRun: (task: () => Promise<unknown>) => Promise<void>;
	onDuplicate?: () => void;
	onManagePermissions?: () => void;
	onDiscard?: () => void;
};

/**
 * The actions of one Coder Agents configuration. An unsaved configuration can
 * only be removed. Renders nothing when no action is available.
 */
export const ModelConfigurationMenu: React.FC<ModelConfigurationMenuProps> = ({
	model,
	configuration,
	title,
	modelUnavailable,
	editing,
	disabled,
	onRun,
	onDuplicate,
	onManagePermissions,
	onDiscard,
}) => {
	const [confirming, setConfirming] = useState<"delete" | "setDefault" | null>(
		null,
	);

	if (!configuration) {
		return (
			<MenuShell title={title}>
				<DropdownMenuItem
					className="text-content-destructive focus:text-content-destructive"
					disabled={disabled}
					onClick={onDiscard}
				>
					<TrashIcon />
					Remove
				</DropdownMenuItem>
			</MenuShell>
		);
	}

	const canUpdate = Boolean(editing?.canUpdate) && !modelUnavailable;
	// The API accepts disabling the default, but chats that don't pick a model
	// would then fail, so only a disabled default can be toggled.
	const showToggle =
		canUpdate && !(configuration.is_default && configuration.enabled);
	const showSetDefault =
		canUpdate && !configuration.is_default && configuration.enabled;
	const showDuplicate =
		Boolean(editing?.canCreate) &&
		!modelUnavailable &&
		onDuplicate !== undefined;
	const showPermissions =
		Boolean(editing?.canShare) &&
		!modelUnavailable &&
		onManagePermissions !== undefined;
	const showDelete = Boolean(editing?.canDelete);
	const hasOtherActions =
		showToggle || showSetDefault || showDuplicate || showPermissions;
	if (!editing || !(hasOtherActions || showDelete)) {
		return null;
	}

	const organizationDefault = editing.organizationDefault;
	const replacesDefault =
		organizationDefault !== undefined &&
		organizationDefault.id !== configuration.id;
	const defaultServesOtherModel =
		replacesDefault &&
		!model.coder_agents_configurations.some(
			(other) => other.id === organizationDefault.id,
		);

	const setDefault = () =>
		onRun(() => editing.onUpdate(configuration.id, { is_default: true }));

	return (
		<>
			<MenuShell title={title}>
				{showToggle && (
					<DropdownMenuItem
						disabled={disabled}
						onClick={() =>
							void onRun(() =>
								editing.onUpdate(configuration.id, {
									enabled: !configuration.enabled,
								}),
							)
						}
					>
						<PowerIcon />
						{configuration.enabled ? "Disable" : "Enable"}
					</DropdownMenuItem>
				)}
				{showSetDefault && (
					<DropdownMenuItem
						disabled={disabled}
						onClick={() =>
							replacesDefault ? setConfirming("setDefault") : void setDefault()
						}
					>
						<StarIcon />
						Set as default
					</DropdownMenuItem>
				)}
				{showDuplicate && (
					<DropdownMenuItem onClick={onDuplicate}>
						<CopyIcon />
						Duplicate
					</DropdownMenuItem>
				)}
				{showPermissions && (
					<DropdownMenuItem onClick={onManagePermissions}>
						<ShieldIcon />
						Manage permissions
					</DropdownMenuItem>
				)}
				{showDelete && hasOtherActions && <DropdownMenuSeparator />}
				{showDelete && (
					<DropdownMenuItem
						className="text-content-destructive focus:text-content-destructive"
						disabled={disabled}
						onClick={() => setConfirming("delete")}
					>
						<TrashIcon />
						Delete…
					</DropdownMenuItem>
				)}
			</MenuShell>
			<ConfirmDialog
				type="info"
				hideCancel={false}
				title="Replace default configuration"
				confirmText="Set as default"
				description={
					<>
						<strong className="text-content-primary">
							{organizationDefault?.display_name || organizationDefault?.model}
						</strong>{" "}
						is the organization's default Coder Agents configuration
						{defaultServesOtherModel && " and uses a different model"}. Make{" "}
						<strong className="text-content-primary">{title}</strong> the
						default instead?
					</>
				}
				open={confirming === "setDefault"}
				onClose={() => setConfirming(null)}
				onConfirm={() => {
					setConfirming(null);
					void setDefault();
				}}
			/>
			<ConfirmDialog
				type="delete"
				title="Delete configuration"
				confirmText="Delete configuration"
				description={
					<>
						Delete <strong className="text-content-primary">{title}</strong>?
						This can't be undone.
						{configuration.is_default &&
							" It's the organization's default, so Coder picks another configuration as the default, which may be for a different model."}
					</>
				}
				open={confirming === "delete"}
				onClose={() => setConfirming(null)}
				onConfirm={() => {
					setConfirming(null);
					void onRun(() => editing.onDelete(configuration.id));
				}}
			/>
		</>
	);
};

type MenuShellProps = {
	title: string;
	children: React.ReactNode;
};

const MenuShell: React.FC<MenuShellProps> = ({ title, children }) => (
	<DropdownMenu>
		<DropdownMenuTrigger asChild>
			<Button
				variant="subtle"
				size="icon"
				type="button"
				aria-label={`${title} actions`}
			>
				<EllipsisVerticalIcon />
			</Button>
		</DropdownMenuTrigger>
		<DropdownMenuContent align="end">{children}</DropdownMenuContent>
	</DropdownMenu>
);
