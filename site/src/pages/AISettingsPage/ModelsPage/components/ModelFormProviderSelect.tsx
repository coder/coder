import { Label } from "#/components/Label/Label";
import {
	Select,
	SelectContent,
	SelectItem,
	SelectTrigger,
	SelectValue,
} from "#/components/Select/Select";
import { ProviderIcon } from "#/modules/aiModels/ProviderIcon";
import type { ProviderState } from "#/modules/aiModels/providerStates";

export const ModelFormProviderSelect: React.FC<{
	providerStates: readonly ProviderState[];
	selectedProviderKey: string;
	onProviderChange: (providerKey: string) => void;
	disabled: boolean;
	isEditing: boolean;
	/** Shows the provider type under the picker. Defaults to true. */
	showProviderType?: boolean;
	/** Where the help text sits relative to the picker. Defaults to above. */
	descriptionPosition?: "above" | "below";
}> = ({
	providerStates,
	selectedProviderKey,
	onProviderChange,
	disabled,
	isEditing,
	showProviderType = true,
	descriptionPosition = "above",
}) => {
	// Hide disabled providers; the backend rejects new model configs under
	// them. When editing, keep the selected provider visible so a config
	// whose provider was disabled afterwards still renders.
	const selectableProviderStates = providerStates.filter(
		(ps) =>
			ps.providerDescriptor.enabled ||
			(isEditing && ps.key === selectedProviderKey),
	);
	// Model prices are keyed by provider type, so surface the exact type
	// string for setting model pricing.
	const selectedProviderType = providerStates.find(
		(ps) => ps.key === selectedProviderKey,
	)?.provider;
	const description = (
		<p className="m-0 text-xs text-content-secondary">
			The provider this model belongs to.
		</p>
	);
	return (
		<div className="grid gap-1.5">
			<Label
				htmlFor="providerSelect"
				className="flex items-center gap-1 leading-6 text-content-primary"
			>
				Provider{" "}
				<span className="text-xs font-bold text-content-destructive">*</span>
			</Label>
			{descriptionPosition === "above" && description}
			<Select
				value={selectedProviderKey}
				onValueChange={onProviderChange}
				disabled={disabled}
			>
				<SelectTrigger
					id="providerSelect"
					className="text-content-primary shadow-none"
				>
					<SelectValue placeholder="Select provider" />
				</SelectTrigger>
				<SelectContent>
					{selectableProviderStates.map((ps) => (
						<SelectItem key={ps.key} value={ps.key}>
							<span className="flex items-center gap-2">
								<ProviderIcon
									provider={ps.provider}
									icon={ps.providerDescriptor.icon}
								/>
								{ps.label}
							</span>
						</SelectItem>
					))}
				</SelectContent>
			</Select>
			{descriptionPosition === "below" && description}
			{showProviderType && selectedProviderType && (
				<p className="m-0 text-xs text-content-secondary">
					Provider type:{" "}
					<code className="font-mono">{selectedProviderType}</code>
				</p>
			)}
		</div>
	);
};
