import type { Meta, StoryObj } from "@storybook/react-vite";
import { userEvent, within } from "storybook/test";
import { linkToFoundation } from "#/modules/navigation";
import {
	MockDefaultOrganization,
	MockFoundation,
	MockFoundationFileTree,
	MockFoundationNeedsReconciliation,
	MockFoundationOlderVersion,
	MockFoundationVersion,
	MockFoundationWithoutVersions,
	mockApiError,
} from "#/testHelpers/entities";
import {
	FoundationFilesPageView,
	FoundationVersionNotFound,
} from "./FoundationFilesPageView";

const versionsPath = `${linkToFoundation(MockDefaultOrganization.name, MockFoundation.name)}/versions`;

const meta: Meta<typeof FoundationFilesPageView> = {
	title: "pages/FoundationPage/FoundationFilesPageView",
	component: FoundationFilesPageView,
	args: {
		foundation: MockFoundation,
		version: MockFoundationVersion,
		versionsPath,
		fileTree: MockFoundationFileTree,
		filesError: undefined,
		onFileTreeChange: () => {},
		activePath: "modules/network/main.tf",
		onActivePathChange: () => {},
		hasUnsavedChanges: false,
		focusSaveButton: false,
		onSaveButtonFocused: () => {},
		canEdit: true,
		canPlan: true,
		canApply: true,
		isSaveDialogOpen: false,
		onSaveDialogOpenChange: () => {},
		isSaving: false,
		saveError: undefined,
		onSave: () => {},
		isPlanning: false,
		onPlan: () => {},
		onApply: () => {},
	},
};

export default meta;
type Story = StoryObj<typeof FoundationFilesPageView>;

export const NestedModule: Story = {};

export const OlderVersion: Story = {
	args: { version: MockFoundationOlderVersion, activePath: "main.tf" },
};

export const ReadOnly: Story = {
	args: { canEdit: false, canPlan: false },
};

export const UnsavedChanges: Story = {
	args: { hasUnsavedChanges: true },
	// Hovers Plan so the screenshot shows why it is unavailable.
	play: async ({ canvasElement }) => {
		await userEvent.hover(
			within(canvasElement).getByRole("button", { name: "Plan this version" }),
		);
	},
};

export const SaveDialog: Story = {
	args: { hasUnsavedChanges: true, isSaveDialogOpen: true },
};

export const Saving: Story = {
	args: { hasUnsavedChanges: true, isSaveDialogOpen: true, isSaving: true },
};

export const Planning: Story = {
	args: { isPlanning: true },
};

const stateFileError =
	"Invalid foundation archive: terraform.tfstate: archives must not contain Terraform state files, since Coder manages state for foundations.";

export const ValidationError: Story = {
	args: {
		fileTree: { ...MockFoundationFileTree, "terraform.tfstate": "{}" },
		hasUnsavedChanges: true,
		saveError: mockApiError({
			message: stateFileError,
			validations: [{ field: "file_id", detail: stateFileError }],
		}),
	},
};

export const ApplyBlocked: Story = {
	args: { foundation: MockFoundationNeedsReconciliation },
	// Hovers Apply so the screenshot shows why it is unavailable.
	play: async ({ canvasElement }) => {
		await userEvent.hover(
			within(canvasElement).getByRole("button", {
				name: "Apply this version…",
			}),
		);
	},
};

export const NoVersions: Story = {
	args: {
		foundation: MockFoundationWithoutVersions,
		version: undefined,
		fileTree: {},
		activePath: undefined,
	},
	// Hovers Plan so the screenshot shows why it is unavailable.
	play: async ({ canvasElement }) => {
		await userEvent.hover(
			within(canvasElement).getByRole("button", { name: "Plan this version" }),
		);
	},
};

export const NoVersionsReadOnly: Story = {
	args: {
		foundation: MockFoundationWithoutVersions,
		version: undefined,
		fileTree: {},
		activePath: undefined,
		canEdit: false,
		canPlan: false,
		canApply: false,
	},
};

export const Loading: Story = {
	args: { fileTree: undefined },
};

export const LoadError: Story = {
	args: {
		fileTree: undefined,
		filesError: mockApiError({ message: "File not found." }),
	},
};

export const VersionNotFound: Story = {
	render: () => (
		<FoundationVersionNotFound
			versionName="missing-version"
			versionsPath={versionsPath}
		/>
	),
};
