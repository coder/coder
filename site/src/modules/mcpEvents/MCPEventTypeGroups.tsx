import { useId } from "react";
import type { OrganizationMCPEventType } from "#/api/typesGenerated";
import { Label } from "#/components/Label/Label";
import { Switch } from "#/components/Switch/Switch";

/** One MCP event type and the state of its switch. */
export type MCPEventTypeRow = Pick<
	OrganizationMCPEventType,
	"name" | "group" | "description"
> & {
	checked: boolean;
	/**
	 * Says why the type cannot be turned on. A checked type can always be
	 * turned off.
	 */
	cannotTurnOnReason?: string;
};

type MCPEventTypeGroupsProps = {
	eventTypes: readonly MCPEventTypeRow[];
	/** Locks every switch while a change is saved. */
	busy: boolean;
	/** Receives the new state of each type that changes. */
	onChange: (changes: Record<string, boolean>) => void;
};

/**
 * A group's switch turns on its types that can be turned on, or turns off
 * its types that are on. Locked switches use `aria-disabled`, not
 * `disabled`, so they keep focus while a change is saved.
 */
export const MCPEventTypeGroups: React.FC<MCPEventTypeGroupsProps> = ({
	eventTypes,
	busy,
	onChange,
}) => {
	if (eventTypes.length === 0) {
		return (
			<p className="m-0 rounded-lg border px-4 py-6 text-center text-sm text-content-secondary">
				The Coder MCP server offers no event types.
			</p>
		);
	}

	const groups = new Map<string, MCPEventTypeRow[]>();
	for (const eventType of eventTypes) {
		const rows = groups.get(eventType.group) ?? [];
		rows.push(eventType);
		groups.set(eventType.group, rows);
	}

	return (
		<div className="flex flex-col gap-6">
			{[...groups].map(([group, rows]) => (
				<MCPEventTypeGroup
					key={group}
					group={group}
					rows={rows}
					busy={busy}
					onChange={onChange}
				/>
			))}
		</div>
	);
};

type MCPEventTypeGroupProps = {
	group: string;
	rows: readonly MCPEventTypeRow[];
	busy: boolean;
	onChange: (changes: Record<string, boolean>) => void;
};

const MCPEventTypeGroup: React.FC<MCPEventTypeGroupProps> = ({
	group,
	rows,
	busy,
	onChange,
}) => {
	const switchId = useId();
	const checked =
		rows.some((row) => row.checked) &&
		rows.every((row) => row.checked || row.cannotTurnOnReason);
	const toTurnOn = rows.filter(
		(row) => !row.cannotTurnOnReason && !row.checked,
	);
	const locked = busy || (!checked && toTurnOn.length === 0);

	return (
		<article className="overflow-hidden rounded-lg border">
			<header className="flex items-center gap-3 border-b bg-surface-secondary px-4 py-3">
				<Switch
					id={switchId}
					checked={checked}
					aria-disabled={locked || undefined}
					onCheckedChange={(turnOn) => {
						if (locked) {
							return;
						}
						const changed = turnOn
							? toTurnOn
							: rows.filter((row) => row.checked);
						onChange(
							Object.fromEntries(changed.map((row) => [row.name, turnOn])),
						);
					}}
				/>
				<Label htmlFor={switchId}>{group || "Other"}</Label>
			</header>
			<ul>
				{rows.map((row) => (
					<MCPEventTypeItem
						key={row.name}
						row={row}
						busy={busy}
						onChange={onChange}
					/>
				))}
			</ul>
		</article>
	);
};

type MCPEventTypeItemProps = {
	row: MCPEventTypeRow;
	busy: boolean;
	onChange: (changes: Record<string, boolean>) => void;
};

const MCPEventTypeItem: React.FC<MCPEventTypeItemProps> = ({
	row,
	busy,
	onChange,
}) => {
	const switchId = useId();
	const descriptionId = useId();
	const reasonId = useId();
	const locked = busy || (!row.checked && Boolean(row.cannotTurnOnReason));

	return (
		<li className="flex items-start gap-3 px-4 py-3 not-last:border-b">
			<Switch
				id={switchId}
				aria-describedby={
					row.cannotTurnOnReason
						? `${descriptionId} ${reasonId}`
						: descriptionId
				}
				checked={row.checked}
				aria-disabled={locked || undefined}
				onCheckedChange={(checked) => {
					if (!locked) {
						onChange({ [row.name]: checked });
					}
				}}
			/>
			<div className="flex min-w-0 flex-col gap-1">
				<Label htmlFor={switchId} className="break-all font-mono leading-5">
					{row.name}
				</Label>
				<p id={descriptionId} className="m-0 text-xs text-content-secondary">
					{row.description || "No description."}
				</p>
				{row.cannotTurnOnReason && (
					<p id={reasonId} className="m-0 text-xs text-content-warning">
						{row.cannotTurnOnReason}
					</p>
				)}
			</div>
		</li>
	);
};
