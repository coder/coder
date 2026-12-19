import { cn } from "cn";
import dayjs from "dayjs";
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { workspaceStreams } from "#/api/api";
import { getErrorMessage } from "#/api/errors";
import type {
	WorkspaceAgent,
	WorkspaceAgentMetadata,
} from "#/api/typesGenerated";
import { Skeleton } from "#/components/Skeleton/Skeleton";
import { toast } from "#/components/Toaster/toast";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";

type ItemStatus = "stale" | "valid" | "loading";

type AgentMetadataViewProps = {
	metadata: WorkspaceAgentMetadata[] | undefined;
	reconnecting?: boolean;
};

export const AgentMetadataView: React.FC<AgentMetadataViewProps> = ({
	metadata,
	reconnecting = false,
}) => {
	return (
		<section
			className={cn(
				"flex items-baseline flex-wrap gap-8 gap-y-4",
				metadata?.length === 0 && !reconnecting && "sr-only",
			)}
		>
			<span
				role="status"
				className="text-xs text-content-secondary empty:sr-only"
			>
				{reconnecting && "Reconnecting to agent metadata…"}
			</span>
			{metadata === undefined && !reconnecting && <AgentMetadataSkeleton />}
			{metadata?.map((m) => (
				<MetadataItem
					key={m.description.key}
					item={m}
					reconnecting={reconnecting}
				/>
			))}
		</section>
	);
};

type AgentMetadataProps = {
	agent: WorkspaceAgent;
	initialMetadata?: WorkspaceAgentMetadata[];
};

export const AgentMetadata: React.FC<AgentMetadataProps> = ({
	agent,
	initialMetadata,
}) => {
	if (initialMetadata !== undefined) {
		return <AgentMetadataView metadata={initialMetadata} />;
	}
	return <LiveAgentMetadata key={agent.id} agentId={agent.id} />;
};

type LiveAgentMetadataProps = { agentId: string };

const LiveAgentMetadata: React.FC<LiveAgentMetadataProps> = ({ agentId }) => {
	const [reconnecting, setReconnecting] = useState(false);
	const [activeMetadata, setActiveMetadata] =
		useState<WorkspaceAgentMetadata[]>();
	useEffect(() => {
		return workspaceStreams.watchAgentMetadata(agentId, {
			retryPolicy: { onRetryScheduled: () => setReconnecting(true) },
			onError(error) {
				if (error instanceof Error) {
					toast.error("Unable to process newest response from server.", {
						description: "Please try refreshing the page.",
					});
					return;
				}
				toast.error(getErrorMessage(error, "Unable to load agent metadata."));
			},
			onMessage(data) {
				setActiveMetadata(data);
				setReconnecting(false);
			},
		}).dispose;
	}, [agentId]);

	return (
		<AgentMetadataView metadata={activeMetadata} reconnecting={reconnecting} />
	);
};

const AgentMetadataSkeleton: React.FC = () => {
	return (
		<div className="flex items-baseline gap-12">
			<div className="leading-relaxed flex flex-col overflow-visible shrink-0">
				<Skeleton width={40} height={6} variant="text" />
				<Skeleton width={65} height={8} variant="text" />
			</div>

			<div className="leading-relaxed flex flex-col overflow-visible shrink-0">
				<Skeleton width={40} height={6} variant="text" />
				<Skeleton width={65} height={8} variant="text" />
			</div>

			<div className="leading-relaxed flex flex-col overflow-visible shrink-0">
				<Skeleton width={40} height={6} variant="text" />
				<Skeleton width={65} height={8} variant="text" />
			</div>
		</div>
	);
};

type MetadataItemProps = {
	item: WorkspaceAgentMetadata;
	reconnecting: boolean;
};

const MetadataItem: React.FC<MetadataItemProps> = ({ item, reconnecting }) => {
	const staleThreshold = Math.max(
		item.description.interval + item.description.timeout * 2,
		// In case there is intense backpressure, we give a little bit of slack.
		5,
	);

	const status: ItemStatus = (() => {
		const year = dayjs(item.result.collected_at).year();
		if (year <= 1970 || Number.isNaN(year)) {
			return "loading";
		}
		// There is a special circumstance for metadata with `interval: 0`. It is
		// expected that they run once and never again, so never display them as
		// stale.
		if (
			(reconnecting || item.result.age > staleThreshold) &&
			item.description.interval > 0
		) {
			return "stale";
		}
		return "valid";
	})();

	// Stale data is as good as no data. Plus, we want to build confidence in our
	// users that what's shown is real. If times aren't correctly synced this
	// could be buggy. But, how common is that anyways?
	const value =
		status === "loading" ? (
			<Skeleton width={65} height={12} variant="text" className="mt-1.5" />
		) : status === "stale" ? (
			<Tooltip>
				<StaticWidth className="max-w-64">
					<TooltipTrigger
						type="button"
						className="block max-w-full truncate text-sm text-content-secondary cursor-help focus-visible:outline-solid focus-visible:outline-2 focus-visible:outline-content-link"
						aria-label={`${item.description.display_name}: ${item.result.value}`}
					>
						{item.result.value || item.description.display_name}
					</TooltipTrigger>
				</StaticWidth>
				<TooltipContent side="bottom">
					This data is stale and no longer up to date
				</TooltipContent>
			</Tooltip>
		) : (
			<StaticWidth
				className={cn(
					"truncate max-w-64 text-sm text-content-success",
					item.result.error.length > 0 && "text-content-destructive",
				)}
			>
				{item.result.value}
			</StaticWidth>
		);

	return (
		<div className="leading-relaxed flex flex-col overflow-visible shrink-0">
			<div className="text-content-secondary truncate text-[13px]">
				{item.description.display_name}
			</div>
			<div>{value}</div>
		</div>
	);
};

const StaticWidth: React.FC<Omit<React.ComponentProps<"div">, "ref">> = ({
	children,
	...attrs
}) => {
	const ref = useRef<HTMLDivElement>(null);

	useLayoutEffect(() => {
		// Ignore this in storybook
		if (!ref.current || process.env.STORYBOOK === "true") {
			return;
		}

		// A min width keeps values from jittering as they change while still
		// letting user text spacing overrides widen the text.
		ref.current.style.minWidth = `${ref.current.getBoundingClientRect().width}px`;
	}, [children]);

	return (
		<div ref={ref} {...attrs}>
			{children}
		</div>
	);
};
