import { describe, expect, it } from "vitest";
import { activationLabel, setPeersText, shortId } from "./effective";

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
});
