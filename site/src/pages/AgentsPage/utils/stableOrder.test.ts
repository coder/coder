import { describe, expect, it } from "vitest";
import { reconcileStableOrder } from "./stableOrder";

type Row = {
	readonly id: string;
	readonly label: string;
	readonly section: number;
};

const row = (id: string, label = id): Row => ({ id, label, section: 0 });

// Sections in display order, as in the sidebar grouped by status.
const sectionRow =
	(section: number) =>
	(id: string): Row => ({ id, label: id, section });
const working = sectionRow(0);
const idle = sectionRow(1);
const paused = sectionRow(2);

const getId = (r: Row) => r.id;

const keepCurrent = (_frozen: Row, current: Row) => current;

const showsNone = () => false;

const sectionIndexOf = (r: Row) => r.section;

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
				sectionIndexOf,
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
					sectionIndexOf,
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
					sectionIndexOf,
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
					sectionIndexOf,
				),
			),
		).toEqual(["a", "b", "c", "d"]);
	});

	it("shows a new row after the last row of its own section", () => {
		// d ends the idle section, so it shows above the paused row p. e would
		// push the idle row b down, and w would start a section above every
		// kept row, so both are held back.
		expect(
			ids(
				reconcileStableOrder(
					[idle("a"), idle("b"), paused("p")],
					[
						working("w"),
						idle("a"),
						idle("e"),
						idle("b"),
						idle("d"),
						paused("p"),
					],
					getId,
					keepCurrent,
					showsNone,
					sectionIndexOf,
				),
			),
		).toEqual(["a", "b", "d", "p"]);
	});

	it("holds back a new section above a kept row that moved up", () => {
		// b, kept in its frozen paused section, started a turn and moved up,
		// so i comes after every kept row in `items`, but its idle section
		// would show above b.
		const keepSection = (frozen: Row, current: Row) => ({
			...current,
			section: frozen.section,
		});
		expect(
			ids(
				reconcileStableOrder(
					[working("a"), paused("b")],
					[working("b"), working("a"), idle("i")],
					getId,
					keepSection,
					showsNone,
					sectionIndexOf,
				),
			),
		).toEqual(["a", "b"]);
	});
});
