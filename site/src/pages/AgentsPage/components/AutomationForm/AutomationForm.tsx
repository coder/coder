import { cn } from "cn";
import cronstrue from "cronstrue";
import type { FormikProps } from "formik";
import { ChevronRightIcon } from "lucide-react";
import { useEffect, useRef } from "react";
import type {
	Chat,
	ChatAutomation,
	ChatProject,
	CreateChatAutomationRequest,
	Organization,
	UpdateChatAutomationRequest,
} from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Button } from "#/components/Button/Button";
import { Form, FormFields, FormFooter } from "#/components/Form/Form";
import { FormField } from "#/components/FormField/FormField";
import { OrganizationAutocomplete } from "#/components/OrganizationAutocomplete/OrganizationAutocomplete";
import {
	Select,
	SelectContent,
	SelectItem,
	SelectTrigger,
	SelectValue,
} from "#/components/Select/Select";
import { Spinner } from "#/components/Spinner/Spinner";
import { Textarea } from "#/components/Textarea/Textarea";
import {
	ModelSelector,
	type ModelSelectorOption,
} from "#/modules/aiModels/ModelSelector";
import { countCharacters, getFormHelpers } from "#/utils/formUtils";
import { timeZones } from "#/utils/timeZones";
import { AutomationSearchField } from "./AutomationSearchField";

/** Unselected optional string fields use empty strings for controlled inputs. */
export type AutomationFormValues = Required<
	Omit<CreateChatAutomationRequest, "enabled">
> & {
	organization_id: string;
};

/** Only enabled is editable after creation. Read other settings from the latest response. */
export type AutomationFormState =
	| { automation?: undefined; form: FormikProps<AutomationFormValues> }
	| {
			automation: ChatAutomation;
			form: FormikProps<UpdateChatAutomationRequest>;
	  };

type AutomationFormProps = AutomationFormState & {
	organizations: readonly Organization[];
	modelOptions: readonly ModelSelectorOption[];
	projects: readonly ChatProject[];
	chats: readonly Chat[];
	loadingModels: boolean;
	loadingProjects: boolean;
	loadingChats: boolean;
	hasMoreChats: boolean;
	loadingMoreChats: boolean;
	onLoadMoreChats: () => void;
	isPending: boolean;
	canSubmit: boolean;
	submitError: unknown;
	onCancel: () => void;
};

/** Renders a Formik-controlled automation from organization-scoped resource options. */
export const AutomationForm: React.FC<AutomationFormProps> = ({
	automation,
	form,
	organizations,
	modelOptions,
	projects,
	chats,
	loadingModels,
	loadingProjects,
	loadingChats,
	hasMoreChats,
	loadingMoreChats,
	onLoadMoreChats,
	isPending,
	canSubmit,
	submitError,
	onCancel,
}) => {
	const fieldsDisabled = isPending || Boolean(automation);
	const formRef = useRef<HTMLFormElement>(null);
	const errorRef = useRef<HTMLDivElement>(null);
	const focusedSubmit = useRef(0);
	useEffect(() => {
		if (
			form.isSubmitting ||
			form.isValidating ||
			focusedSubmit.current === form.submitCount
		) {
			return;
		}
		focusedSubmit.current = form.submitCount;
		const target =
			formRef.current?.querySelector<HTMLElement>('[aria-invalid="true"]') ??
			errorRef.current;
		const section = target?.closest("details");
		if (section) section.open = true;
		target?.focus();
	}, [form.isSubmitting, form.isValidating, form.submitCount]);
	const values = automation ? automation : form.values;
	const getField = automation
		? getFormHelpers(form)
		: getFormHelpers(form, submitError);

	return (
		<Form
			ref={formRef}
			direction="vertical"
			noValidate
			onSubmit={form.handleSubmit}
			className="gap-6 rounded-lg border border-border p-4 sm:p-6 md:gap-6"
		>
			{Boolean(submitError) && (
				<div ref={errorRef} tabIndex={-1}>
					<ErrorAlert error={submitError} showDebugDetail={false} />
				</div>
			)}
			<FormField
				field={getField("name", {
					maxLength: 128,
					measureLength: countCharacters,
				})}
				label="Name"
				value={values.name}
				required
				placeholder="Weekly update"
				readOnly={Boolean(automation)}
				disabled={isPending}
			/>
			<FormField
				field={getField("prompt")}
				label="Prompt"
				required
				control={(control) => (
					<Textarea
						{...form.getFieldProps("prompt")}
						value={values.prompt}
						{...control}
						rows={5}
						required
						placeholder="What should the agent do?"
						readOnly={Boolean(automation)}
						disabled={isPending}
					/>
				)}
			/>

			<div className="w-full max-w-72">
				<FormField
					field={getField("organization_id")}
					label="Organization"
					required
					control={(control) => (
						<OrganizationAutocomplete
							triggerClassName="disabled:text-content-secondary"
							{...control}
							required
							value={
								organizations.find(
									(org) => org.id === values.organization_id,
								) ?? null
							}
							options={organizations}
							onChange={(org) => {
								if (automation || !org || org.id === values.organization_id) {
									return;
								}
								void form.setValues({
									...form.values,
									organization_id: org.id,
									new_chat_model_config_id: "",
									project_id: "",
									target_chat_id: "",
								});
							}}
							disabled={fieldsDisabled}
						/>
					)}
				/>
			</div>
			<div className="divide-y divide-border rounded-lg border border-border">
				{automation?.kind === "mcp_event" ? (
					<AutomationFormSection title="Trigger" description="MCP event">
						<span className="wrap-anywhere">
							{automation.event?.event_name || "Event unavailable"}
						</span>
					</AutomationFormSection>
				) : (
					<ScheduleSection
						readOnly={Boolean(automation)}
						values={values}
						setFieldValue={form.setFieldValue}
						getField={getField}
						disabled={fieldsDisabled}
					/>
				)}
				<TargetSection
					automation={automation}
					values={values}
					setFieldValue={form.setFieldValue}
					getField={getField}
					modelOptions={modelOptions}
					projects={projects}
					chats={chats}
					loadingModels={loadingModels}
					loadingProjects={loadingProjects}
					loadingChats={loadingChats}
					hasMoreChats={hasMoreChats}
					loadingMoreChats={loadingMoreChats}
					onLoadMoreChats={onLoadMoreChats}
					disabled={fieldsDisabled}
				/>
			</div>
			<FormFooter>
				<Button
					type="button"
					variant="outline"
					onClick={onCancel}
					disabled={isPending}
				>
					Cancel
				</Button>
				<Button
					type="submit"
					disabled={isPending || !form.isValid || !canSubmit}
				>
					<Spinner loading={isPending} />
					{automation ? "Save changes" : "Create automation"}
				</Button>
			</FormFooter>
		</Form>
	);
};

type SectionProps = {
	values: AutomationFormValues | ChatAutomation;
	setFieldValue: (field: keyof AutomationFormValues, value: string) => void;
	disabled: boolean;
	getField: ReturnType<typeof getFormHelpers<AutomationFormValues>>;
};

type ScheduleSectionProps = SectionProps & { readOnly: boolean };
const ScheduleSection: React.FC<ScheduleSectionProps> = ({
	readOnly,
	values,
	setFieldValue,
	getField,
	disabled,
}) => {
	const cron = values.schedule_cron ?? "";
	let cronHint: string;
	try {
		cronHint = cronstrue.toString(cron);
	} catch {
		cronHint = "Enter a five-field cron expression.";
	}

	return (
		<AutomationFormSection
			title="Trigger"
			description={
				readOnly
					? "When this automation runs."
					: "Use five cron fields (minute, hour, day of month, month, day of week). Runs must be at least five minutes apart."
			}
		>
			<div className="grid min-w-0 items-start gap-4 sm:grid-cols-2">
				<FormField
					field={getField("schedule_cron", { helperText: cronHint })}
					label="Cron schedule"
					value={cron}
					required
					placeholder="0 9 * * 1-5"
					readOnly={readOnly}
					disabled={disabled && !readOnly}
				/>
				<AutomationSearchField
					field={getField("schedule_time_zone")}
					label="Time zone"
					required
					value={values.schedule_time_zone ?? ""}
					onChange={(value) => {
						setFieldValue("schedule_time_zone", value);
					}}
					options={timeZones.map((zone) => ({ value: zone, label: zone }))}
					placeholder="Select time zone"
					emptyMessage="No time zones found."
					disabled={disabled}
				/>
			</div>
		</AutomationFormSection>
	);
};

type NewChatFieldsProps = SectionProps &
	Pick<
		AutomationFormProps,
		| "automation"
		| "modelOptions"
		| "projects"
		| "loadingModels"
		| "loadingProjects"
	>;
type ExistingChatFieldsProps = SectionProps &
	Pick<
		AutomationFormProps,
		| "automation"
		| "chats"
		| "loadingChats"
		| "hasMoreChats"
		| "loadingMoreChats"
		| "onLoadMoreChats"
	>;
type TargetSectionProps = NewChatFieldsProps & ExistingChatFieldsProps;

const TargetSection: React.FC<TargetSectionProps> = (props) => {
	const { automation, values, setFieldValue, getField, disabled } = props;
	return (
		<AutomationFormSection
			title="Target"
			description={
				automation
					? "Where each run sends the prompt."
					: "Choose where each run sends the prompt."
			}
		>
			<FormFields>
				<FormField
					field={getField("target_mode")}
					label="Target mode"
					control={(control) => (
						<Select
							value={values.target_mode}
							onValueChange={(value: AutomationFormValues["target_mode"]) => {
								setFieldValue("target_mode", value);
							}}
							disabled={disabled}
						>
							<SelectTrigger {...control} className="disabled:opacity-100">
								<SelectValue />
							</SelectTrigger>
							<SelectContent>
								<SelectItem value="new_chat">Start a new chat</SelectItem>
								<SelectItem value="existing_chat">
									Use an existing chat
								</SelectItem>
							</SelectContent>
						</Select>
					)}
				/>
				{values.target_mode === "new_chat" ? (
					<NewChatFields {...props} />
				) : (
					<ExistingChatFields {...props} />
				)}
			</FormFields>
		</AutomationFormSection>
	);
};

const NewChatFields: React.FC<NewChatFieldsProps> = ({
	values,
	setFieldValue,
	getField,
	automation,
	modelOptions,
	projects,
	loadingModels,
	loadingProjects,
	disabled,
}) => {
	let placeholder = "Select model";
	if (loadingModels) placeholder = "Loading models…";
	else if (automation) placeholder = "Saved model unavailable";
	else if (modelOptions.length === 0) placeholder = "No models available.";
	return (
		<>
			<FormField
				field={getField("new_chat_model_config_id")}
				label="Model"
				required
				control={(control) => (
					<ModelSelector
						{...control}
						triggerAriaLabel="Model"
						options={modelOptions}
						value={values.new_chat_model_config_id ?? ""}
						onValueChange={(value) => {
							setFieldValue("new_chat_model_config_id", value);
						}}
						disabled={disabled || loadingModels}
						placeholder={placeholder}
						className={cn(
							"h-10 w-full shrink-0 justify-between gap-2 rounded-md px-3",
							"border border-solid border-border bg-transparent text-sm font-medium text-content-primary",
							"disabled:text-content-secondary not-aria-disabled:hover:bg-surface-secondary [&>svg]:size-icon-sm!",
						)}
					/>
				)}
			/>
			<AutomationSearchField
				field={getField("project_id")}
				label="Project"
				value={values.project_id ?? ""}
				onChange={(value) => {
					setFieldValue("project_id", value);
				}}
				options={projects.map((project) => ({
					value: project.id,
					label: project.name,
				}))}
				placeholder="None"
				allowNone
				emptyMessage="No projects found."
				disabled={disabled}
				loading={loadingProjects}
			/>
		</>
	);
};

const ExistingChatFields: React.FC<ExistingChatFieldsProps> = ({
	values,
	setFieldValue,
	getField,
	automation,
	chats,
	disabled,
	loadingChats,
	hasMoreChats,
	loadingMoreChats,
	onLoadMoreChats,
}) => {
	const targets = automation?.target_chat ? [automation.target_chat] : chats;
	return (
		<>
			<AutomationSearchField
				field={getField("target_chat_id")}
				label="Existing chat"
				required
				value={values.target_chat_id ?? ""}
				onChange={(value) => {
					setFieldValue("target_chat_id", value);
				}}
				options={targets.map((chat) => ({
					value: chat.id,
					label: chat.title || "Untitled chat",
				}))}
				placeholder="Select chat"
				emptyMessage={
					hasMoreChats
						? "No matches in loaded chats. Load more to keep searching."
						: "No active chats found."
				}
				disabled={disabled}
				loading={loadingChats}
				hasMore={!automation && hasMoreChats}
				loadingMore={loadingMoreChats}
				onLoadMore={onLoadMoreChats}
			/>
			{!automation && (
				<p className="text-sm text-content-secondary">
					Choose one of your active root chats. It keeps its model and project.
				</p>
			)}
		</>
	);
};

type AutomationFormSectionProps = {
	title: string;
	description: string;
	children: React.ReactNode;
};

const AutomationFormSection: React.FC<AutomationFormSectionProps> = ({
	title,
	description,
	children,
}) => (
	<details open className="group">
		<summary className="flex cursor-pointer list-none items-start gap-2 p-4 [&::-webkit-details-marker]:hidden">
			<ChevronRightIcon
				aria-hidden="true"
				className="mt-0.5 size-4 shrink-0 group-open:rotate-90"
			/>
			<span className="flex min-w-0 flex-col gap-1 text-sm">
				<span className="font-medium">{title}</span>
				<span className="text-content-secondary">{description}</span>
			</span>
		</summary>
		<div className="px-4 pb-4 sm:pl-10">{children}</div>
	</details>
);
