import { describe, expect, it } from "vitest";
import { reconcileStableOrder } from "./stableOrder";

type Row = { readonly id: string; readonly label: string };

const row = (id: string, label = id): Row => ({ id, label });

const getId = (r: Row) => r.id;

const keepCurrent = (_frozen: Row, current: Row) => current;

const showsNone = () => false;

const ids = (rows: readonly Row[]) => rows.map(getId);

describe("reconcileStableOrder", () => {
	it("keeps the frozen order and uses each row's current contents", () => {
		expect(
			reconcileStableOrder(
				[row("a"), row("b"), row("c")],
				[row("c", "c updated"), row("a"), row("b")],
				getId,
				keepCurrent,
				showsNone,
			),
		).toEqual([row("a"), row("b"), row("c", "c updated")]);
	});

	it("drops removed rows and holds back new rows that would push a kept row down", () => {
		// The current order moves c to the top, removes b, and adds d before
		// everything and e after c, which is the last kept row.
		expect(
			ids(
				reconcileStableOrder(
					[row("a"), row("b"), row("c")],
					[row("d"), row("c"), row("e"), row("a")],
					getId,
					keepCurrent,
					showsNone,
				),
			),
		).toEqual(["a", "c", "e"]);
	});

	it("shows a new row that showsWhileFrozen accepts after its predecessor", () => {
		expect(
			ids(
				reconcileStableOrder(
					[row("a"), row("b"), row("c")],
					[row("d"), row("c"), row("e"), row("a")],
					getId,
					keepCurrent,
					(r) => r.id === "d",
				),
			),
		).toEqual(["d", "a", "c", "e"]);
	});
});
