import { act, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClientProvider } from "react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import * as apiModule from "#/api/api";
import { API } from "#/api/api";
import type { AppPreviewSignInRequest } from "#/api/typesGenerated";
import { getPreferredProxy, ProxyContext } from "#/contexts/ProxyContext";
import { MockPreviewAddressResponse } from "#/testHelpers/chatEntities";
import { MockHealthyWildWorkspaceProxy } from "#/testHelpers/entities";
import { createTestQueryClient } from "#/testHelpers/renderHelpers";
import { WatchedPreviewFrame } from "./WatchedPreviewFrame";

const workspaceId = "workspace-1";
const watchablePreviewAddress = {
	...MockPreviewAddressResponse,
	watchable: true,
};
const filePreviewRequest: Omit<AppPreviewSignInRequest, "region_id"> = {
	agent_name: "main",
	preview_slug: "preview--0123abcd",
};

const createMockSocket = () => {
	const listeners = new Map<string, Set<(...args: unknown[]) => void>>();
	return {
		addEventListener: (type: string, cb: (...args: unknown[]) => void) => {
			const set = listeners.get(type) ?? new Set();
			set.add(cb);
			listeners.set(type, set);
		},
		removeEventListener: vi.fn(),
		close: vi.fn(),
		emit: (type: string, payload?: unknown) => {
			for (const cb of listeners.get(type) ?? []) {
				cb(payload);
			}
		},
	};
};

const renderWatchedPreview = (visible = true, reloadCount = 0) => {
	const queryClient = createTestQueryClient();
	const wrap = (isVisible: boolean, nextReloadCount: number) => (
		<QueryClientProvider client={queryClient}>
			<ProxyContext
				value={{
					proxy: getPreferredProxy(
						[MockHealthyWildWorkspaceProxy],
						MockHealthyWildWorkspaceProxy,
					),
					proxies: [MockHealthyWildWorkspaceProxy],
					proxyLatencies: {},
					latenciesLoaded: true,
					isLoading: false,
					isFetched: true,
					setProxy: vi.fn(),
					clearProxy: vi.fn(),
					refetchProxyLatencies: () => new Date(),
				}}
			>
				<WatchedPreviewFrame
					workspaceId={workspaceId}
					preview={filePreviewRequest}
					title="File preview"
					visible={isVisible}
					reloadCount={nextReloadCount}
				/>
			</ProxyContext>
		</QueryClientProvider>
	);
	let curVisible = visible;
	let curReloadCount = reloadCount;
	const view = render(wrap(curVisible, curReloadCount));
	return {
		...view,
		setVisible: (next: boolean) => {
			curVisible = next;
			view.rerender(wrap(curVisible, curReloadCount));
		},
		setReloadCount: (next: number) => {
			curReloadCount = next;
			view.rerender(wrap(curVisible, curReloadCount));
		},
	};
};

const setupWatchMocks = () => {
	vi.spyOn(API.experimental, "getPreviewAddress").mockResolvedValue(
		watchablePreviewAddress,
	);
	const sockets: ReturnType<typeof createMockSocket>[] = [];
	vi.spyOn(apiModule, "watchAppPreview").mockImplementation(() => {
		const socket = createMockSocket();
		sockets.push(socket);
		return socket as unknown as ReturnType<typeof apiModule.watchAppPreview>;
	});
	return sockets;
};

const emitRevision = (
	socket: ReturnType<typeof createMockSocket>,
	revision: string,
	opts?: { open?: boolean; truncated?: boolean },
) => {
	act(() => {
		if (opts?.open) {
			socket.emit("open");
		}
		socket.emit("message", {
			parsedMessage: { revision, truncated: opts?.truncated },
			parseError: undefined,
		});
	});
};

afterEach(() => {
	vi.restoreAllMocks();
});

describe("WatchedPreviewFrame", () => {
	it("reloads only when the server revision changes, not on initial snapshot or unchanged reconnect", async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true });
		try {
			const sockets = setupWatchMocks();

			renderWatchedPreview(true);
			const initialFrame = await screen.findByTitle("File preview");
			expect(sockets).toHaveLength(1);

			emitRevision(sockets[0], "rev-1", { open: true });
			expect(screen.getByTitle("File preview")).toBe(initialFrame);

			act(() => {
				sockets[0].emit("close", { code: 1006 });
			});
			expect(
				screen.getByRole("switch", { name: "Auto-refresh (reconnecting)" }),
			).toBeChecked();
			act(() => {
				vi.advanceTimersByTime(1500);
			});
			expect(sockets).toHaveLength(2);
			emitRevision(sockets[1], "rev-1", { open: true });
			expect(screen.getByTitle("File preview")).toBe(initialFrame);
			expect(
				screen.getByRole("switch", { name: "Auto-refresh" }),
			).toBeChecked();

			emitRevision(sockets[1], "rev-2");
			const reloadedFrame = screen.getByTitle("File preview");
			expect(reloadedFrame).not.toBe(initialFrame);

			act(() => {
				sockets[1].emit("close", { code: 4004 });
				vi.advanceTimersByTime(15000);
			});
			expect(sockets).toHaveLength(2);
			expect(screen.queryByRole("switch")).toBeNull();
		} finally {
			vi.useRealTimers();
		}
	});

	it("closes the watcher while hidden or toggled off, preserves toggle across reloads, and reloads on return if revision changed", async () => {
		const sockets = setupWatchMocks();

		const { setVisible, setReloadCount } = renderWatchedPreview(true);
		const initialFrame = await screen.findByTitle("File preview");
		expect(sockets).toHaveLength(1);

		emitRevision(sockets[0], "rev-1", { open: true });

		setVisible(false);
		expect(sockets[0].close).toHaveBeenCalledTimes(1);

		setVisible(true);
		expect(sockets).toHaveLength(2);
		emitRevision(sockets[1], "rev-2", { open: true, truncated: true });
		const afterReturnFrame = screen.getByTitle("File preview");
		expect(afterReturnFrame).not.toBe(initialFrame);

		const toggle = screen.getByRole("switch", {
			name: "Auto-refresh (partial)",
		});
		expect(toggle).toBeChecked();
		await userEvent.click(toggle);
		expect(toggle).not.toBeChecked();
		expect(sockets[1].close).toHaveBeenCalledTimes(1);

		setReloadCount(1);
		const afterReloadFrame = screen.getByTitle("File preview");
		expect(afterReloadFrame).not.toBe(afterReturnFrame);
		expect(toggle).not.toBeChecked();

		await userEvent.click(toggle);
		expect(toggle).toBeChecked();
		expect(sockets).toHaveLength(3);
		// First revision received after a reloadCount bump while disconnected
		// becomes the new baseline without remounting the iframe a second time.
		emitRevision(sockets[2], "rev-3", { open: true });
		expect(screen.getByTitle("File preview")).toBe(afterReloadFrame);
		emitRevision(sockets[2], "rev-4");
		const afterRev4Frame = screen.getByTitle("File preview");
		expect(afterRev4Frame).not.toBe(afterReloadFrame);

		// A reloadCount bump while already connected does not drop the next edit.
		setReloadCount(2);
		const afterReload2Frame = screen.getByTitle("File preview");
		expect(afterReload2Frame).not.toBe(afterRev4Frame);
		expect(sockets).toHaveLength(3);
		emitRevision(sockets[2], "rev-5");
		expect(screen.getByTitle("File preview")).not.toBe(afterReload2Frame);
	});

	it("does not open a watcher or render the switch when the preview is not watchable", async () => {
		vi.spyOn(API.experimental, "getPreviewAddress").mockResolvedValue(
			MockPreviewAddressResponse,
		);
		const watchSpy = vi.spyOn(apiModule, "watchAppPreview");

		renderWatchedPreview(true);
		await screen.findByTitle("File preview");
		expect(watchSpy).not.toHaveBeenCalled();
		expect(screen.queryByRole("switch")).toBeNull();
	});
});
