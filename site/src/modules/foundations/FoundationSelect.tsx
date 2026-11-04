import type { Foundation } from "#/api/typesGenerated";
import {
	Select,
	SelectContent,
	SelectItem,
	SelectTrigger,
	SelectValue,
} from "#/components/Select/Select";

/** Radix Select reserves the empty string, and foundation IDs are UUIDs. */
const NO_FOUNDATION = "none";

type FoundationSelectProps = Pick<
	React.ComponentProps<typeof SelectTrigger>,
	"id" | "className" | "aria-describedby" | "aria-invalid"
> & {
	/**
	 * Undefined while the foundations load or after they fail to, which lists
	 * none of them.
	 */
	foundations: readonly Foundation[] | undefined;
	/**
	 * Whether the user may use each foundation, keyed by foundation ID.
	 * Undefined until the checks load, which leaves every foundation disabled.
	 */
	canUseByFoundationId: Readonly<Record<string, boolean>> | undefined;
	value: string | undefined;
	onValueChange: (foundationId: string | undefined) => void;
	/** Offers a "None" option, which selects no foundation. */
	allowNone?: boolean;
	disabled: boolean;
};

/**
 * Picks a foundation to attach a template to. Foundations the user may not use
 * are listed but cannot be picked, since attaching requires `use`.
 */
export const FoundationSelect: React.FC<FoundationSelectProps> = ({
	foundations,
	canUseByFoundationId,
	value,
	onValueChange,
	allowNone = false,
	disabled,
	...triggerProps
}) => {
	// A copied template can name a foundation the user cannot read, which
	// would otherwise leave the trigger blank.
	const isUnlisted =
		value !== undefined &&
		foundations !== undefined &&
		!foundations.some((foundation) => foundation.id === value);

	return (
		<Select
			value={value ?? (allowNone ? NO_FOUNDATION : "")}
			onValueChange={(nextValue) =>
				onValueChange(nextValue === NO_FOUNDATION ? undefined : nextValue)
			}
			disabled={disabled}
		>
			<SelectTrigger {...triggerProps}>
				<SelectValue placeholder="Select a foundation" />
			</SelectTrigger>
			<SelectContent>
				{allowNone && <SelectItem value={NO_FOUNDATION}>None</SelectItem>}
				{isUnlisted && (
					<SelectItem value={value} disabled>
						A foundation you can&apos;t view
					</SelectItem>
				)}
				{foundations?.map((foundation) => {
					const canUse = canUseByFoundationId?.[foundation.id] ?? false;
					return (
						<SelectItem
							key={foundation.id}
							value={foundation.id}
							disabled={!canUse}
						>
							{foundation.display_name || foundation.name}
							{canUseByFoundationId && !canUse && " (no permission to use)"}
						</SelectItem>
					);
				})}
			</SelectContent>
		</Select>
	);
};
