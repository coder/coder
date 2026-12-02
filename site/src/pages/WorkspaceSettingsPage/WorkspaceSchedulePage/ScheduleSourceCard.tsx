import { cn } from "cn";
import { useId } from "react";
import { Link as RouterLink } from "react-router";
import type {
	UserDefaultWorkspaceSchedule,
	Workspace,
} from "#/api/typesGenerated";
import { Link } from "#/components/Link/Link";
import { RadioGroup, RadioGroupItem } from "#/components/RadioGroup/RadioGroup";
import { ScheduleCard } from "#/modules/workspaces/WorkspaceSchedule/WorkspaceScheduleFields";

export type ScheduleSource = "default" | "custom";

type SourceOptionProps = {
	value: ScheduleSource;
	title: string;
	summary: React.ReactNode;
	selected: boolean;
	disabled?: boolean;
};

const SourceOption: React.FC<SourceOptionProps> = ({
	value,
	title,
	summary,
	selected,
	disabled,
}) => {
	const id = useId();
	return (
		<label
			htmlFor={id}
			className={cn(
				"flex items-start gap-3 rounded-lg border border-solid p-4",
				selected
					? "border-surface-invert-primary bg-surface-secondary"
					: "border-border",
				disabled ? "cursor-not-allowed" : "cursor-pointer",
			)}
		>
			<RadioGroupItem
				id={id}
				value={value}
				disabled={disabled}
				aria-labelledby={`${id}-title`}
				aria-describedby={`${id}-summary`}
				className="mt-0.5"
			/>
			<span className="flex flex-col gap-1">
				<span id={`${id}-title`} className="text-sm font-medium">
					{title}
				</span>
				<span id={`${id}-summary`} className="text-sm text-content-secondary">
					{summary}
				</span>
			</span>
		</label>
	);
};

type ScheduleSourceCardProps = {
	value: ScheduleSource;
	onValueChange: (value: ScheduleSource) => void;
	accountDefault: UserDefaultWorkspaceSchedule;
	workspace: Workspace;
	disabled: boolean;
};

/** Chooses between the owner's account default and a custom schedule. */
export const ScheduleSourceCard: React.FC<ScheduleSourceCardProps> = ({
	value,
	onValueChange,
	accountDefault,
	workspace,
	disabled,
}) => {
	return (
		<ScheduleCard
			title="Schedule source"
			description="Use your account default, or give this workspace its own schedule."
		>
			<RadioGroup
				aria-label="Schedule source"
				value={value}
				onValueChange={(source) =>
					onValueChange(source === "default" ? "default" : "custom")
				}
				disabled={disabled}
				className="flex flex-col gap-3"
			>
				<SourceOption
					value="default"
					title="Use my account default"
					selected={value === "default"}
					disabled={!accountDefault.set}
					summary={
						accountDefault.set ? (
							"Follow the schedule saved in your account settings."
						) : (
							<>
								<Link asChild>
									<RouterLink to="/settings/workspace-schedule">
										Save a default in your account settings
									</RouterLink>
								</Link>{" "}
								to use it here.
							</>
						)
					}
				/>
				<SourceOption
					value="custom"
					title="Custom for this workspace"
					selected={value === "custom"}
					summary={`Set a schedule that only applies to ${workspace.name}.`}
				/>
			</RadioGroup>
		</ScheduleCard>
	);
};
