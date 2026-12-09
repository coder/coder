import { describe, expect, it } from "vitest";
import { reconcileStableOrder } from "./stableOrder";

type Row = { readonly id: string; readonly label: string };

const row = (id: string, label = id): Row => ({ id, label });

const getId = (r: Row) => r.id;

const keepCurrent = (_frozen: Row, current: Row) => current;

const ids = (rows: readonly Row[]) => rows.map(getId);

describe("reconcileStableOrder", () => {
	it("keeps the frozen order and uses each row's current contents", () => {
		expect(
			reconcileStableOrder(
				[row("a"), row("b"), row("c")],
				[row("c", "c updated"), row("a"), row("b")],
				getId,
				keepCurrent,
			),
		).toEqual([row("a"), row("b"), row("c", "c updated")]);
	});

	it("drops removed rows and inserts new rows after their predecessor", () => {
		// The current order moves c to the top, removes b, and adds d before
		// everything and e after c.
		expect(
			ids(
				reconcileStableOrder(
					[row("a"), row("b"), row("c")],
					[row("d"), row("c"), row("e"), row("a")],
					getId,
					keepCurrent,
				),
			),
		).toEqual(["d", "a", "c", "e"]);
	});
});
