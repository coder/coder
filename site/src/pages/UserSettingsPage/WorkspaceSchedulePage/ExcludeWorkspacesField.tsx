import { cn } from "cn";
import { CheckIcon, SearchIcon, XIcon } from "lucide-react";
import { useId, useState } from "react";
import type { Workspace } from "#/api/typesGenerated";
import { ChevronDownIcon } from "#/components/AnimatedIcons/ChevronDown";
import { Avatar } from "#/components/Avatar/Avatar";
import { Button } from "#/components/Button/Button";
import {
	Command,
	CommandEmpty,
	CommandInput,
	CommandItem,
	CommandList,
} from "#/components/Command/Command";
import { Label } from "#/components/Label/Label";
import {
	Popover,
	PopoverContent,
	PopoverTrigger,
} from "#/components/Popover/Popover";
import {
	Table,
	TableBody,
	TableCell,
	TableHead,
	TableHeader,
	TableRow,
} from "#/components/Table/Table";
import { workspaceScheduleLabel } from "./userWorkspaceSchedule";

type ExcludeWorkspacesFieldProps = {
	workspaces: readonly Workspace[];
	excludedIds: readonly string[];
	disabled: boolean;
	onChange: (excludedIds: string[]) => void;
};

const TemplateName: React.FC<{ workspace: Workspace }> = ({ workspace }) => {
	const name = workspace.template_display_name || workspace.template_name;
	return (
		<span className="flex items-center gap-2">
			<Avatar
				size="sm"
				variant="icon"
				src={workspace.template_icon}
				fallback={name}
			/>
			{name}
		</span>
	);
};

/** Picks workspaces that keep their own schedule. */
export const ExcludeWorkspacesField: React.FC<ExcludeWorkspacesFieldProps> = ({
	workspaces,
	excludedIds,
	disabled,
	onChange,
}) => {
	const [open, setOpen] = useState(false);
	const triggerId = useId();
	const toggle = (id: string) =>
		onChange(
			excludedIds.includes(id)
				? excludedIds.filter((x) => x !== id)
				: [...excludedIds, id],
		);

	return (
		<div className="flex flex-col gap-2">
			<Label htmlFor={triggerId}>Add workspaces</Label>
			<Popover open={open} onOpenChange={setOpen}>
				<PopoverTrigger asChild>
					<Button
						id={triggerId}
						variant="outline"
						disabled={disabled}
						className="h-10 w-[475px] max-w-full justify-start gap-2 font-normal text-content-secondary"
					>
						<SearchIcon />
						<span className="grow truncate text-left">
							Search workspaces to exclude…
						</span>
						<ChevronDownIcon open={open} className="size-icon-sm" />
					</Button>
				</PopoverTrigger>
				<PopoverContent
					aria-label="Workspaces to exclude"
					align="start"
					className="w-(--radix-popover-trigger-width) p-0"
				>
					<Command label="Workspaces to exclude">
						<CommandInput placeholder="Search workspaces" />
						<CommandList className="p-1">
							<CommandEmpty>No workspaces found.</CommandEmpty>
							{workspaces.map((workspace) => {
								const checked = excludedIds.includes(workspace.id);
								return (
									<CommandItem
										key={workspace.id}
										value={workspace.name}
										keywords={[workspace.template_name]}
										aria-checked={checked}
										onSelect={() => toggle(workspace.id)}
									>
										{/* Looks like a checkbox without nesting a control in the option. */}
										<span
											aria-hidden
											className={cn(
												"flex size-icon-sm shrink-0 items-center justify-center rounded-xs border border-solid border-border-control",
												checked &&
													"border-surface-invert-primary bg-surface-invert-primary text-content-invert",
											)}
										>
											{checked && <CheckIcon strokeWidth={2.5} />}
										</span>
										<span className="truncate text-content-primary">
											{workspace.name}
										</span>
										<span className="ml-auto shrink-0 font-normal">
											<TemplateName workspace={workspace} />
										</span>
									</CommandItem>
								);
							})}
						</CommandList>
						<div className="flex justify-end border-0 border-t border-solid p-1">
							<Button
								variant="subtle"
								size="sm"
								disabled={excludedIds.length === 0}
								onClick={() => onChange([])}
							>
								Clear
							</Button>
						</div>
					</Command>
				</PopoverContent>
			</Popover>
		</div>
	);
};

/** Lists the excluded workspaces with their current schedule. */
export const ExcludedWorkspacesTable: React.FC<ExcludeWorkspacesFieldProps> = ({
	workspaces,
	excludedIds,
	disabled,
	onChange,
}) => {
	const excluded = workspaces.filter((w) => excludedIds.includes(w.id));
	if (excluded.length === 0) {
		return null;
	}
	return (
		<Table aria-label="Excluded workspaces">
			<TableHeader>
				<TableRow>
					<TableHead>Workspace</TableHead>
					<TableHead>Template</TableHead>
					<TableHead>Current schedule</TableHead>
					<TableHead className="w-28">
						<span className="sr-only">Actions</span>
					</TableHead>
				</TableRow>
			</TableHeader>
			<TableBody>
				{excluded.map((workspace) => (
					<TableRow key={workspace.id}>
						<TableCell className="text-content-primary">
							{workspace.name}
						</TableCell>
						<TableCell>
							<TemplateName workspace={workspace} />
						</TableCell>
						<TableCell>{workspaceScheduleLabel(workspace)}</TableCell>
						<TableCell className="text-right">
							<Button
								variant="outline"
								size="sm"
								disabled={disabled}
								aria-label={`Remove ${workspace.name}`}
								onClick={() =>
									onChange(excludedIds.filter((id) => id !== workspace.id))
								}
							>
								<XIcon />
								Remove
							</Button>
						</TableCell>
					</TableRow>
				))}
			</TableBody>
		</Table>
	);
};
