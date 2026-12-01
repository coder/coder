import { SearchIcon, TrashIcon } from "lucide-react";
import { useId, useState } from "react";
import type { Workspace } from "#/api/typesGenerated";
import { ChevronDownIcon } from "#/components/AnimatedIcons/ChevronDown";
import { Avatar } from "#/components/Avatar/Avatar";
import { Button } from "#/components/Button/Button";
import { Checkbox } from "#/components/Checkbox/Checkbox";
import {
	Command,
	CommandEmpty,
	CommandInput,
	CommandItem,
	CommandList,
} from "#/components/Command/Command";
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
import { workspaceScheduleLabel } from "./workspaceSchedule";

type ExcludeWorkspacesFieldProps = {
	workspaces: readonly Workspace[];
	excludedIds: readonly string[];
	disabled?: boolean;
	onChange: (excludedIds: string[]) => void;
};

const TemplateIcon: React.FC<{ workspace: Workspace }> = ({ workspace }) => (
	<Avatar
		size="sm"
		variant="icon"
		src={workspace.template_icon}
		fallback={workspace.template_display_name || workspace.template_name}
	/>
);

export const ExcludeWorkspacesField: React.FC<ExcludeWorkspacesFieldProps> = ({
	workspaces,
	excludedIds,
	disabled,
	onChange,
}) => {
	const [open, setOpen] = useState(false);
	const labelId = useId();
	const excluded = workspaces.filter((w) => excludedIds.includes(w.id));

	const toggle = (id: string) => {
		onChange(
			excludedIds.includes(id)
				? excludedIds.filter((x) => x !== id)
				: [...excludedIds, id],
		);
	};

	return (
		<div className="flex flex-col gap-4">
			<div>
				<h3 id={labelId} className="m-0 mb-1 text-base font-semibold">
					Exclude workspaces
				</h3>
				<p className="m-0 text-sm text-content-secondary">
					Excluded workspaces keep their current schedule.
				</p>
			</div>

			<Popover open={open} onOpenChange={setOpen}>
				<PopoverTrigger asChild>
					<button
						type="button"
						aria-labelledby={labelId}
						disabled={disabled}
						className="group flex h-10 w-full max-w-[540px] items-center gap-2 rounded-md border bg-transparent px-3 text-sm text-content-secondary shadow-xs focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-content-link disabled:cursor-not-allowed disabled:opacity-50"
					>
						<SearchIcon className="size-4 shrink-0" />
						<span className="flex-1 text-left">
							Search workspaces to exclude...
						</span>
						<ChevronDownIcon
							open={open}
							className="size-icon-sm group-hover:text-content-primary"
						/>
					</button>
				</PopoverTrigger>
				<PopoverContent
					align="start"
					className="w-(--radix-popover-trigger-width) p-0"
				>
					<Command label="Exclude workspaces">
						<CommandInput placeholder="Search workspaces" />
						<CommandList className="p-1">
							<CommandEmpty>No workspaces found.</CommandEmpty>
							{workspaces.map((workspace) => {
								const checked = excludedIds.includes(workspace.id);
								return (
									<CommandItem
										key={workspace.id}
										value={`${workspace.name} ${workspace.template_name}`}
										aria-selected={checked}
										onSelect={() => toggle(workspace.id)}
										className="gap-3"
									>
										<Checkbox
											checked={checked}
											tabIndex={-1}
											aria-hidden
											className="pointer-events-none m-0"
										/>
										<span className="truncate font-medium text-content-primary">
											{workspace.name}
										</span>
										<span className="ml-auto flex shrink-0 items-center gap-2 text-xs font-normal">
											<TemplateIcon workspace={workspace} />
											{workspace.template_display_name ||
												workspace.template_name}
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

			{excluded.length > 0 && (
				<Table aria-label="Excluded workspaces">
					<TableHeader>
						<TableRow>
							<TableHead>Workspace</TableHead>
							<TableHead>Template</TableHead>
							<TableHead>Current schedule</TableHead>
							<TableHead>
								<span className="sr-only">Actions</span>
							</TableHead>
						</TableRow>
					</TableHeader>
					<TableBody>
						{excluded.map((workspace) => (
							<TableRow key={workspace.id}>
								<TableCell className="text-sm font-medium text-content-primary">
									{workspace.name}
								</TableCell>
								<TableCell>
									<span className="flex items-center gap-2 text-sm font-normal">
										<TemplateIcon workspace={workspace} />
										{workspace.template_display_name || workspace.template_name}
									</span>
								</TableCell>
								<TableCell className="text-sm font-normal">
									{workspaceScheduleLabel(workspace)}
								</TableCell>
								<TableCell className="text-right">
									<Button
										variant="destructive"
										size="icon"
										disabled={disabled}
										aria-label={`Remove ${workspace.name} from excluded workspaces`}
										onClick={() => toggle(workspace.id)}
									>
										<TrashIcon />
									</Button>
								</TableCell>
							</TableRow>
						))}
					</TableBody>
				</Table>
			)}
		</div>
	);
};
