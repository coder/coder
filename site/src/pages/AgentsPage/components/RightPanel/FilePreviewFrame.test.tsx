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
import { FilePreviewFrame } from "./FilePreviewFrame";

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

const renderFilePreview = (visible = true) => {
	const queryClient = createTestQueryClient();
	const wrap = (isVisible: boolean) => (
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
				<FilePreviewFrame
					workspaceId={workspaceId}
					preview={filePreviewRequest}
					title="File preview"
					visible={isVisible}
				/>
			</ProxyContext>
		</QueryClientProvider>
	);
	const view = render(wrap(visible));
	return {
		...view,
		setVisible: (next: boolean) => view.rerender(wrap(next)),
	};
};

afterEach(() => {
	vi.restoreAllMocks();
});

describe("FilePreviewFrame", () => {
	it("reloads only when the server revision changes, not on initial snapshot or unchanged reconnect", async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true });
		try {
			vi.spyOn(API.experimental, "getPreviewAddress").mockResolvedValue(
				watchablePreviewAddress,
			);

			const sockets: ReturnType<typeof createMockSocket>[] = [];
			vi.spyOn(apiModule, "watchAppPreview").mockImplementation(() => {
				const socket = createMockSocket();
				sockets.push(socket);
				return socket as unknown as ReturnType<
					typeof apiModule.watchAppPreview
				>;
			});

			renderFilePreview(true);
			const initialFrame = await screen.findByTitle("File preview");
			expect(sockets).toHaveLength(1);

			// Initial revision snapshot should not remount the freshly loaded iframe.
			act(() => {
				sockets[0].emit("open");
				sockets[0].emit("message", {
					parsedMessage: { revision: "rev-1" },
					parseError: undefined,
				});
			});
			expect(screen.getByTitle("File preview")).toBe(initialFrame);

			// Network blip + reconnect with the same revision should not reload.
			act(() => {
				sockets[0].emit("close", { code: 1006 });
				vi.advanceTimersByTime(1500);
			});
			expect(sockets).toHaveLength(2);
			act(() => {
				sockets[1].emit("open");
				sockets[1].emit("message", {
					parsedMessage: { revision: "rev-1" },
					parseError: undefined,
				});
			});
			expect(screen.getByTitle("File preview")).toBe(initialFrame);

			// A new revision remounts the iframe.
			act(() => {
				sockets[1].emit("message", {
					parsedMessage: { revision: "rev-2" },
					parseError: undefined,
				});
			});
			const reloadedFrame = screen.getByTitle("File preview");
			expect(reloadedFrame).not.toBe(initialFrame);

			// Close code 4004 stops reconnect retries.
			act(() => {
				sockets[1].emit("close", { code: 4004 });
				vi.advanceTimersByTime(15000);
			});
			expect(sockets).toHaveLength(2);
		} finally {
			vi.useRealTimers();
		}
	});

	it("closes the watcher while hidden or toggled off, and reloads on return only if revision changed", async () => {
		vi.spyOn(API.experimental, "getPreviewAddress").mockResolvedValue(
			watchablePreviewAddress,
		);

		const sockets: ReturnType<typeof createMockSocket>[] = [];
		vi.spyOn(apiModule, "watchAppPreview").mockImplementation(() => {
			const socket = createMockSocket();
			sockets.push(socket);
			return socket as unknown as ReturnType<typeof apiModule.watchAppPreview>;
		});

		const { setVisible } = renderFilePreview(true);
		const initialFrame = await screen.findByTitle("File preview");
		expect(sockets).toHaveLength(1);

		act(() => {
			sockets[0].emit("open");
			sockets[0].emit("message", {
				parsedMessage: { revision: "rev-1" },
				parseError: undefined,
			});
		});

		// Hiding the tab closes the watcher.
		setVisible(false);
		expect(sockets[0].close).toHaveBeenCalledTimes(1);

		// Returning to the tab reconnects and reloads because the revision changed while hidden.
		setVisible(true);
		expect(sockets).toHaveLength(2);
		act(() => {
			sockets[1].emit("open");
			sockets[1].emit("message", {
				parsedMessage: { revision: "rev-2" },
				parseError: undefined,
			});
		});
		const afterReturnFrame = screen.getByTitle("File preview");
		expect(afterReturnFrame).not.toBe(initialFrame);

		// Toggling auto-refresh off closes the watcher; toggling back on reconnects.
		const toggle = screen.getByRole("switch", { name: "Auto-refresh" });
		expect(toggle).toBeChecked();
		await userEvent.click(toggle);
		expect(toggle).not.toBeChecked();
		expect(sockets[1].close).toHaveBeenCalledTimes(1);

		await userEvent.click(toggle);
		expect(toggle).toBeChecked();
		expect(sockets).toHaveLength(3);
	});

	it("does not open a watcher or render the switch when the preview is not watchable", async () => {
		vi.spyOn(API.experimental, "getPreviewAddress").mockResolvedValue(
			MockPreviewAddressResponse,
		);
		const watchSpy = vi.spyOn(apiModule, "watchAppPreview");

		renderFilePreview(true);
		await screen.findByTitle("File preview");
		expect(watchSpy).not.toHaveBeenCalled();
		expect(
			screen.queryByRole("switch", { name: "Auto-refresh" }),
		).not.toBeInTheDocument();
	});
});
