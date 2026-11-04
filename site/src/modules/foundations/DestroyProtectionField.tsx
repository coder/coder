import { useId } from "react";
import { Label } from "#/components/Label/Label";
import { Switch } from "#/components/Switch/Switch";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";

const applyRequiredMessage =
	"Changing destroy protection requires permission to apply foundations.";

type DestroyProtectionFieldProps = {
	checked: boolean;
	onCheckedChange: (checked: boolean) => void;
	/**
	 * Destroy protection guards dependent workspaces, so changing it takes the
	 * same permission as Destroy.
	 */
	canApply: boolean;
	disabled: boolean;
};

/**
 * A switch for a foundation's prevent_destroy_with_workspaces setting. Without
 * apply permission it stays focusable but locked, with a tooltip that says why.
 */
export const DestroyProtectionField: React.FC<DestroyProtectionFieldProps> = ({
	checked,
	onCheckedChange,
	canApply,
	disabled,
}) => {
	const id = useId();
	const descriptionId = `${id}-description`;
	const reasonId = `${id}-reason`;

	return (
		<div className="flex items-start gap-3">
			<Tooltip>
				<TooltipTrigger asChild>
					<Switch
						id={id}
						checked={checked}
						onCheckedChange={(value) => {
							if (canApply) {
								onCheckedChange(value);
							}
						}}
						disabled={disabled}
						// Unlike disabled, aria-disabled keeps the switch focusable, so
						// keyboard users can reach the tooltip.
						aria-disabled={!canApply || undefined}
						aria-describedby={
							canApply ? descriptionId : `${descriptionId} ${reasonId}`
						}
					/>
				</TooltipTrigger>
				{!canApply && (
					<TooltipContent side="bottom">{applyRequiredMessage}</TooltipContent>
				)}
			</Tooltip>
			<div className="flex flex-col gap-1">
				<Label htmlFor={id}>
					Prevent Destroy while workspaces depend on it
				</Label>
				<span id={descriptionId} className="text-xs text-content-secondary">
					Rejects a Destroy while any workspace still uses its infrastructure,
					including the Destroy queued when the foundation is deleted.
				</span>
				{!canApply && (
					<span id={reasonId} className="sr-only">
						{applyRequiredMessage}
					</span>
				)}
			</div>
		</div>
	);
};
