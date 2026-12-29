import { cn } from "cn";
import {
	CopyIcon,
	EllipsisVerticalIcon,
	PowerIcon,
	ShieldIcon,
	StarIcon,
	TrashIcon,
} from "lucide-react";
import { useId, useState } from "react";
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
import {
	type ConfigurationAction,
	configurationActions,
} from "../configurationActions";
import type { ConfigurationEditing } from "../configurationRequests";

type DraftConfigurationMenuProps = {
	title: string;
	disabled: boolean;
	onDiscard?: () => void;
};

/** A configuration that isn't saved yet can only be removed. */
export const DraftConfigurationMenu: React.FC<DraftConfigurationMenuProps> = ({
	title,
	disabled,
	onDiscard,
}) => (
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

type ModelConfigurationMenuProps = {
	model: AIModel;
	configuration: ChatModel;
	title: string;
	/** The provider is deleted or the model is retired. Only Delete stays. */
	modelUnavailable: boolean;
	editing: ConfigurationEditing;
	/** Another change to the configuration is still running. */
	disabled: boolean;
	onRun: (task: () => Promise<unknown>) => Promise<void>;
	onDuplicate?: () => void;
	onManagePermissions?: () => void;
};

/**
 * The actions of one saved Coder Agents configuration. Renders nothing when
 * no action is available.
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
}) => {
	const [confirming, setConfirming] = useState<"delete" | "setDefault" | null>(
		null,
	);
	const defaultHintId = useId();

	const actions = configurationActions(configuration, editing, {
		modelUnavailable,
		hasDuplicateHandler: onDuplicate !== undefined,
		hasManagePermissionsHandler: onManagePermissions !== undefined,
	});
	if (actions.length === 0) {
		return null;
	}

	const organizationDefault = editing.organizationDefault;
	const setDefault = () =>
		onRun(() => editing.onUpdate(configuration.id, { is_default: true }));
	const requestSetDefault =
		organizationDefault && organizationDefault.id !== configuration.id
			? () => setConfirming("setDefault")
			: setDefault;

	// Only the default blocks Disable and Delete, and only another
	// configuration offers Set as default, so one hint covers every blocked item.
	const blockedAction = actions.find(
		(action) => "blocked" in action && action.blocked,
	);

	return (
		<>
			<MenuShell title={title}>
				{actions.map((action) => (
					<ConfigurationActionItem
						key={action.kind}
						action={action}
						enabled={configuration.enabled}
						disabled={disabled}
						hintId={defaultHintId}
						showSeparator={actions.length > 1}
						onToggle={() =>
							void onRun(() =>
								editing.onUpdate(configuration.id, {
									enabled: !configuration.enabled,
								}),
							)
						}
						onSetDefault={requestSetDefault}
						onDuplicate={onDuplicate}
						onManagePermissions={onManagePermissions}
						onDelete={() => setConfirming("delete")}
					/>
				))}
				{blockedAction && (
					<p
						id={defaultHintId}
						className="m-0 max-w-56 px-2 py-1.5 text-xs text-content-secondary"
					>
						{blockedAction.kind === "setDefault"
							? "The current default isn't available."
							: "Set another configuration as default first."}
					</p>
				)}
			</MenuShell>
			<ReplaceDefaultDialog
				model={model}
				organizationDefault={organizationDefault}
				title={title}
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

type ConfigurationActionItemProps = {
	action: ConfigurationAction;
	/** Whether the configuration is enabled, so the toggle reads Disable. */
	enabled: boolean;
	disabled: boolean;
	hintId: string;
	/** Delete is set apart from the other actions, when there are any. */
	showSeparator: boolean;
	onToggle: () => void;
	onSetDefault: () => void;
	onDuplicate?: () => void;
	onManagePermissions?: () => void;
	onDelete: () => void;
};

const ConfigurationActionItem: React.FC<ConfigurationActionItemProps> = ({
	action,
	enabled,
	disabled,
	hintId,
	showSeparator,
	onToggle,
	onSetDefault,
	onDuplicate,
	onManagePermissions,
	onDelete,
}) => {
	switch (action.kind) {
		case "toggle":
			return (
				<BlockableMenuItem
					disabled={disabled}
					blocked={action.blocked}
					hintId={hintId}
					onSelect={onToggle}
				>
					<PowerIcon />
					{enabled ? "Disable" : "Enable"}
				</BlockableMenuItem>
			);
		case "setDefault":
			return (
				<BlockableMenuItem
					disabled={disabled}
					blocked={action.blocked}
					hintId={hintId}
					onSelect={onSetDefault}
				>
					<StarIcon />
					Set as default
				</BlockableMenuItem>
			);
		case "duplicate":
			return (
				<DropdownMenuItem disabled={disabled} onClick={onDuplicate}>
					<CopyIcon />
					Duplicate
				</DropdownMenuItem>
			);
		case "managePermissions":
			return (
				<DropdownMenuItem disabled={disabled} onClick={onManagePermissions}>
					<ShieldIcon />
					Manage permissions
				</DropdownMenuItem>
			);
		case "delete":
			return (
				<>
					{showSeparator && <DropdownMenuSeparator />}
					<BlockableMenuItem
						className="text-content-destructive focus:text-content-destructive"
						disabled={disabled}
						blocked={action.blocked}
						hintId={hintId}
						onSelect={onDelete}
					>
						<TrashIcon />
						Delete…
					</BlockableMenuItem>
				</>
			);
	}
};

type BlockableMenuItemProps = {
	disabled: boolean;
	blocked: boolean;
	/** The hint that explains why the item is blocked. */
	hintId: string;
	className?: string;
	onSelect: () => void;
	children: React.ReactNode;
};

/**
 * A blocked item uses aria-disabled rather than disabled, so keyboard focus
 * still reaches it and reads the hint.
 */
const BlockableMenuItem: React.FC<BlockableMenuItemProps> = ({
	disabled,
	blocked,
	hintId,
	className,
	onSelect,
	children,
}) => (
	<DropdownMenuItem
		// Matches the shared menu's styling for disabled items.
		className={cn("aria-disabled:opacity-50", className)}
		disabled={disabled}
		aria-disabled={disabled || blocked || undefined}
		aria-describedby={blocked ? hintId : undefined}
		onSelect={(event) => {
			if (blocked) {
				event.preventDefault();
				return;
			}
			onSelect();
		}}
	>
		{children}
	</DropdownMenuItem>
);

type ReplaceDefaultDialogProps = {
	model: AIModel;
	organizationDefault: ChatModel | undefined;
	/** The configuration that would become the default. */
	title: string;
	open: boolean;
	onClose: () => void;
	onConfirm: () => void;
};

const ReplaceDefaultDialog: React.FC<ReplaceDefaultDialogProps> = ({
	model,
	organizationDefault,
	title,
	open,
	onClose,
	onConfirm,
}) => {
	const defaultServesOtherModel =
		organizationDefault !== undefined &&
		!model.coder_agents_configurations.some(
			(other) => other.id === organizationDefault.id,
		);
	return (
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
					<strong className="text-content-primary">{title}</strong> the default
					instead?
				</>
			}
			open={open}
			onClose={onClose}
			onConfirm={onConfirm}
		/>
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
