import { describe, expect, it } from "vitest";
import { reconcileStableOrder } from "./stableOrder";

type Row = {
	readonly id: string;
	readonly label: string;
	readonly section: string;
};

const row = (id: string, label = id, section = ""): Row => ({
	id,
	label,
	section,
});

const getId = (r: Row) => r.id;

const keepCurrent = (_frozen: Row, current: Row) => current;

const showsNone = () => false;

const sectionOf = (r: Row) => r.section;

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
				sectionOf,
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
					sectionOf,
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
					sectionOf,
				),
			),
		).toEqual(["d", "a", "c", "e"]);
	});

	it("shows new rows after every kept row when the last kept row moved up", () => {
		// c started a turn and moved to the top, then the next page added d.
		expect(
			ids(
				reconcileStableOrder(
					[row("a"), row("b"), row("c")],
					[row("c"), row("a"), row("b"), row("d")],
					getId,
					keepCurrent,
					showsNone,
					sectionOf,
				),
			),
		).toEqual(["a", "b", "c", "d"]);
	});

	it("shows a new row after the last kept row of its own section", () => {
		// d ends the idle section, so it shows above the paused row p. e would
		// push the idle row b down, and w starts a section above every kept
		// row, so both are held back.
		const idle = (id: string) => row(id, id, "idle");
		expect(
			ids(
				reconcileStableOrder(
					[idle("a"), idle("b"), row("p", "p", "paused")],
					[
						row("w", "w", "working"),
						idle("a"),
						idle("e"),
						idle("b"),
						idle("d"),
						row("p", "p", "paused"),
					],
					getId,
					keepCurrent,
					showsNone,
					sectionOf,
				),
			),
		).toEqual(["a", "b", "d", "p"]);
	});
});
