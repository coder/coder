import { EllipsisVerticalIcon, RefreshCcwIcon } from "lucide-react";
import { useEffect, useState } from "react";
import { useQuery } from "react-query";
import { externalAuthProvider } from "#/api/queries/externalAuth";
import type {
	ExternalAuthLink,
	ExternalAuthLinkProvider,
	ListUserExternalAuthResponse,
} from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Avatar } from "#/components/Avatar/Avatar";
import { Button } from "#/components/Button/Button";
import {
	DropdownMenu,
	DropdownMenuContent,
	DropdownMenuItem,
	DropdownMenuTrigger,
} from "#/components/DropdownMenu/DropdownMenu";
import { Loader } from "#/components/Loader/Loader";
import { Spinner } from "#/components/Spinner/Spinner";
import {
	Table,
	TableBody,
	TableCell,
	TableHead,
	TableHeader,
	TableRow,
} from "#/components/Table/Table";
import { TableEmpty } from "#/components/TableEmpty/TableEmpty";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import type { ExternalAuthPollingState } from "#/hooks/useExternalAuth";

type ExternalAuthPageViewProps = {
	isLoading: boolean;
	getAuthsError?: unknown;
	unlinked: number;
	auths?: ListUserExternalAuthResponse;
	onUnlinkExternalAuth: (provider: ExternalAuthLinkProvider) => void;
	onValidateExternalAuth: (provider: string) => void;
};

export const ExternalAuthPageView: React.FC<ExternalAuthPageViewProps> = ({
	isLoading,
	getAuthsError,
	auths,
	unlinked,
	onUnlinkExternalAuth,
	onValidateExternalAuth,
}) => {
	if (getAuthsError) {
		// Nothing to show if there is an error
		return <ErrorAlert error={getAuthsError} />;
	}

	if (isLoading || !auths) {
		return <Loader />;
	}

	return (
		<Table>
			<TableHeader>
				<TableRow>
					<TableHead>Application</TableHead>
					<TableHead>
						<span aria-hidden className="sr-only">
							Link to connect
						</span>
					</TableHead>
					<TableHead className="w-[1%]" />
				</TableRow>
			</TableHeader>
			<TableBody>
				{auths.providers === null || auths.providers?.length === 0 ? (
					<TableEmpty message="No providers have been configured" />
				) : (
					auths.providers?.map((app) => (
						<ExternalAuthRow
							key={app.id}
							app={app}
							unlinked={unlinked}
							link={auths.links.find((l) => l.provider_id === app.id)}
							onUnlinkExternalAuth={() => {
								onUnlinkExternalAuth(app);
							}}
							onValidateExternalAuth={() => {
								onValidateExternalAuth(app.id);
							}}
						/>
					))
				)}
			</TableBody>
		</Table>
	);
};

type ExternalAuthRowProps = {
	app: ExternalAuthLinkProvider;
	link?: ExternalAuthLink;
	unlinked: number;
	onUnlinkExternalAuth: () => void;
	onValidateExternalAuth: () => void;
};

const ExternalAuthRow: React.FC<ExternalAuthRowProps> = ({
	app,
	unlinked,
	link,
	onUnlinkExternalAuth,
	onValidateExternalAuth,
}) => {
	const name = app.display_name || app.id || app.type;
	const authURL = `/external-auth/${app.id}`;

	const {
		externalAuth,
		externalAuthPollingState,
		refetch,
		startPollingExternalAuth,
	} = useExternalAuth(app.id, unlinked);

	const authenticated = externalAuth
		? externalAuth.authenticated
		: (link?.authenticated ?? false);

	return (
		<TableRow key={app.id}>
			<TableCell>
				<div className="flex items-center gap-2">
					<Avatar variant="icon" src={app.display_icon} fallback={name} />
					<span className="font-semibold">{name}</span>
					{/*
					 * If the link is authenticated and has a refresh token, show that it will automatically
					 * attempt to authenticate when the token expires.
					 */}
					{link?.has_refresh_token && authenticated && (
						<Tooltip>
							<TooltipTrigger asChild>
								<RefreshCcwIcon className="size-3" />
							</TooltipTrigger>
							<TooltipContent side="right" className="max-w-xs">
								Authentication token will automatically refresh when expired.
							</TooltipContent>
						</Tooltip>
					)}
					{link?.validate_error && (
						<span>
							<span className="pl-[1em] text-content-destructive">Error: </span>
							{link?.validate_error}
						</span>
					)}
				</div>
			</TableCell>
			<TableCell className="text-right">
				<Button
					disabled={authenticated || externalAuthPollingState === "polling"}
					onClick={() => {
						window.open(authURL, "_blank", "width=900,height=600");
						startPollingExternalAuth();
					}}
				>
					<Spinner loading={externalAuthPollingState === "polling"} />
					{authenticated ? "Authenticated" : "Click to login"}
				</Button>
			</TableCell>
			<TableCell>
				<DropdownMenu>
					<DropdownMenuTrigger asChild>
						<Button
							size="icon-lg"
							variant="subtle"
							aria-label={`Open menu for ${name}`}
						>
							<EllipsisVerticalIcon aria-hidden="true" />
						</Button>
					</DropdownMenuTrigger>
					<DropdownMenuContent align="end">
						<DropdownMenuItem
							onClick={async () => {
								onValidateExternalAuth();
								// This is kinda jank. It does a refetch of the thing
								// it just validated... But we need to refetch to update the
								// login button. And the 'onValidateExternalAuth' does the
								// message display.
								await refetch();
							}}
						>
							Test validate&hellip;
						</DropdownMenuItem>
						<DropdownMenuItem
							className="text-content-destructive focus:text-content-destructive"
							onClick={async () => {
								onUnlinkExternalAuth();
								await refetch();
							}}
						>
							Unlink&hellip;
						</DropdownMenuItem>
					</DropdownMenuContent>
				</DropdownMenu>
			</TableCell>
		</TableRow>
	);
};

const POLLING_TIMEOUT_MS = 60_000;
const POLLING_INTERVAL_MS = 1_000;

const getPollingState = (
	pollingStartedAt: number | undefined,
	authenticated: boolean | undefined,
	now: number,
): ExternalAuthPollingState => {
	if (pollingStartedAt === undefined || authenticated) {
		return "idle";
	}
	if (now - pollingStartedAt >= POLLING_TIMEOUT_MS) {
		return "abandoned";
	}
	return "polling";
};

// useExternalAuth handles the polling of the auth to update the button.
const useExternalAuth = (providerID: string, unlinked: number) => {
	const [pollingStartedAt, setPollingStartedAt] = useState<number>();

	const startPollingExternalAuth = () => {
		setPollingStartedAt(Date.now());
	};

	const {
		data: externalAuth,
		refetch,
		dataUpdatedAt,
		errorUpdatedAt,
	} = useQuery({
		...externalAuthProvider(providerID),
		refetchInterval: (query) => {
			const now = Math.max(
				query.state.dataUpdatedAt,
				query.state.errorUpdatedAt,
			);
			const state = getPollingState(
				pollingStartedAt,
				query.state.data?.authenticated,
				now,
			);
			if (state === "polling") {
				return POLLING_INTERVAL_MS;
			}
			return false;
		},
	});

	useEffect(() => {
		if (unlinked > 0) {
			void refetch();
		}
	}, [refetch, unlinked]);

	const externalAuthPollingState = getPollingState(
		pollingStartedAt,
		externalAuth?.authenticated,
		Math.max(dataUpdatedAt, errorUpdatedAt),
	);

	return {
		startPollingExternalAuth,
		externalAuth,
		externalAuthPollingState,
		refetch,
	};
};
