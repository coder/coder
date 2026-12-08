import type { Meta, StoryObj } from "@storybook/react-vite";
import { QueryClient, QueryClientProvider } from "react-query";
import { DetailedError } from "#/api/errors";
import { chatDiffContents } from "#/api/queries/chats";
import { RemoteDiffPanel } from "./RemoteDiffPanel";

const meta: Meta<typeof RemoteDiffPanel> = {
	component: RemoteDiffPanel,
	args: {
		chatId: "story-chat",
		chatInputRef: { current: null },
		diffStyle: "unified",
		isExpanded: false,
		remoteRef: {
			remote_origin: "https://github.example.com/acme/project",
			git_branch: "feature",
		},
	},
	decorators: [
		(Story) => (
			<div className="h-96 w-[700px]">
				<Story />
			</div>
		),
	],
};

export default meta;

type Story = StoryObj<typeof RemoteDiffPanel>;

export const CachedDiffWithRefreshError: Story = {
	play: async ({ args, mount }) => {
		const client = new QueryClient({
			defaultOptions: { queries: { refetchOnMount: false } },
		});
		const query = chatDiffContents(args.chatId, args.remoteRef);
		client.setQueryData(query.queryKey, {
			chat_id: args.chatId,
			diff: "diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n@@ -1 +1 @@\n-old\n+new\n",
		});
		await client.prefetchQuery({
			...query,
			queryFn: () =>
				Promise.reject(
					new DetailedError(
						"Could not refresh the diff.",
						"Showing the last loaded changes.",
					),
				),
		});
		await mount(
			<QueryClientProvider client={client}>
				<RemoteDiffPanel {...args} />
			</QueryClientProvider>,
		);
	},
};
