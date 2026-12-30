import { isAxiosError } from "axios";
import { ArrowLeftIcon } from "lucide-react";
import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "react-query";
import { Link, Navigate, useNavigate, useParams } from "react-router";
import { getErrorMessage } from "#/api/errors";
import {
	aiProvider,
	aiProviderKeyFor,
	deleteAIProviderMutation,
	updateAIProviderMutation,
} from "#/api/queries/aiProviders";
import { Avatar } from "#/components/Avatar/Avatar";
import { Badge } from "#/components/Badge/Badge";
import { Button } from "#/components/Button/Button";
import { DeleteDialog } from "#/components/Dialog/DeleteDialog/DeleteDialog";
import { stringifyFilter } from "#/components/Filter/filterQuery";
import { Loader } from "#/components/Loader/Loader";
import { SettingsHeaderTitle } from "#/components/SettingsHeader/SettingsHeader";
import { Switch } from "#/components/Switch/Switch";
import { toast } from "#/components/Toaster/toast";
import { PROVIDER_FILTER_KEY } from "#/modules/aiModels/ModelsFilter";
import { getProviderIcon } from "#/modules/aiModels/ProviderIcon";
import { pageTitle } from "#/utils/page";
import { ProviderForm } from "../components/ProviderForm";
import {
	aiProviderToFormValues,
	bedrockExternalId,
	getProviderDisplayType,
	hasBedrockStoredCredentials,
	isBedrockProvider,
	providerFormValuesToTest,
	providerFormValuesToUpdate,
} from "../components/providerFormApiMap";

const BACK_HREF = "/ai/settings/providers";

const UpdateProviderPageView: React.FC = () => {
	const { providerId } = useParams<{ providerId: string }>();
	const queryClient = useQueryClient();
	const navigate = useNavigate();

	const [deleteDialogOpen, setDeleteDialogOpen] = useState(false);

	const providerQuery = useQuery({
		...aiProvider(providerId ?? ""),
		enabled: Boolean(providerId),
	});

	const provider = providerQuery.data;
	// Claude Platform has no stored AWS credential fields. Its API key pool
	// is the only optional persisted credential and is detected directly.
	const providerUsesApiKeys =
		provider !== undefined &&
		!isBedrockProvider(provider) &&
		provider.type !== "copilot";

	const updateMutation = useMutation(
		updateAIProviderMutation(queryClient, providerId ?? ""),
	);

	const deleteMutation = useMutation(
		deleteAIProviderMutation(queryClient, providerId ?? ""),
	);

	// Rendered into every non-redirect return so the document title reflects
	// the provider as soon as we know it; falls back to a placeholder while
	// the query is in flight.
	const title = (
		<title>
			{pageTitle(
				(provider?.display_name || provider?.name) ?? "Loading...",
				"AI providers",
			)}
		</title>
	);

	if (!providerId) {
		return <Navigate to={BACK_HREF} replace />;
	}

	if (providerQuery.isLoading) {
		return (
			<>
				{title}
				<Loader fullscreen />
			</>
		);
	}

	if (providerQuery.isError) {
		const status = isAxiosError(providerQuery.error)
			? providerQuery.error.response?.status
			: undefined;
		if (status === 404) {
			return <Navigate to={BACK_HREF} replace />;
		}
		return (
			<>
				{title}
				<div className="flex flex-col gap-4">
					<p className="text-content-secondary">
						{getErrorMessage(providerQuery.error, "Failed to load provider.")}
					</p>
					<Link to={BACK_HREF} className="-ml-3">
						<Button variant="subtle">
							<ArrowLeftIcon />
							<span>Back to providers</span>
						</Button>
					</Link>
				</div>
			</>
		);
	}

	if (!provider) {
		return <Navigate to={BACK_HREF} replace />;
	}

	const hasSavedApiKey = providerUsesApiKeys && provider.api_keys.length > 0;

	return (
		<>
			{title}
			<div className="flex justify-between items-center">
				<Link to={BACK_HREF} className="-ml-3">
					<Button variant="subtle">
						<ArrowLeftIcon />
						<span>Back to providers</span>
					</Button>
				</Link>
				<Button
					type="button"
					variant="destructive"
					disabled={updateMutation.isPending || deleteMutation.isPending}
					onClick={() => {
						setDeleteDialogOpen(true);
					}}
				>
					<span>Delete</span>
				</Button>
			</div>
			<div className="flex flex-col gap-6 pt-6">
				<div className="flex items-center gap-4 min-w-0">
					<Avatar
						variant="icon"
						size="lg"
						src={
							provider.icon || getProviderIcon(getProviderDisplayType(provider))
						}
					/>
					<SettingsHeaderTitle>
						<span className="block min-w-0 truncate">
							{provider.display_name || provider.name}
						</span>
					</SettingsHeaderTitle>
					{!provider.enabled && <Badge variant="default">Disabled</Badge>}
				</div>
				<div className="flex items-center justify-between w-full">
					<p className="text-sm text-content-secondary m-0">
						Add or update models for this provider.{" "}
						<Link
							to={{
								pathname: "/ai/settings/models",
								search: new URLSearchParams({
									filter: stringifyFilter({
										[PROVIDER_FILTER_KEY]: provider.name,
									}),
								}).toString(),
							}}
							className="text-content-link no-underline hover:underline"
						>
							Model settings
						</Link>
					</p>
					<div className="flex items-center gap-2">
						<Switch
							checked={provider.enabled}
							onCheckedChange={(checked) => {
								updateMutation.mutate(
									{ enabled: checked },
									{
										onSuccess: (updated) => {
											queryClient.setQueryData(
												aiProviderKeyFor(providerId),
												updated,
											);
											toast.success(
												`Provider "${updated.display_name || updated.name}" ${checked ? "enabled" : "disabled"}.`,
											);
										},
									},
								);
							}}
							disabled={updateMutation.isPending}
							aria-label="Provider enabled"
						/>
						<span className="text-sm">Enable</span>
					</div>
				</div>
				<div className="border p-6 rounded-lg">
					<ProviderForm
						editing
						key={provider.id}
						awsSavedAccessCredentials={hasBedrockStoredCredentials(provider)}
						awsExternalId={bedrockExternalId(provider)}
						hasSavedApiKey={hasSavedApiKey}
						// The single-key field shows only the first key; entering a replacement replaces the whole pool.
						// TODO: Support per-key editing: https://linear.app/codercom/issue/AIGOV-419
						savedApiKeyMask={provider.api_keys[0]?.masked}
						initialValues={aiProviderToFormValues(provider)}
						isLoading={updateMutation.isPending}
						submitError={updateMutation.error}
						getTestRequest={(values) =>
							providerFormValuesToTest(values, provider)
						}
						onSubmit={async (values) => {
							const request = providerFormValuesToUpdate(values, provider);
							try {
								const updated = await updateMutation.mutateAsync(request);
								queryClient.setQueryData(aiProviderKeyFor(providerId), updated);
								toast.success(
									`Provider "${updated.display_name || updated.name}" updated.`,
								);
							} catch (error) {
								toast.error(
									getErrorMessage(
										error,
										`Failed to update provider "${provider.display_name || provider.name}".`,
									),
								);
							}
						}}
					/>
				</div>
				<DeleteDialog
					key={provider.name}
					isOpen={deleteDialogOpen}
					title="Delete provider"
					entity="provider"
					name={provider.name}
					confirmLoading={deleteMutation.isPending}
					onCancel={() => {
						setDeleteDialogOpen(false);
					}}
					onConfirm={() => {
						deleteMutation.mutate(undefined, {
							onSuccess: () => {
								toast.success(
									`Provider "${provider.display_name || provider.name}" deleted.`,
								);
								setDeleteDialogOpen(false);
								void navigate(BACK_HREF, { replace: true });
							},
							onError: (error) => {
								toast.error(
									getErrorMessage(
										error,
										`Failed to delete provider "${provider.display_name || provider.name}".`,
									),
								);
							},
						});
					}}
				/>
			</div>
		</>
	);
};

export default UpdateProviderPageView;
