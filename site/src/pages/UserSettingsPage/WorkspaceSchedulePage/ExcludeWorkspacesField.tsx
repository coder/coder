import { TrashIcon } from "lucide-react";
import { useId } from "react";
import type { Workspace } from "#/api/typesGenerated";
import { Avatar } from "#/components/Avatar/Avatar";
import { Button } from "#/components/Button/Button";
import {
	Combobox,
	ComboboxButton,
	ComboboxContent,
	ComboboxEmpty,
	ComboboxInput,
	ComboboxItem,
	ComboboxList,
	ComboboxTrigger,
} from "#/components/Combobox/Combobox";
import { Label } from "#/components/Label/Label";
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
	excludedWorkspaceIds: readonly string[];
	disabled?: boolean;
	error?: string;
	onChange: (excludedWorkspaceIds: string[]) => void;
};

type TemplateNameProps = { workspace: Workspace };

const TemplateName: React.FC<TemplateNameProps> = ({ workspace }) => {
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
	excludedWorkspaceIds,
	disabled,
	error,
	onChange,
}) => {
	const id = useId();
	const excluded = workspaces.filter((w) =>
		excludedWorkspaceIds.includes(w.id),
	);
	const options = workspaces.filter(
		(w) => !excludedWorkspaceIds.includes(w.id),
	);

	return (
		<div className="flex flex-col gap-6">
			<div className="flex flex-col gap-1">
				<Label htmlFor={id} className="leading-6">
					Exclude workspaces
				</Label>
				<p id={`${id}-help`} className="m-0 text-sm text-content-secondary">
					Excluded workspaces keep their current schedule.
				</p>
				<Combobox>
					<ComboboxTrigger asChild>
						<ComboboxButton
							id={id}
							aria-describedby={error ? `${id}-help ${id}-error` : `${id}-help`}
							disabled={disabled}
							placeholder="Search workspaces to exclude"
							className="w-115 max-w-full grow-0 font-normal"
						/>
					</ComboboxTrigger>
					<ComboboxContent
						align="start"
						label="Search workspaces"
						className="w-(--radix-popover-trigger-width) p-0"
					>
						<ComboboxInput placeholder="Search workspaces" />
						<ComboboxList>
							<ComboboxEmpty>No workspaces found.</ComboboxEmpty>
							{options.map((workspace) => (
								<ComboboxItem
									key={workspace.id}
									value={workspace.name}
									keywords={[workspace.template_name]}
									onSelect={() =>
										onChange([...excludedWorkspaceIds, workspace.id])
									}
								>
									<span className="min-w-0 truncate">{workspace.name}</span>
									<TemplateName workspace={workspace} />
								</ComboboxItem>
							))}
						</ComboboxList>
					</ComboboxContent>
				</Combobox>
				{error && (
					<span
						id={`${id}-error`}
						role="alert"
						className="text-xs text-content-destructive"
					>
						{error}
					</span>
				)}
			</div>
			{excluded.length > 0 && (
				<Table aria-label="Excluded workspaces">
					<TableHeader>
						<TableRow>
							<TableHead>Workspace</TableHead>
							<TableHead>Template</TableHead>
							<TableHead>Schedule</TableHead>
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
										variant="destructive"
										size="sm"
										disabled={disabled}
										aria-label={`Remove ${workspace.name}`}
										onClick={() =>
											onChange(
												excludedWorkspaceIds.filter((x) => x !== workspace.id),
											)
										}
									>
										<TrashIcon />
										Remove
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
