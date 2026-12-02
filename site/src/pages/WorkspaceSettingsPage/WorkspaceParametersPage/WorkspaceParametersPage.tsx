import { useEffect, useEffectEvent, useMemo, useRef, useState } from "react";
import { useMutation, useQuery } from "react-query";
import { useNavigate, useSearchParams } from "react-router";
import { API } from "#/api/api";
import { DetailedError } from "#/api/errors";
import type {
	DynamicParametersRequest,
	DynamicParametersResponse,
	Workspace,
	WorkspaceBuildParameter,
} from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { ConfirmDialog } from "#/components/Dialog/ConfirmDialog/ConfirmDialog";
import { EmptyState } from "#/components/EmptyState/EmptyState";
import { InfoTooltip } from "#/components/InfoTooltip/InfoTooltip";
import { Link } from "#/components/Link/Link";
import { Loader } from "#/components/Loader/Loader";
import {
	SettingsHeader,
	SettingsHeaderDescription,
	SettingsHeaderTitle,
} from "#/components/SettingsHeader/SettingsHeader";
import { TooltipMessage } from "#/components/Tooltip/Tooltip";
import type { WorkspacePermissions } from "#/modules/workspaces/permissions";
import { docs } from "#/utils/docs";
import { pageTitle } from "#/utils/page";
import type { AutofillBuildParameter } from "#/utils/richParameters";
import { useWorkspaceSettings } from "../useWorkspaceSettings";
import { WorkspaceParametersPageView } from "./WorkspaceParametersPageView";

const resolveTemplateVersionId = (
	workspace: Workspace,
	permissions: WorkspacePermissions | undefined,
	requestedVersionId: string | null,
): string | undefined => {
	// Whether the active version is required depends on permissions, so avoid
	// loading a version that may be rejected.
	if (!permissions) {
		return undefined;
	}

	// Users who cannot bypass the requirement can only build the active
	// version, so ignore any requested or current version.
	if (
		workspace.template_require_active_version &&
		!permissions.updateWorkspaceVersion
	) {
		return workspace.template_active_version_id;
	}

	return requestedVersionId ?? workspace.latest_build.template_version_id;
};

const WorkspaceParametersPage: React.FC = () => {
	const { permissions, workspace } = useWorkspaceSettings();
	const navigate = useNavigate();
	const [searchParams] = useSearchParams();
	const templateVersionId = resolveTemplateVersionId(
		workspace,
		permissions,
		searchParams.get("templateVersionId"),
	);

	const [confirmingRestart, setConfirmingRestart] = useState<{
		open: boolean;
		buildParameters?: WorkspaceBuildParameter[];
	}>({ open: false });

	// autofill the form with the workspace build parameters from the latest build
	//  CLEANUP(bad-vibes): raw query options
	const {
		data: latestBuildParameters,
		isLoading: latestBuildParametersLoading,
	} = useQuery({
		queryKey: ["workspaceBuilds", workspace.latest_build.id, "parameters"],
		queryFn: () => API.getWorkspaceBuildParameters(workspace.latest_build.id),
	});

	const [latestResponse, setLatestResponse] =
		useState<DynamicParametersResponse | null>(null);
	// The current expected response ID.  Starts at -1 because the backend sends
	// an initial message when the web socket is connected with -1.
	const wsResponseId = useRef<number>(-1);
	const ws = useRef<WebSocket | null>(null);
	const [wsError, setWsError] = useState<Error | null>(null);
	const [settledSocketKey, setSettledSocketKey] = useState<string>();
	let socketKey: string | undefined;
	if (templateVersionId) {
		socketKey = `${templateVersionId}:${workspace.owner_id}`;
	}
	const isConnecting =
		socketKey !== undefined && settledSocketKey !== socketKey;
	// The expected ID of the init message, so we can wait until the initial
	// parameters have gone through before rendering the form.
	const [initId, setInitId] = useState(Number.NaN);

	// Parameters from the latest build, formatted as auto-fill parameters.
	const autofillParameters: AutofillBuildParameter[] =
		latestBuildParameters?.map((p) => ({
			...p,
			source: "active_build",
		})) ?? [];

	// sendMessage increments the ID and sends the form values on the web socket
	// and returns true.  If the socket is not open, it does not increment the ID
	// and returns false.
	const sendMessage = (formValues: Record<string, string>): boolean => {
		const request: DynamicParametersRequest = {
			id: wsResponseId.current + 1,
			owner_id: workspace.owner_id,
			inputs: formValues,
		};
		if (ws.current && ws.current.readyState === WebSocket.OPEN) {
			wsResponseId.current = wsResponseId.current + 1;
			ws.current.send(JSON.stringify(request));
			return true;
		}
		if (ws.current) {
			console.error(
				"Tried to send message but the web socket state is %s",
				ws.current.readyState,
				request,
			);
		}
		return false;
	};

	// Send the initial parameters if necessary and mark the ID of the response we
	// need to wait for until we can finally render the form with the right state.
	const sendInitialParameters = useEffectEvent(() => {
		if (latestBuildParametersLoading || !Number.isNaN(initId)) {
			return;
		}
		if (autofillParameters.length > 0) {
			const values = Object.fromEntries(
				autofillParameters.map((afp) => [afp.name, afp.value]),
			);
			if (!sendMessage(values)) {
				return;
			}
		}
		// If there were no parameters to send, this will end up just using the
		// response we already have.  Otherwise it will wait for the next response.
		setInitId(wsResponseId.current);
	});

	// Send the build parameters once we get them.
	useEffect(() => {
		// sendInitialParameters already makes this check but the linter complains
		// if the dependency is not used.
		if (!latestBuildParametersLoading) {
			sendInitialParameters();
		}
	}, [latestBuildParametersLoading]);

	useEffect(() => {
		if (!templateVersionId) return;

		const key = `${templateVersionId}:${workspace.owner_id}`;
		// CLEANUP(bad-vibes): raw api call
		const socket = API.templateVersionDynamicParameters(
			templateVersionId,
			workspace.owner_id,
			{
				onOpen: () => {
					if (ws.current === socket) {
						setSettledSocketKey(key);
					}
					// If we already have the build parameters, send them now.
					sendInitialParameters();
				},
				// Record the latest message every time we get one from the web
				// socket.  Stale responses are discarded.
				onMessage: (response: DynamicParametersResponse) => {
					if (response.id >= wsResponseId.current) {
						setLatestResponse(response);
					}
				},
				onError: (error) => {
					if (ws.current === socket) {
						setSettledSocketKey(key);
						setWsError(error);
					}
				},
				onClose: () => {
					if (ws.current === socket) {
						setSettledSocketKey(key);
						setWsError(
							new DetailedError(
								"Websocket connection for dynamic parameters unexpectedly closed.",
								"Refresh the page to reset the form.",
							),
						);
					}
				},
			},
		);

		ws.current = socket;

		return () => {
			socket.close();
		};
	}, [templateVersionId, workspace.owner_id]);

	const startWithParameters = useMutation({
		mutationFn: (buildParameters: WorkspaceBuildParameter[]) =>
			API.postWorkspaceBuild(workspace.id, {
				transition: "start",
				template_version_id: templateVersionId,
				rich_parameter_values: buildParameters,
				reason: "dashboard",
			}),
		onSuccess: () => {
			navigate(`/@${workspace.owner_name}/${workspace.name}`);
		},
	});

	const restartWithParameters = useMutation({
		mutationFn: async (buildParameters: WorkspaceBuildParameter[]) => {
			const stopBuild = await API.stopWorkspace(workspace.id);
			const awaitedStopBuild = await API.waitForBuild(stopBuild);

			// If the restart is canceled halfway through, make sure we bail
			if (awaitedStopBuild?.status === "canceled") {
				return;
			}

			return API.postWorkspaceBuild(workspace.id, {
				transition: "start",
				template_version_id: templateVersionId,
				rich_parameter_values: buildParameters,
				reason: "dashboard",
			});
		},
		onSuccess: () => {
			navigate(`/@${workspace.owner_name}/${workspace.name}`);
		},
	});

	const canChangeVersions = Boolean(permissions?.updateWorkspaceVersion);

	const handleSubmit = (values: {
		rich_parameter_values: WorkspaceBuildParameter[];
	}) => {
		if (!latestResponse?.parameters) {
			return;
		}

		// Only submit mutable parameters
		const onlyMutableValues = latestResponse.parameters
			.filter((p) => p.mutable)
			.map((p) => {
				const value = values.rich_parameter_values.find(
					(v) => v.name === p.name,
				);
				if (!value) {
					throw new Error(`Missing value for parameter ${p.name}`);
				}
				return value;
			});

		// We only enable the button to navigate to this page if the workspace can
		// accept new jobs, but if the workspace is in any pending state (user
		// manually loaded the page or workspace state changed after load) then we
		// could still submit a build that will fail.
		if (workspace.latest_build.status === "running") {
			setConfirmingRestart({ open: true, buildParameters: onlyMutableValues });
		} else {
			startWithParameters.mutate(onlyMutableValues);
		}
	};

	const { parameters } = latestResponse ?? {};
	const sortedParams = useMemo(() => {
		if (!parameters) {
			return [];
		}
		return [...parameters].sort((a, b) => a.order - b.order);
	}, [parameters]);

	const error =
		wsError || startWithParameters.error || restartWithParameters.error;

	// Some of these checks conceptually overlap, but opting to be explicit.
	const isLoading =
		latestBuildParametersLoading ||
		!latestResponse ||
		Number.isNaN(initId) ||
		latestResponse.id < initId ||
		isConnecting;

	let submitLabel = "Update and start";
	if (restartWithParameters.isPending) {
		submitLabel = "Stopping workspace";
	} else if (startWithParameters.isPending) {
		submitLabel = "Starting workspace";
	} else if (workspace.latest_build.status === "running") {
		submitLabel = "Update and restart";
	}

	return (
		<div className="flex flex-col gap-12">
			<title>{pageTitle(workspace.name, "Parameters")}</title>

			<SettingsHeader>
				<SettingsHeaderTitle
					tooltip={
						<InfoTooltip>
							<TooltipMessage>
								Dynamic Parameters enhances Coder's existing parameter system
								with real-time validation, conditional parameter behavior, and
								richer input types.
								<br />
								<Link
									size="sm"
									href={docs("/templates/extending-templates/parameters")}
									target="_blank"
									rel="noreferrer"
								>
									View docs
								</Link>
							</TooltipMessage>
						</InfoTooltip>
					}
				>
					Parameters
				</SettingsHeaderTitle>
				<SettingsHeaderDescription>
					Update the build parameters for this workspace.
				</SettingsHeaderDescription>
			</SettingsHeader>

			{Boolean(error) && <ErrorAlert error={error} />}

			{isLoading ? (
				<Loader />
			) : sortedParams.length > 0 ? (
				<WorkspaceParametersPageView
					templateVersionId={templateVersionId}
					workspace={workspace}
					autofillParameters={autofillParameters}
					canChangeVersions={canChangeVersions}
					parameters={sortedParams}
					diagnostics={latestResponse?.diagnostics ?? []}
					isSubmitting={
						startWithParameters.isPending || restartWithParameters.isPending
					}
					submitLabel={submitLabel}
					onSubmit={handleSubmit}
					onCancel={() =>
						navigate(`/@${workspace.owner_name}/${workspace.name}`)
					}
					sendMessage={sendMessage}
				/>
			) : (
				<EmptyState
					className="border rounded-md"
					message="This workspace has no parameters"
					cta={
						<Link
							href={docs("/templates/extending-templates/parameters")}
							target="_blank"
							rel="noreferrer"
						>
							Learn more about parameters
						</Link>
					}
				/>
			)}

			<ConfirmDialog
				type="info"
				hideCancel={false}
				open={confirmingRestart.open}
				onConfirm={() => {
					restartWithParameters.mutate(confirmingRestart.buildParameters ?? []);
					setConfirmingRestart({ open: false });
				}}
				onClose={() => setConfirmingRestart({ open: false })}
				title="Restart your workspace?"
				confirmText="Restart"
				description={
					<>
						Restarting your workspace will stop all running processes and{" "}
						<strong>delete non-persistent data</strong>.
					</>
				}
			/>
		</div>
	);
};

export default WorkspaceParametersPage;
