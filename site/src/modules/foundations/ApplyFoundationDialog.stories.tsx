import type { Meta, StoryObj } from "@storybook/react-vite";
import { screen, spyOn, userEvent } from "storybook/test";
import { API } from "#/api/api";
import {
	foundationImpactKey,
	foundationVersionKey,
} from "#/api/queries/foundations";
import type { FoundationImpact } from "#/api/typesGenerated";
import {
	MockDefaultOrganization,
	MockFoundation,
	MockFoundationApplying,
	MockFoundationImpact,
	MockFoundationOlderVersion,
	MockFoundationPlanBuild,
	MockFoundationRestoredVersion,
	MockFoundationUnplannedImpact,
	MockFoundationVersion,
	MockTemplate,
	MockTemplateVersion,
	mockApiError,
} from "#/testHelpers/entities";
import { ApplyFoundationDialog } from "./ApplyFoundationDialog";

const meta: Meta<typeof ApplyFoundationDialog> = {
	title: "modules/foundations/ApplyFoundationDialog",
	component: ApplyFoundationDialog,
	args: {
		foundation: MockFoundation,
		organizationName: MockDefaultOrganization.name,
		open: true,
		onClose: () => {},
		versionId: MockFoundationVersion.id,
		canPlan: true,
	},
};

export default meta;
type Story = StoryObj<typeof ApplyFoundationDialog>;

const mockAttachedOnlyImpact: FoundationImpact = {
	...MockFoundationImpact,
	templates: MockFoundationImpact.templates.filter(
		(template) => template.associated,
	),
};

export const MatchingPlan: Story = {
	parameters: {
		queries: [
			{
				key: foundationVersionKey(MockFoundation.id, MockFoundationVersion.id),
				data: MockFoundationVersion,
			},
			{
				key: foundationImpactKey(
					MockFoundation.id,
					"apply",
					MockFoundationVersion.id,
				),
				data: mockAttachedOnlyImpact,
			},
		],
	},
};

export const ReviewedPlan: Story = {
	args: { versionId: undefined, planBuild: MockFoundationPlanBuild },
	parameters: {
		queries: [
			{
				key: foundationVersionKey(MockFoundation.id, MockFoundationVersion.id),
				data: MockFoundationVersion,
			},
			{
				key: foundationImpactKey(
					MockFoundation.id,
					"apply",
					MockFoundationVersion.id,
				),
				data: mockAttachedOnlyImpact,
			},
		],
	},
};

export const NoPlanWithDependentWorkspaces: Story = {
	parameters: {
		queries: [
			{
				key: foundationVersionKey(MockFoundation.id, MockFoundationVersion.id),
				data: MockFoundationVersion,
			},
			{
				key: foundationImpactKey(
					MockFoundation.id,
					"apply",
					MockFoundationVersion.id,
				),
				data: MockFoundationUnplannedImpact,
			},
		],
	},
};

export const TemplatesLosingCoverage: Story = {
	parameters: {
		queries: [
			{
				key: foundationVersionKey(MockFoundation.id, MockFoundationVersion.id),
				data: MockFoundationVersion,
			},
			{
				key: foundationImpactKey(
					MockFoundation.id,
					"apply",
					MockFoundationVersion.id,
				),
				data: MockFoundationImpact,
			},
		],
	},
};

export const UnresolvedReferences: Story = {
	parameters: {
		queries: [
			{
				key: foundationVersionKey(MockFoundation.id, MockFoundationVersion.id),
				data: MockFoundationVersion,
			},
			{
				key: foundationImpactKey(
					MockFoundation.id,
					"apply",
					MockFoundationVersion.id,
				),
				data: {
					...mockAttachedOnlyImpact,
					references: [
						...MockFoundationImpact.references,
						{
							template_id: MockTemplate.id,
							template_version_id: "test-unresolved-template-version",
							output_names: [],
							resolved: false,
						},
					],
				},
			},
		],
	},
};

export const RetainedTemplates: Story = {
	parameters: {
		queries: [
			{
				key: foundationVersionKey(MockFoundation.id, MockFoundationVersion.id),
				data: MockFoundationVersion,
			},
			{
				key: foundationImpactKey(
					MockFoundation.id,
					"apply",
					MockFoundationVersion.id,
				),
				data: {
					...mockAttachedOnlyImpact,
					templates: [
						...mockAttachedOnlyImpact.templates,
						{
							template_id: "test-switched-template",
							template_name: "gpu-workspaces",
							associated: false,
							in_last_apply: false,
							running: 0,
							stopped: 4,
							other: 0,
						},
					],
					references: [
						{
							template_id: MockTemplate.id,
							template_version_id: MockTemplateVersion.id,
							output_names: ["allowed_cidrs", "cache_password"],
							resolved: true,
						},
					],
				},
			},
		],
	},
};

export const RestoredVersion: Story = {
	args: {
		versionId: MockFoundationRestoredVersion.id,
		restoredFrom: MockFoundationOlderVersion,
	},
	parameters: {
		queries: [
			{
				key: foundationVersionKey(
					MockFoundation.id,
					MockFoundationRestoredVersion.id,
				),
				data: MockFoundationRestoredVersion,
			},
			{
				key: foundationImpactKey(
					MockFoundation.id,
					"apply",
					MockFoundationRestoredVersion.id,
				),
				data: {
					...MockFoundationUnplannedImpact,
					version_id: MockFoundationRestoredVersion.id,
				},
			},
		],
	},
};

export const LoadingImpact: Story = {
	parameters: {
		queries: [
			{
				key: foundationVersionKey(MockFoundation.id, MockFoundationVersion.id),
				data: MockFoundationVersion,
			},
		],
	},
	beforeEach: () => {
		spyOn(API.experimental, "getFoundationImpact").mockReturnValue(
			new Promise(() => {}),
		);
	},
};

export const ImpactError: Story = {
	parameters: {
		queries: [
			{
				key: foundationVersionKey(MockFoundation.id, MockFoundationVersion.id),
				data: MockFoundationVersion,
			},
		],
	},
	beforeEach: () => {
		spyOn(API.experimental, "getFoundationImpact").mockRejectedValue(
			mockApiError({ message: "Internal error assessing foundation impact." }),
		);
	},
};

export const Conflict: Story = {
	parameters: {
		queries: [
			{
				key: foundationVersionKey(MockFoundation.id, MockFoundationVersion.id),
				data: MockFoundationVersion,
			},
			{
				key: foundationImpactKey(
					MockFoundation.id,
					"apply",
					MockFoundationVersion.id,
				),
				data: mockAttachedOnlyImpact,
			},
		],
	},
	beforeEach: () => {
		// The conflict refetches the impact.
		spyOn(API.experimental, "getFoundationImpact").mockResolvedValue(
			mockAttachedOnlyImpact,
		);
		spyOn(API.experimental, "createFoundationBuild").mockRejectedValue({
			...mockApiError({
				message: "The reviewed Plan is stale.",
				detail:
					"The foundation's state changed after the Plan ran. Run a new Plan and review it.",
			}),
			status: 409,
		});
	},
	// Submits the Apply so the screenshot shows how a conflict is explained.
	play: async () => {
		await userEvent.click(await screen.findByRole("button", { name: "Apply" }));
	},
};

export const InvalidRequest: Story = {
	parameters: {
		queries: [
			{
				key: foundationVersionKey(MockFoundation.id, MockFoundationVersion.id),
				data: MockFoundationVersion,
			},
			{
				key: foundationImpactKey(
					MockFoundation.id,
					"apply",
					MockFoundationVersion.id,
				),
				data: mockAttachedOnlyImpact,
			},
		],
	},
	beforeEach: () => {
		spyOn(API.experimental, "createFoundationBuild").mockRejectedValue({
			...mockApiError({
				message: "The reviewed Plan is of a different version.",
			}),
			status: 400,
		});
	},
	// Submits the Apply so the screenshot shows how invalid input is explained.
	play: Conflict.play,
};

export const ReferencesFromSeveralVersions: Story = {
	parameters: {
		queries: [
			{
				key: foundationVersionKey(MockFoundation.id, MockFoundationVersion.id),
				data: MockFoundationVersion,
			},
			{
				key: foundationImpactKey(
					MockFoundation.id,
					"apply",
					MockFoundationVersion.id,
				),
				data: {
					...mockAttachedOnlyImpact,
					references: [
						{
							template_id: MockTemplate.id,
							template_version_id: MockTemplateVersion.id,
							output_names: ["allowed_cidrs"],
							resolved: true,
						},
						{
							template_id: MockTemplate.id,
							template_version_id: "test-older-template-version",
							output_names: ["allowed_cidrs", "cache_password"],
							resolved: true,
						},
						{
							template_id: MockTemplate.id,
							template_version_id: "test-module-template-version",
							output_names: [],
							resolved: false,
						},
						{
							template_id: MockTemplate.id,
							template_version_id: "test-dynamic-template-version",
							output_names: [],
							resolved: false,
						},
					],
				},
			},
		],
	},
};

export const BlockedAfterOpening: Story = {
	args: { foundation: MockFoundationApplying },
	parameters: {
		queries: [
			{
				key: foundationVersionKey(MockFoundation.id, MockFoundationVersion.id),
				data: MockFoundationVersion,
			},
			{
				key: foundationImpactKey(
					MockFoundation.id,
					"apply",
					MockFoundationVersion.id,
				),
				data: mockAttachedOnlyImpact,
			},
		],
	},
};
