import { describe, expect, it } from "vitest";
import { passCases } from "@/test/fixtures";
import {
	activationLabel,
	countsText,
	durationText,
	reconciliationLabel,
	reconciliationText,
	setPeersText,
	shortId,
} from "./effective";

// The phrases are the command line's (cmd/innerwall/workload_status.go),
// so the console and `innerwall workload status` name a set alike.
describe("effective-state words", () => {
	it("names a set by what it holds", () => {
		expect(
			setPeersText({
				kind: "selector",
				selector: { role: ["db"], env: ["prod", "lab"] },
				address_group: null,
				prefixes: [],
			}),
		).toBe("workloads env=prod|lab,role=db");
		expect(
			setPeersText({
				kind: "address-group",
				selector: null,
				address_group: { id: "g", name: "office" },
				prefixes: [],
			}),
		).toBe("address group office");
		expect(
			setPeersText({
				kind: "address-group",
				selector: null,
				address_group: { id: "g", name: "" },
				prefixes: [],
			}),
		).toBe("address group, since deleted");
		expect(
			setPeersText({
				kind: "prefixes",
				selector: null,
				address_group: null,
				prefixes: ["192.0.2.0/24", "198.51.100.0/24"],
			}),
		).toBe("prefixes 192.0.2.0/24 198.51.100.0/24");
		expect(setPeersText(null)).toBe("no longer persisted");
		expect(shortId("a4c9e0f1b2d3a4c9e0f1")).toBe("a4c9e0f1b2d3");
	});

	it("words each activation state the surface sends", () => {
		expect(activationLabel).toEqual({
			committed: "committed",
			"not-activated": "not activated",
			unknown: "unknown",
		});
	});

	// The reconciliation words are the command line's: the strings below
	// are the ones TestWorkloadStatusSpeaksTheReadModelsWords and
	// TestReconciliationWordsAreTheReadModels hold
	// `innerwall workload status` to.
	it("words each reconciliation state the surface sends by its name", () => {
		expect(reconciliationLabel).toEqual({
			pending: "pending",
			running: "running",
			complete: "complete",
			incomplete: "incomplete",
			unknown: "unknown",
		});
		const [pending] = passCases();
		expect(pending.pass && reconciliationText(pending.pass)).toBe(
			"pending against revision 4",
		);
	});

	it("lists a pass's counts and duration as the command line does", () => {
		const complete = passCases().find((c) => c.name === "complete")?.pass;
		expect(complete && countsText(complete.counts)).toBe(
			"examined 120, retained 101, skipped system 0, skipped ambiguous 4, revoked 12, revocations failed 1, deletions attempted 2, deletions succeeded 2, deletions failed 0",
		);
		for (const [ms, text] of [
			[0, "0 ms"],
			[999, "999 ms"],
			[1000, "1.0 s"],
			[1250, "1.2 s"],
			[1299, "1.2 s"],
			[61500, "61.5 s"],
		] as const) {
			expect(durationText(ms)).toBe(text);
		}
	});
});
