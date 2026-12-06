import { renderHook } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { useStableOrder } from "./useStableOrder";

type Row = { readonly id: string; readonly label: string };

const row = (id: string, label = id): Row => ({ id, label });

const ids = (rows: readonly Row[]) => rows.map((r) => r.id);

type Props = {
	readonly items: readonly Row[];
	readonly frozen: boolean;
	readonly resetKey?: string;
};

const renderStableOrder = (initialProps: Props) =>
	renderHook(
		({ items, frozen, resetKey }: Props) =>
			useStableOrder(items, { getId: (r) => r.id, frozen, resetKey }),
		{ initialProps },
	);

describe("useStableOrder", () => {
	it("keeps the frozen order and updates row contents in place", () => {
		const { result, rerender } = renderStableOrder({
			items: [row("a"), row("b"), row("c")],
			frozen: true,
		});

		rerender({
			items: [row("c", "c updated"), row("a"), row("b")],
			frozen: true,
		});

		expect(result.current).toEqual([row("a"), row("b"), row("c", "c updated")]);
	});

	it("drops removed rows and inserts new rows after their predecessor", () => {
		const { result, rerender } = renderStableOrder({
			items: [row("a"), row("b"), row("c")],
			frozen: true,
		});

		// The real order moves c to the top, removes b, and adds d before
		// everything and e after c.
		rerender({
			items: [row("d"), row("c"), row("e"), row("a")],
			frozen: true,
		});
		expect(ids(result.current)).toEqual(["d", "a", "c", "e"]);

		// Rows added while frozen keep their place as the real order changes.
		rerender({
			items: [row("a"), row("e"), row("c"), row("d")],
			frozen: true,
		});
		expect(ids(result.current)).toEqual(["d", "a", "c", "e"]);
	});

	it("applies the real order once unfrozen", () => {
		const { result, rerender } = renderStableOrder({
			items: [row("a"), row("b")],
			frozen: true,
		});
		rerender({ items: [row("b"), row("a")], frozen: true });
		expect(ids(result.current)).toEqual(["a", "b"]);

		rerender({ items: [row("b"), row("a")], frozen: false });
		expect(ids(result.current)).toEqual(["b", "a"]);

		// The next freeze starts from the order shown when it begins.
		rerender({ items: [row("b"), row("a")], frozen: true });
		rerender({ items: [row("a"), row("b")], frozen: true });
		expect(ids(result.current)).toEqual(["b", "a"]);
	});

	it("restarts the frozen order when the reset key changes", () => {
		const { result, rerender } = renderStableOrder({
			items: [row("a"), row("b")],
			frozen: true,
			resetKey: "unread",
		});

		rerender({ items: [row("b"), row("a")], frozen: true, resetKey: "all" });

		expect(ids(result.current)).toEqual(["b", "a"]);
	});
});
