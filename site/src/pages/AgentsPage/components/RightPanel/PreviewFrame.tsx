import escapeHTML from "lodash/escape";
import { RefreshCwIcon } from "lucide-react";
import { useEffect, useEffectEvent, useRef, useState } from "react";
import { useMutation, useQuery } from "react-query";
import { previewAddress, previewSignIn } from "#/api/queries/previews";
import type {
	AppPreviewSignInRequest,
	AppPreviewSignInResponse,
} from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Button } from "#/components/Button/Button";
import { Spinner } from "#/components/Spinner/Spinner";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { useProxy } from "#/contexts/ProxyContext";

// The message a preview host's signed-out page posts to the dashboard, from
// coderd/workspaceapps/preview.go.
const previewSignInNeeded = "coder-preview-sign-in-needed";

// New server permissions must not automatically apply to agent-initiated loads.
// Keep the toolbar copy in sync with the permissions this set excludes from previewhost.strictSandbox.
const restrictedSandboxTokens = new Set([
	"allow-scripts",
	"allow-same-origin",
	"allow-forms",
]);

type PreviewFrameProps = {
	workspaceId: string;
	/** The preview to show, through the selected workspace proxy. */
	preview: Omit<AppPreviewSignInRequest, "region_id">;
	title: string;
	restrictSandbox: boolean;
	onAllowDialogsAndDownloads?: () => void;
	/** Changing it reloads the frame. */
	revision?: number;
	/** Optional controls rendered in the toolbar next to Reload. */
	toolbarActions?: React.ReactNode;
};

/**
 * Shows a preview in a wrapper frame that keeps it on its own origin. The
 * frame loads the preview with the browser's preview session and signs in
 * only when the preview host says the session is missing.
 */
export const PreviewFrame: React.FC<PreviewFrameProps> = ({
	workspaceId,
	preview,
	title,
	restrictSandbox,
	onAllowDialogsAndDownloads,
	revision,
	toolbarActions,
}) => {
	const { proxy } = useProxy();
	const request = { ...preview, region_id: proxy.proxy?.id };
	const addressQuery = useQuery(previewAddress(workspaceId, request));
	const address = addressQuery.data;
	const [reloadCount, setReloadCount] = useState(0);

	return (
		<div className="flex size-full min-h-0 flex-col">
			<div className="flex shrink-0 flex-wrap items-center gap-x-2 border-b bg-surface-primary px-3 py-1 text-xs">
				{address && (
					<span className="min-w-0 max-w-full truncate font-medium text-content-primary">
						{new URL(address.origin).host}
					</span>
				)}
				<div className="ml-auto flex flex-wrap items-center justify-end gap-1">
					{restrictSandbox &&
						address &&
						(onAllowDialogsAndDownloads ? (
							<Tooltip>
								<TooltipTrigger asChild>
									<Button
										size="xs"
										variant="outline"
										onClick={onAllowDialogsAndDownloads}
									>
										Allow dialogs and downloads
									</Button>
								</TooltipTrigger>
								<TooltipContent>
									Dialogs and downloads are blocked because this preview opened
									automatically. Allowing them reloads the preview.
								</TooltipContent>
							</Tooltip>
						) : (
							<span className="text-content-secondary">
								Dialogs and downloads are blocked because this preview opened
								automatically.
							</span>
						))}
					{toolbarActions}
					<Button
						size="icon"
						variant="subtle"
						aria-label="Reload preview"
						onClick={() => {
							setReloadCount((count) => count + 1);
							if (addressQuery.isError) {
								void addressQuery.refetch();
							}
						}}
					>
						<RefreshCwIcon />
					</Button>
				</div>
			</div>
			{address ? (
				<SignInOnRequestFrame
					key={`${reloadCount}-${revision}-${restrictSandbox ? "restricted" : "full"}`}
					restrictSandbox={restrictSandbox}
					address={address}
					workspaceId={workspaceId}
					request={request}
					title={title}
				/>
			) : addressQuery.error ? (
				<div className="p-4">
					<ErrorAlert error={addressQuery.error} />
				</div>
			) : (
				<PreviewLoading />
			)}
		</div>
	);
};

type SignInOnRequestFrameProps = {
	restrictSandbox: boolean;
	address: AppPreviewSignInResponse;
	workspaceId: string;
	request: AppPreviewSignInRequest;
	title: string;
};

const SignInOnRequestFrame: React.FC<SignInOnRequestFrameProps> = ({
	address,
	restrictSandbox,
	workspaceId,
	request,
	title,
}) => {
	const frameRef = useRef<HTMLIFrameElement>(null);
	const signInRequested = useRef(false);
	const signInMutation = useMutation(previewSignIn(workspaceId));

	// Script in the preview can post the same message too, so each mount
	// signs in at most once.
	const handleMessage = useEffectEvent((event: MessageEvent) => {
		if (
			event.data !== previewSignInNeeded ||
			event.origin !== address.origin ||
			event.source !== frameRef.current?.contentWindow?.frames[0] ||
			signInRequested.current
		) {
			return;
		}
		signInRequested.current = true;
		signInMutation.mutate(request);
	});
	useEffect(() => {
		const listener = (event: MessageEvent) => handleMessage(event);
		window.addEventListener("message", listener);
		return () => window.removeEventListener("message", listener);
	}, []);

	if (signInMutation.error) {
		return (
			<div className="p-4">
				<ErrorAlert error={signInMutation.error} />
			</div>
		);
	}
	if (signInMutation.isPending) {
		return <PreviewLoading />;
	}
	const frame = signInMutation.data ?? address;
	// Automatically opened previews need explicit permission for dialogs and downloads.
	const sandbox = restrictSandbox
		? frame.sandbox
				.split(/[ \t\n\f\r]+/)
				.filter((token) => restrictedSandboxTokens.has(token.toLowerCase()))
				.join(" ")
		: frame.sandbox;
	return (
		<iframe
			ref={frameRef}
			srcDoc={wrapperHTML(frame, title)}
			title={title}
			sandbox={sandbox}
			className="min-h-0 w-full flex-1"
		/>
	);
};

const PreviewLoading: React.FC = () => (
	<div className="flex min-h-0 flex-1 items-center justify-center">
		<Spinner loading label="Loading preview" />
	</div>
);

// The preview's own CSP cannot stop it from navigating itself to another app,
// so the wrapper's frame-src keeps it on its origin. style-src allows only the
// inline style that sizes the frame, which default-src 'none' would block.
const wrapperHTML = (
	{ url, origin }: AppPreviewSignInResponse,
	title: string,
): string => {
	const policy = `default-src 'none'; style-src 'unsafe-inline'; frame-src ${origin}`;
	return [
		"<!doctype html>",
		`<meta http-equiv="Content-Security-Policy" content="${escapeHTML(policy)}">`,
		`<iframe src="${escapeHTML(url)}" title="${escapeHTML(title)}"`,
		' referrerpolicy="no-referrer"',
		' style="position:fixed;inset:0;width:100%;height:100%;border:0;background:#fff">',
		"</iframe>",
	].join("");
};
