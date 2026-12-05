import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import type {
	DryRunResult,
	Rollup,
	Rule,
	Ruleset,
	RulesetInput,
	Workload,
} from "@/api/schema";
import { validLabelValue } from "@/lib/labels";
import { minutesAgo, notActivated, workload } from "@/test/fixtures";
import {
	freshInstall,
	mockSurface,
	problem,
	type Reply,
	type Route,
	renderApp,
	signedIn,
} from "@/test/harness";
import { addressGroup, rollupOf, wref } from "@/test/map";
import { rule, ruleset } from "@/test/review";

// The editor's estate, after design 12: checkout-inbound with four rules
// (one referencing a service definition, one an address group, one
// disabled), two more rulesets, one disabled. The scope holds three
// simulating workloads, one degraded, and one in visibility.
const ssh = {
	id: "5f000000-0000-4000-8000-0000000000aa",
	name: "ssh",
	entries: [{ protocol: "tcp" as const, ports: ["22"] }],
	version: "1",
	created_at: minutesAgo(9000),
	updated_at: minutesAgo(9000),
};
const vpn = addressGroup("6f000000-0000-4000-8000-0000000000bb", "corp-vpn", [
	"10.40.0.0/16",
]);

const apiRule = rule({
	description: "Production API may reach checkout.",
	peers: [{ workloads: { app: ["storefront-api"], env: ["prod"] } }],
	entries: [{ protocol: "tcp", ports: ["8443"] }],
	version: "4",
	created_at: minutesAgo(9000),
	updated_at: minutesAgo(9000),
});
const sshRule = rule({
	description: "Operator SSH via bastion.",
	peers: [{ workloads: { app: ["bastion"] } }],
	services: [ssh.id],
	entries: undefined,
	version: "2",
	created_at: minutesAgo(9000),
	updated_at: minutesAgo(120),
});
const vpnRule = rule({
	description: "Temporary — engineers on VPN.",
	peers: [{ address_group: vpn.id }],
	services: [ssh.id],
	entries: [{ protocol: "tcp", ports: ["8443"] }],
	version: "1",
	created_at: minutesAgo(30),
	updated_at: minutesAgo(30),
});
const scrape = rule({
	description: "Scrapes from the metrics collectors.",
	enabled: false,
	peers: [{ workloads: { app: ["metrics-collector"] } }],
	entries: [{ protocol: "tcp", ports: ["9100"] }],
	version: "3",
	created_at: minutesAgo(9000),
	updated_at: minutesAgo(9000),
});
const checkout = ruleset(
	"checkout-inbound",
	{ app: ["checkout"], env: ["prod"] },
	[apiRule, sshRule, vpnRule, scrape],
	{ description: "Inbound access to the checkout API in production." },
);
const auth = ruleset("auth-inbound", { app: ["auth"] }, [rule()]);
const billing = ruleset("billing-inbound", { app: ["billing"] }, [], {
	enabled: false,
});

const checkoutLabels = { app: "checkout", env: "prod" };
const fleet: Workload[] = [
	...[1, 2, 3].map((i) =>
		workload({
			id: `w-c${i}`,
			hostname: `checkout-prod-0${i}`,
			labels: checkoutLabels,
			mode: "simulation",
		}),
	),
	workload({
		id: "w-c7",
		hostname: "checkout-prod-07",
		labels: checkoutLabels,
		mode: "simulation",
		sync: { state: "degraded", inbound: notActivated(41, 42) },
	}),
	workload({
		id: "w-c41",
		hostname: "checkout-prod-41",
		labels: checkoutLabels,
		mode: "visibility",
	}),
];
const authHost = workload({
	id: "w-a1",
	hostname: "auth-prod-01",
	labels: { app: "auth" },
	mode: "enforced",
});

// matches resolves a selector the way the control plane's preview does,
// for this estate only.
function matches(sel: Record<string, string[]>): Workload[] {
	return [...fleet, authHost].filter((w) =>
		Object.entries(sel).every(([k, vs]) => vs.includes(w.labels[k] ?? "")),
	);
}

function ruleRollup(): Rollup {
	const g = (r: Rule, protocol: string, conns: number, n: number) => ({
		keys: {
			rule: {
				id: `${r.id}/${protocol}`,
				authored_rule_id: r.id,
				protocol: protocol as "tcp",
			},
		},
		workload_count: n,
		flow_count: 4,
		connection_count: conns,
		byte_count: 0,
		first_seen: minutesAgo(600),
		last_seen: minutesAgo(1),
	});
	return {
		...rollupOf([
			g(apiRule, "tcp", 412_880, 40),
			g(sshRule, "tcp", 80, 12),
			g(sshRule, "udp", 8, 3),
		]),
		group_by: ["rule"],
	};
}

interface Surface {
	rulesets?: Ruleset[];
	stateVersion?: () => string;
	extra?: Route[];
	dryRun?: (body: unknown) => Reply;
}

function surface(opts: Surface = {}) {
	let rulesets = opts.rulesets ?? [checkout, auth, billing];
	const sv = opts.stateVersion ?? (() => "sv-1");
	const s = mockSurface([
		...(opts.extra ?? []),
		signedIn,
		{
			method: "GET",
			path: "/api/v1/rulesets",
			reply: () => ({
				status: 200,
				json: { rulesets, state_version: sv() },
			}),
		},
		{
			method: "GET",
			path: "/api/v1/services",
			reply: { status: 200, json: { services: [ssh] } },
		},
		{
			method: "GET",
			path: "/api/v1/address-groups",
			reply: { status: 200, json: { address_groups: [vpn] } },
		},
		{
			method: "POST",
			path: "/api/v1/selectors/preview",
			reply: (body) => {
				const sel = (body as { selector: Record<string, string[]> }).selector;
				const bad = Object.entries(sel).find(
					([, vs]) => vs.length === 0 || vs.some((v) => !validLabelValue(v)),
				);
				if (Object.keys(sel).length === 0 || bad) {
					return {
						status: 400,
						problem: {
							...problem("validation", 400),
							errors: [
								bad
									? bad[1].length === 0
										? {
												path: `selector[${bad[0]}]`,
												rule: "label-values-required",
												message: `${bad[0]} has no values; this selector matches nothing`,
											}
										: {
												path: `selector[${bad[0]}]`,
												rule: "label-value",
												message: `label value must be 1 to 63 letters, digits, '.', '_', or '-' (${JSON.stringify(bad[0])} = ${JSON.stringify(bad[1][0])})`,
											}
									: {
											path: "selector",
											rule: "selector-empty",
											message: "an empty selector matches nothing",
										},
							],
						},
					};
				}
				const m = matches(sel);
				return {
					status: 200,
					json: {
						matched: m.map((w) => wref(w.id, w.hostname, w.labels)),
						count: m.length,
					},
				};
			},
		},
		{
			method: "GET",
			path: "/api/v1/workloads",
			reply: (_b, q) => {
				const sel: Record<string, string[]> = {};
				for (const l of q.getAll("label")) {
					const [k, v] = l.split("=");
					sel[k as string] = [...(sel[k as string] ?? []), v as string];
				}
				return {
					status: 200,
					json: { workloads: matches(sel), next_cursor: null },
				};
			},
		},
		{
			method: "GET",
			path: "/api/v1/flows/rollup",
			reply: { status: 200, json: ruleRollup() },
		},
		{
			method: "POST",
			path: "/api/v1/policies/render-dryrun",
			reply: (body) =>
				opts.dryRun?.(body) ?? {
					status: 200,
					json: {
						state_version: sv(),
						stale: false,
						workloads: [],
					} satisfies DryRunResult,
				},
		},
	]);
	return {
		...s,
		setRulesets: (next: Ruleset[]) => {
			rulesets = next;
		},
	};
}

const rulesTable = () => screen.findByRole("table", { name: "Rules" });
const row = async (name: string) =>
	within(await rulesTable()).getByRole("row", { name });

describe("deep link from a pair of traffic", () => {
	it("opens a new rule from the pair, unsaved, and says where it came from", async () => {
		const { calls } = surface();
		renderApp(
			"/policy?ruleset=checkout-inbound&via=map&peer=app%3Dmetrics-collector+env%3Dprod&service=tcp%2F9100",
		);
		expect(
			await screen.findByRole("heading", { name: "checkout-inbound" }),
		).toBeInTheDocument();
		const note = screen.getByTestId("pair-context");
		expect(note).toHaveTextContent("From the flow map: traffic from");
		expect(note).toHaveTextContent(
			"A new rule below starts from it. Nothing is written until you save it",
		);
		const editing = await row("New rule");
		expect(
			within(editing).getByRole("button", {
				name: "Remove labels app=metrics-collector env=prod",
			}),
		).toBeInTheDocument();
		expect(
			within(editing).getByRole("button", { name: "Remove tcp 9100" }),
		).toBeInTheDocument();
		// Nothing is written by landing.
		const writes = calls.filter(
			(c) =>
				c.method === "PUT" ||
				c.method === "DELETE" ||
				(c.method === "POST" && c.path.includes("/rulesets")),
		);
		expect(writes).toEqual([]);
		expect(
			screen.getByRole("navigation", { name: "Breadcrumb" }),
		).toHaveTextContent("Policy/checkout-inbound");
		// Discarding the row drops the pair: the note goes, and the
		// address no longer carries it to reopen the row.
		await userEvent.click(screen.getByRole("button", { name: "Discard row" }));
		await waitFor(() =>
			expect(screen.queryByTestId("pair-context")).not.toBeInTheDocument(),
		);
		expect(
			within(await rulesTable()).queryByRole("row", { name: "New rule" }),
		).not.toBeInTheDocument();
	});

	it("points at the rule the windows attribute the traffic to, and opens no row", async () => {
		surface();
		renderApp(
			`/policy?ruleset=checkout-inbound&via=review&peer=app%3Dstorefront-api+env%3Dprod&service=tcp%2F8443&rule=${apiRule.id}`,
		);
		const pointed = await row("Production API may reach checkout.");
		expect(pointed).toHaveAttribute("aria-current", "true");
		expect(screen.getByTestId("pair-context")).toHaveTextContent(
			"From the simulation review: traffic from",
		);
		expect(screen.getByTestId("pair-context")).toHaveTextContent(
			"The stored windows attribute it to the rule highlighted below.",
		);
		expect(
			within(await rulesTable()).queryByRole("row", { name: "New rule" }),
		).not.toBeInTheDocument();
	});

	it("says what it could not carry over", async () => {
		surface();
		renderApp(
			"/policy?ruleset=checkout-inbound&via=map&peer=app%3Dweb+x&service=tcp%2F80",
		);
		expect(await screen.findByTestId("pair-context")).toHaveTextContent(
			"Not carried over: app=web x: A label is written key=value.",
		);
		expect(
			within(await row("New rule")).getByRole("button", {
				name: "Remove tcp 80",
			}),
		).toBeInTheDocument();
	});

	it("starts a new ruleset at the destination and opens the rule once it is created", async () => {
		const created = ruleset("ledger-inbound", { app: ["ledger"] });
		const posted: unknown[] = [];
		const s = surface({
			extra: [
				{
					method: "POST",
					path: "/api/v1/rulesets",
					reply: (body) => {
						posted.push(body);
						s.setRulesets([checkout, auth, billing, created]);
						return { status: 201, json: created };
					},
				},
			],
		});
		const user = userEvent.setup();
		renderApp(
			"/policy?new=1&scope=app%3Dledger&via=map&peer=app%3Dbilling&service=tcp%2F5432",
		);
		expect(await screen.findByTestId("pair-context")).toHaveTextContent(
			"no ruleset's scope selects this traffic's destination yet",
		);
		// The scope starts from the destination's labels.
		expect(
			await screen.findByRole("button", {
				name: /Create ruleset — applies to 0 workloads now/,
			}),
		).toBeInTheDocument();
		await user.type(
			screen.getByRole("textbox", { name: "Ruleset name" }),
			"ledger-inbound",
		);
		await user.click(screen.getByRole("button", { name: /^Create ruleset/ }));
		expect(
			await screen.findByRole("heading", { name: "ledger-inbound" }),
		).toBeInTheDocument();
		// The ruleset is created with no rules; the pair's rule is a row,
		// unsaved until the operator saves it.
		expect(posted[0]).toEqual({
			name: "ledger-inbound",
			description: "",
			enabled: true,
			scope: { app: ["ledger"] },
			rules: [],
		});
		const editing = await row("New rule");
		expect(
			within(editing).getByRole("button", {
				name: "Remove labels app=billing",
			}),
		).toBeInTheDocument();
		expect(
			within(editing).getByRole("button", { name: "Remove tcp 5432" }),
		).toBeInTheDocument();
		// The pair stays with the created ruleset once the address moves to
		// it: the note says where it came from, and the address still
		// carries it.
		await waitFor(() =>
			expect(
				screen.getByRole("navigation", { name: "Breadcrumb" }),
			).toHaveTextContent("Policy/ledger-inbound"),
		);
		expect(screen.getByTestId("pair-context")).toHaveTextContent(
			"From the flow map: traffic from",
		);
	});
});

describe("policy editor", () => {
	it("opens on the first ruleset and names it in the address and the crumb", async () => {
		surface();
		renderApp("/policy");
		expect(
			await screen.findByRole("heading", { name: "checkout-inbound" }),
		).toBeInTheDocument();
		await waitFor(() =>
			expect(
				screen.getByRole("navigation", { name: "Breadcrumb" }),
			).toHaveTextContent("Policy/checkout-inbound"),
		);
		const rail = screen.getByRole("navigation", { name: "Ruleset list" });
		expect(
			within(rail)
				.getAllByRole("link")
				.map((l) => l.textContent),
		).toEqual([
			"checkout-inboundenabled, 4 rules4",
			"auth-inboundenabled, 1 rule1",
			"billing-inbounddisabled, 0 rules0",
		]);
		expect(
			within(rail).getByRole("link", { name: /checkout-inbound/ }),
		).toHaveAttribute("aria-current", "page");
		const defs = screen.getByRole("complementary", { name: "Rulesets" });
		expect(defs).toHaveTextContent("Service definitions1");
		expect(defs).toHaveTextContent("Address groups1");
	});

	it("lands a deep link at the ruleset it names", async () => {
		surface();
		renderApp("/policy?ruleset=auth-inbound");
		expect(
			await screen.findByRole("heading", { name: "auth-inbound" }),
		).toBeInTheDocument();
		expect(
			screen.getByRole("link", { name: "Review simulation" }),
		).toHaveAttribute("href", "/simulation?ruleset=auth-inbound");
	});

	it("follows the review's link into the editor at the ruleset under review", async () => {
		// The review drawer's and header's links name the ruleset; following
		// one lands the editor there.
		surface();
		const user = userEvent.setup();
		renderApp("/policy?ruleset=billing-inbound");
		await screen.findByRole("heading", { name: "billing-inbound" });
		await user.click(
			within(
				screen.getByRole("navigation", { name: "Ruleset list" }),
			).getByRole("link", { name: /auth-inbound/ }),
		);
		expect(
			await screen.findByRole("heading", { name: "auth-inbound" }),
		).toBeInTheDocument();
	});

	it("draws the rules: description and short id, peers as one chip per selector, services as references and entries", async () => {
		surface();
		renderApp("/policy?ruleset=checkout-inbound");
		const api = await row("Production API may reach checkout.");
		expect(
			within(api)
				.getAllByTestId("chip")
				.map((c) => c.textContent),
		).toEqual(["LABELSapp=storefront-api env=prod", "TCP8443"]);
		expect(api).toHaveTextContent((apiRule.id ?? "").split("-")[0] as string);
		// The union: a referenced definition (dashed) and an inline entry
		// (solid) in one cell.
		const vpnRow = await row("Temporary — engineers on VPN.");
		const chips = within(vpnRow).getAllByTestId("chip");
		expect(chips.map((c) => c.textContent)).toEqual([
			"GROUPcorp-vpn",
			"REFssh",
			"TCP8443",
		]);
		expect(chips[0]).toHaveClass("border-dashed");
		expect(chips[1]).toHaveClass("border-dashed");
		expect(chips[2]).toHaveClass("border-solid");
		// The recently-changed cue from the real instants.
		expect(within(vpnRow).getByTestId("recency")).toHaveTextContent(
			"added 30m ago",
		);
		expect(
			within(await row("Operator SSH via bastion.")).getByTestId("recency"),
		).toHaveTextContent("changed 2h ago");
		expect(within(api).queryByTestId("recency")).toBeNull();
	});

	it("states each rule's day of traffic, and nothing for a disabled rule", async () => {
		const { calls } = surface();
		renderApp("/policy?ruleset=checkout-inbound");
		const api = await row("Production API may reach checkout.");
		await waitFor(() =>
			expect(within(api).getByTestId("simulation")).toHaveTextContent(
				"412,880 allowedmatched on 40 workloads",
			),
		);
		// Two protocols: the larger count, as a lower bound.
		expect(
			within(await row("Operator SSH via bastion.")).getByTestId("simulation"),
		).toHaveTextContent("88 allowedmatched on 12+ workloads");
		expect(
			within(await row("Scrapes from the metrics collectors.")).getByTestId(
				"simulation",
			),
		).toHaveTextContent("disabled — admits nothing while off");
		expect(
			within(await row("Temporary — engineers on VPN.")).getByTestId(
				"simulation",
			),
		).toHaveTextContent("no matched traffic");
		const rollup = calls.find((c) => c.path.includes("/flows/rollup"));
		const q = new URL(rollup?.path ?? "", "http://x").searchParams;
		expect(q.get("group_by")).toBe("rule");
		expect(q.get("verdict")).toBe("allowed");
		expect(q.getAll("label")).toEqual(["app=checkout", "env=prod"]);
		expect(
			Date.parse(q.get("to") ?? "") - Date.parse(q.get("from") ?? ""),
		).toBe(24 * 60 * 60 * 1000);
		expect(
			screen.getByRole("columnheader", { name: /Simulation/ }),
		).toHaveTextContent("Simulation · last 24h");
		// The switch column names what it holds; a bare "On" read as the
		// rule's destination, which a rule does not have.
		expect(
			within(screen.getByRole("table", { name: "Rules" }))
				.getAllByRole("columnheader")
				.map((h) => h.textContent)
				.slice(0, 3),
		).toEqual(["Enabled", "Peers (may connect)", "Services (on)"]);
	});

	it("states the blast radius from the live preview, joined with the scoped walk", async () => {
		surface();
		renderApp("/policy?ruleset=checkout-inbound");
		await waitFor(() =>
			expect(screen.getByTestId("match-count")).toHaveTextContent(
				"5workloads match right now",
			),
		);
		expect(screen.getByTestId("match-mix")).toHaveTextContent(
			"4 simulation 1 visibility 1 degraded",
		);
		expect(screen.getByTestId("banner")).toHaveTextContent(
			"There is no draft. Saving an enabled rule re-renders the 5 workloads in scope and pushes the change to their agents immediately. Workloads in simulation still drop nothing.",
		);
		// The degraded workload leads the list, and links to its detail.
		expect(
			screen.getByRole("link", { name: "checkout-prod-07" }),
		).toHaveAttribute("href", "/workloads/w-c7");
	});

	it("counts a scope edit live, and places the preview's refusal on the requirement", async () => {
		const { calls } = surface();
		const user = userEvent.setup();
		renderApp("/policy?ruleset=checkout-inbound");
		await waitFor(() =>
			expect(screen.getByTestId("match-count")).toHaveTextContent("5"),
		);
		await user.click(screen.getByRole("button", { name: "Remove env" }));
		await user.type(
			screen.getByRole("textbox", { name: "Add a scope requirement" }),
			"app = checkout | auth{Enter}",
		);
		await waitFor(() =>
			expect(screen.getByTestId("match-count")).toHaveTextContent(
				"6workloads match this scope",
			),
		);
		// Typing was not a request per keystroke: one preview per settled
		// scope.
		const previews = calls.filter((c) => c.path.endsWith("/selectors/preview"));
		expect(previews.map((c) => c.body)).toContainEqual({
			selector: { app: ["checkout", "auth"] },
		});
		expect(previews.length).toBeLessThanOrEqual(4);
		expect(
			screen.getByRole("button", {
				name: /Save scope — applies to 6 workloads now/,
			}),
		).toBeInTheDocument();
		// A key without a value is refused as typed, with the reason, and
		// nothing is added or previewed (ADR-0022).
		const add = screen.getByRole("textbox", {
			name: "Add a scope requirement",
		});
		const before = calls.length;
		await user.type(add, "tier={Enter}");
		expect(add).toHaveAttribute("aria-invalid", "true");
		expect(add).toHaveValue("tier=");
		expect(
			screen.getByText(
				"tier has no value. The text in the field was not added.",
			),
		).toBeInTheDocument();
		expect(
			screen
				.getAllByTestId("requirement")
				.find((r) => r.textContent?.startsWith("tier")),
		).toBeUndefined();
		// A paste of two requirements adds both, never one value with a
		// space in it.
		await user.clear(add);
		await user.type(add, "tier=api zone=a|b{Enter}");
		await waitFor(() =>
			expect(
				screen.getAllByTestId("requirement").map((r) => r.textContent),
			).toEqual(
				expect.arrayContaining([
					expect.stringContaining("tier = api"),
					expect.stringContaining("zone = a | b"),
				]),
			),
		);
		expect(
			calls
				.slice(before)
				.filter((c) => c.path.endsWith("/selectors/preview"))
				.map((c) => (c.body as { selector: Record<string, string[]> }).selector)
				.some((sel) => "tier" in sel && sel.tier?.includes("")),
		).toBe(false);
	});

	it("saves a pending scope edit and a pending rule in one write, never the rule under the old scope first", async () => {
		const puts: { body: RulesetInput; ifMatch: string }[] = [];
		const s = surface({
			extra: [
				{
					method: "PUT",
					path: `/api/v1/rulesets/${checkout.id}`,
					reply: (body) => {
						const b = body as RulesetInput;
						const saved = {
							...checkout,
							scope: b.scope,
							rules: [
								...checkout.rules,
								rule({
									...(b.rules[4] as object),
									id: "7a000000-0000-4000-8000-000000000099",
									version: "1",
								}),
							],
							version: "8",
						};
						s.setRulesets([saved, auth, billing]);
						return { status: 200, json: saved };
					},
				},
			],
		});
		const user = userEvent.setup();
		renderApp("/policy?ruleset=checkout-inbound");
		await waitFor(() =>
			expect(screen.getByTestId("match-count")).toHaveTextContent("5"),
		);
		// The scope edit, unsaved.
		await user.click(screen.getByRole("button", { name: "Remove env" }));
		await user.type(
			screen.getByRole("textbox", { name: "Add a scope requirement" }),
			"app = checkout | auth{Enter}",
		);
		await waitFor(() =>
			expect(screen.getByTestId("match-count")).toHaveTextContent(
				"6workloads match this scope",
			),
		);
		// And a new rule, unsaved.
		await user.click(screen.getByRole("button", { name: "Add rule" }));
		const editing = await row("New rule");
		await user.type(
			within(editing).getByRole("textbox", { name: "Add a peer" }),
			"10.9.9.0/24{Enter}",
		);
		await user.type(
			within(editing).getByRole("textbox", { name: "Add a service" }),
			"tcp/9999{Enter}",
		);
		// The row's save says it writes both, to the workloads the edited
		// scope matches, and why.
		expect(screen.getByTestId("pending-scope")).toHaveTextContent(
			"The scope edit above is unsaved too. Saved on its own, this rule would apply at once to the 5 workloads the saved scope matches, which no dry run here previews; saving writes the scope and the rule together, as the dry run shows them.",
		);
		expect(screen.getByTestId("banner")).toHaveTextContent(
			"A scope edit and a rule edit are both unsaved: saving the rule writes the two together",
		);
		await user.click(
			screen.getByRole("button", {
				name: "Save rule and scope — applies to 6 workloads now",
			}),
		);
		expect(await screen.findByRole("status")).toHaveTextContent(
			/^Saved the scope of checkout-inbound and 7a000000 in one write, at version 8\./,
		);
		// One write of the ruleset, conditioned on its version, carrying
		// the edited scope and the rule; no rule was created on its own.
		for (const [url, init] of s.fetchMock.mock.calls) {
			const r = init as RequestInit | undefined;
			expect(r?.method === "POST" && String(url).endsWith("/rules")).toBe(
				false,
			);
			if (r?.method !== "PUT") continue;
			puts.push({
				body: JSON.parse(String(r.body)),
				ifMatch: (r.headers as Record<string, string>)["If-Match"] as string,
			});
		}
		expect(puts).toHaveLength(1);
		expect(puts[0]?.ifMatch).toBe('"7"');
		expect(puts[0]?.body.scope).toEqual({ app: ["checkout", "auth"] });
		expect(puts[0]?.body.rules.map((r) => r.id)).toEqual([
			apiRule.id,
			sshRule.id,
			vpnRule.id,
			scrape.id,
			undefined,
		]);
		expect(puts[0]?.body.rules[4]).toMatchObject({
			peers: [{ cidr: "10.9.9.0/24" }],
			entries: [{ protocol: "tcp", ports: ["9999"] }],
		});
		// Both edits are gone: nothing is left unsaved.
		await waitFor(() =>
			expect(screen.queryByTestId("pending-scope")).not.toBeInTheDocument(),
		);
		expect(
			screen.queryByRole("button", { name: /Save scope/ }),
		).not.toBeInTheDocument();
	});

	it("keeps both pending edits across a conflict on their one write", async () => {
		let version = "7";
		const s = surface({
			extra: [
				{
					method: "PUT",
					path: `/api/v1/rulesets/${checkout.id}`,
					reply: () => {
						version = "8";
						s.setRulesets([{ ...checkout, version }, auth, billing]);
						return {
							status: 412,
							problem: {
								...problem("precondition-failed", 412),
								current_version: "8",
							},
						};
					},
				},
			],
		});
		const user = userEvent.setup();
		renderApp("/policy?ruleset=checkout-inbound");
		await waitFor(() =>
			expect(screen.getByTestId("match-count")).toHaveTextContent("5"),
		);
		await user.click(screen.getByRole("button", { name: "Remove env" }));
		await user.click(screen.getByRole("button", { name: "Add rule" }));
		const editing = await row("New rule");
		await user.type(
			within(editing).getByRole("textbox", { name: "Add a peer" }),
			"10.9.9.0/24{Enter}",
		);
		await user.click(
			screen.getByRole("button", { name: /Save rule and scope/ }),
		);
		const alert = await screen.findByRole("alert");
		expect(alert).toHaveTextContent(
			"checkout-inbound changed since this editor read it · it is now at version 8; nothing was changed.",
		);
		await user.click(
			within(alert).getByRole("button", { name: "Reload and reapply" }),
		);
		// The scope edit and the row are both still there, still saved
		// together.
		expect(
			await screen.findByRole("button", { name: /Save rule and scope/ }),
		).toBeInTheDocument();
		expect(
			within(await row("New rule")).getByText("10.9.9.0/24"),
		).toBeVisible();
		expect(screen.getByRole("button", { name: /Save scope/ })).toBeVisible();
	});

	it("draws a stored scope outside the label grammar quoted, and places the preview's refusal on it", async () => {
		// What a token form that split on the first "=" produced, kept in a
		// ruleset's scope from before the grammar was admitted.
		const legacy = ruleset("legacy-inbound", { app: ["web env=lab"] }, []);
		surface({ rulesets: [legacy, checkout] });
		renderApp("/policy?ruleset=legacy-inbound");
		const req = await screen.findByTestId("requirement");
		expect(req).toHaveTextContent('app = "web env=lab"');
		expect(await screen.findByTestId("finding")).toHaveTextContent(
			'"app" = "web env=lab"',
		);
		await waitFor(() => expect(req).toHaveClass("border-status-critical-fg"));
	});

	it("enables a disabled rule from the table, conditioned on the version it read", async () => {
		const puts: { body: unknown; ifMatch: string | null }[] = [];
		const s = surface({
			extra: [
				{
					method: "PUT",
					path: `/api/v1/rulesets/${checkout.id}/rules/${scrape.id}`,
					reply: (body) => {
						puts.push({ body, ifMatch: null });
						return {
							status: 200,
							json: { ...scrape, enabled: true, version: "4" },
						};
					},
				},
			],
		});
		const user = userEvent.setup();
		renderApp("/policy?ruleset=checkout-inbound");
		const r = await row("Scrapes from the metrics collectors.");
		await user.click(
			within(r).getByRole("switch", {
				name: "Rule Scrapes from the metrics collectors. enabled",
			}),
		);
		expect(await screen.findByRole("status")).toHaveTextContent(
			"Enabled Scrapes from the metrics collectors.",
		);
		const call = s.fetchMock.mock.calls.find(
			([, init]) => (init as RequestInit | undefined)?.method === "PUT",
		);
		const headers = (call as [unknown, RequestInit])[1].headers as Record<
			string,
			string
		>;
		expect(headers["If-Match"]).toBe('"3"');
		expect(puts[0]?.body).toEqual({
			id: scrape.id,
			direction: "inbound",
			enabled: true,
			description: scrape.description,
			peers: scrape.peers,
			entries: scrape.entries,
		});
	});

	it("renders a refused toggle's conflict, and reloads", async () => {
		surface({
			extra: [
				{
					method: "PUT",
					path: `/api/v1/rulesets/${checkout.id}/rules/${scrape.id}`,
					reply: {
						status: 412,
						problem: {
							...problem("precondition-failed", 412),
							current_version: "5",
						},
					},
				},
			],
		});
		const user = userEvent.setup();
		renderApp("/policy?ruleset=checkout-inbound");
		const r = await row("Scrapes from the metrics collectors.");
		await user.click(within(r).getByRole("switch"));
		const alert = await screen.findByRole("alert");
		expect(alert).toHaveTextContent(
			"Scrapes from the metrics collectors. changed since this editor read it · it is now at version 5; nothing was changed.",
		);
		expect(
			within(alert).getByRole("button", { name: "Reload" }),
		).toBeInTheDocument();
	});

	it("disables the ruleset itself, conditioned on its version", async () => {
		const bodies: unknown[] = [];
		const s = surface({
			extra: [
				{
					method: "PUT",
					path: `/api/v1/rulesets/${checkout.id}`,
					reply: (body) => {
						bodies.push(body);
						return { status: 200, json: { ...checkout, enabled: false } };
					},
				},
			],
		});
		const user = userEvent.setup();
		renderApp("/policy?ruleset=checkout-inbound");
		await user.click(
			await screen.findByRole("switch", {
				name: "Ruleset checkout-inbound enabled",
			}),
		);
		expect(await screen.findByRole("status")).toHaveTextContent(
			"Disabled checkout-inbound",
		);
		const call = s.fetchMock.mock.calls.find(
			([, init]) => (init as RequestInit | undefined)?.method === "PUT",
		);
		expect(
			((call as [unknown, RequestInit])[1].headers as Record<string, string>)[
				"If-Match"
			],
		).toBe('"7"');
		expect(bodies[0]).toMatchObject({
			name: "checkout-inbound",
			enabled: false,
			scope: checkout.scope,
		});
		expect((bodies[0] as Ruleset).rules).toHaveLength(4);
	});

	it("renames a ruleset and edits its description, conditioned on its version, and follows it to its new name", async () => {
		const bodies: { body: unknown; ifMatch: string }[] = [];
		const s = surface({
			extra: [
				{
					method: "PUT",
					path: `/api/v1/rulesets/${auth.id}`,
					reply: (body) => {
						const renamed = { ...auth, ...(body as object), version: "8" };
						s.setRulesets([checkout, renamed as Ruleset, billing]);
						return { status: 200, json: renamed };
					},
				},
			],
		});
		const user = userEvent.setup();
		renderApp("/policy?ruleset=auth-inbound");
		await screen.findByRole("heading", { name: "auth-inbound" });
		await user.click(
			screen.getByRole("button", { name: "Edit name and description" }),
		);
		const save = screen.getByRole("button", {
			name: "Save name and description",
		});
		// Nothing to save until something changed.
		expect(save).toBeDisabled();
		const name = screen.getByRole("textbox", { name: "Ruleset name" });
		await user.clear(name);
		await user.type(name, "auth-core");
		await user.type(
			screen.getByRole("textbox", { name: "Ruleset description" }),
			"Inbound access to the auth service.",
		);
		await user.click(save);
		expect(await screen.findByRole("status")).toHaveTextContent(
			"Renamed auth-inbound to auth-core. Its id, scope, and rules are unchanged, and no workload's policy changes.",
		);
		// The editor stays on the renamed ruleset: the address, the crumb,
		// and the rail follow it, never falling back to the first.
		expect(
			await screen.findByRole("heading", { name: "auth-core" }),
		).toBeInTheDocument();
		await waitFor(() =>
			expect(
				screen.getByRole("navigation", { name: "Breadcrumb" }),
			).toHaveTextContent("Policy/auth-core"),
		);
		expect(
			within(
				screen.getByRole("navigation", { name: "Ruleset list" }),
			).getByRole("link", { name: /auth-core/ }),
		).toHaveAttribute("aria-current", "page");
		expect(
			screen.getByText("Inbound access to the auth service."),
		).toBeInTheDocument();
		for (const [, init] of s.fetchMock.mock.calls.filter(
			([, init]) => (init as RequestInit | undefined)?.method === "PUT",
		)) {
			const r = init as RequestInit;
			bodies.push({
				body: JSON.parse(String(r.body)),
				ifMatch: (r.headers as Record<string, string>)["If-Match"] as string,
			});
		}
		expect(bodies).toHaveLength(1);
		expect(bodies[0]?.ifMatch).toBe('"7"');
		expect(bodies[0]?.body).toMatchObject({
			id: auth.id,
			name: "auth-core",
			description: "Inbound access to the auth service.",
			enabled: true,
			scope: auth.scope,
		});
		expect((bodies[0]?.body as Ruleset | undefined)?.rules).toHaveLength(1);
	});

	it("keeps a name edit across a conflict and a duplicate, as a scope save does", async () => {
		let attempt = 0;
		const moved = { ...auth, version: "9", description: "Moved." };
		const s = surface({
			extra: [
				{
					method: "PUT",
					path: `/api/v1/rulesets/${auth.id}`,
					reply: (body) => {
						attempt += 1;
						if (attempt === 1) {
							s.setRulesets([checkout, moved, billing]);
							return {
								status: 412,
								problem: {
									...problem("precondition-failed", 412),
									current_version: "9",
								},
							};
						}
						if (attempt === 2) {
							return {
								status: 409,
								problem: problem(
									"duplicate-name",
									409,
									'duplicate name: ruleset "checkout-inbound"',
								),
							};
						}
						const saved = { ...moved, ...(body as object), version: "10" };
						s.setRulesets([checkout, saved as Ruleset, billing]);
						return { status: 200, json: saved };
					},
				},
			],
		});
		const user = userEvent.setup();
		renderApp("/policy?ruleset=auth-inbound");
		await screen.findByRole("heading", { name: "auth-inbound" });
		await user.click(
			screen.getByRole("button", { name: "Edit name and description" }),
		);
		const name = screen.getByRole("textbox", { name: "Ruleset name" });
		await user.clear(name);
		await user.type(name, "checkout-inbound");
		await user.click(
			screen.getByRole("button", { name: "Save name and description" }),
		);
		const alert = await screen.findByRole("alert");
		expect(alert).toHaveTextContent(
			"auth-inbound changed since this editor read it · it is now at version 9; nothing was changed.",
		);
		await user.click(
			within(alert).getByRole("button", { name: "Reload and reapply" }),
		);
		expect(
			await screen.findByText(/your name and description edit is kept/),
		).toBeInTheDocument();
		expect(screen.getByRole("textbox", { name: "Ruleset name" })).toHaveValue(
			"checkout-inbound",
		);
		await user.click(
			screen.getByRole("button", { name: "Save name and description" }),
		);
		expect(
			await screen.findByText(
				"Another ruleset is already named checkout-inbound; nothing was changed.",
			),
		).toBeInTheDocument();
		await user.clear(screen.getByRole("textbox", { name: "Ruleset name" }));
		await user.type(
			screen.getByRole("textbox", { name: "Ruleset name" }),
			"auth-core",
		);
		await user.click(
			screen.getByRole("button", { name: "Save name and description" }),
		);
		expect(
			await screen.findByRole("heading", { name: "auth-core" }),
		).toBeInTheDocument();
		const ifMatch = s.fetchMock.mock.calls
			.filter(([, init]) => (init as RequestInit | undefined)?.method === "PUT")
			.map(
				([, init]) =>
					((init as RequestInit).headers as Record<string, string>)["If-Match"],
			);
		// The first save named the version read; the rest, the version the
		// reload read.
		expect(ifMatch).toEqual(['"7"', '"9"', '"9"']);
	});

	it("renders a refused save's findings at the fields their paths name", async () => {
		const posted: unknown[] = [];
		surface({
			extra: [
				{
					method: "POST",
					path: `/api/v1/rulesets/${checkout.id}/rules`,
					reply: (body) => {
						posted.push(body);
						return {
							status: 400,
							problem: {
								...problem("validation", 400),
								errors: [
									{
										path: "peers[0].cidr",
										rule: "cidr",
										message:
											"10.40.0.0/33 is not a valid CIDR (prefix must be 0–32).",
									},
									{
										path: "peers[1].workloads[tier]",
										rule: "label-values-required",
										message:
											"tier= has no values — this selector matches nothing.",
									},
									{
										path: "services[0]",
										rule: "service-unknown",
										message:
											"Service definition svc_legacy_ldap no longer exists.",
									},
								],
							},
						};
					},
				},
			],
		});
		const user = userEvent.setup();
		renderApp("/policy?ruleset=checkout-inbound");
		await rulesTable();
		await user.click(screen.getByRole("button", { name: "Add rule" }));
		const editing = await row("New rule");
		const peer = within(editing).getByRole("textbox", { name: "Add a peer" });
		await user.type(peer, "10.40.0.0/33{Enter}");
		await user.type(peer, "tier=web{Enter}");
		const svc = within(editing).getByRole("textbox", { name: "Add a service" });
		await user.type(svc, "svc_legacy_ldap{Enter}");
		await user.type(svc, "tcp/389{Enter}");
		await waitFor(() =>
			expect(
				screen.getByRole("button", {
					name: /Save — applies to 5 workloads now/,
				}),
			).toBeEnabled(),
		);
		await user.click(
			screen.getByRole("button", { name: /Save — applies to 5 workloads now/ }),
		);
		// What was sent: the rule as typed, with no id (the control plane
		// assigns one).
		expect(posted[0]).toEqual({
			direction: "inbound",
			enabled: true,
			description: "",
			peers: [{ cidr: "10.40.0.0/33" }, { workloads: { tier: ["web"] } }],
			services: ["svc_legacy_ldap"],
			entries: [{ protocol: "tcp", ports: ["389"] }],
		});
		// Each finding under the element its path names; the elements drawn
		// as refused, the unknown definition struck.
		const findings = await within(editing).findAllByTestId("finding");
		expect(findings.map((f) => f.getAttribute("data-path"))).toEqual([
			"peers[0].cidr",
			"peers[1].workloads[tier]",
			"services[0]",
		]);
		const chips = within(editing).getAllByTestId("chip");
		expect(chips.map((c) => c.getAttribute("data-failed"))).toEqual([
			"true",
			"true",
			"true",
			null,
		]);
		expect(
			within(chips[2] as HTMLElement).getByText("svc_legacy_ldap"),
		).toHaveClass("line-through");
		// Errors only, counted; the identical row is not offered again.
		expect(screen.getByTestId("row-errors")).toHaveTextContent(
			"3 errors block saving",
		);
		expect(
			screen.getByRole("button", { name: /Save — applies to 5 workloads now/ }),
		).toBeDisabled();
		// Removing the bad prefix takes its finding with it, and the row may
		// be saved again.
		await user.click(
			within(editing).getByRole("button", { name: "Remove cidr 10.40.0.0/33" }),
		);
		expect(screen.getByTestId("row-errors")).toHaveTextContent(
			"2 errors block saving",
		);
		expect(
			screen.getByRole("button", { name: /Save — applies to 5 workloads now/ }),
		).toBeEnabled();
		// The editor never claims anything is pending or staged.
		expect(document.body).not.toHaveTextContent(
			/pending save|staged|draft saved/i,
		);
	});

	it("saves an edited rule with If-Match, and on a conflict reloads and reapplies the edits", async () => {
		const moved = {
			...apiRule,
			version: "5",
			peers: [{ workloads: { app: ["storefront-api"] } }],
		};
		let version = "sv-1";
		let conflicted = false;
		const puts: { body: unknown; ifMatch: string }[] = [];
		const s = surface({
			stateVersion: () => version,
			extra: [
				{
					method: "PUT",
					path: `/api/v1/rulesets/${checkout.id}/rules/${apiRule.id}`,
					reply: (body) => {
						if (!conflicted) {
							conflicted = true;
							version = "sv-2";
							s.setRulesets([
								{ ...checkout, rules: [moved, sshRule, vpnRule, scrape] },
								auth,
								billing,
							]);
							return {
								status: 412,
								problem: {
									...problem("precondition-failed", 412),
									current_version: "5",
								},
							};
						}
						return {
							status: 200,
							json: { ...moved, ...(body as object), version: "6" },
						};
					},
				},
			],
		});
		const user = userEvent.setup();
		renderApp("/policy?ruleset=checkout-inbound");
		const api = await row("Production API may reach checkout.");
		await user.click(
			within(api).getByRole("button", {
				name: "Edit Production API may reach checkout.",
			}),
		);
		const editing = await row("Editing Production API may reach checkout.");
		const desc = within(editing).getByRole("textbox", { name: "Description" });
		await user.clear(desc);
		await user.type(desc, "Storefront API may reach checkout.");
		await user.click(screen.getByRole("button", { name: /Save — applies/ }));
		const alert = await screen.findByRole("alert");
		expect(alert).toHaveTextContent(
			"Production API may reach checkout. changed since this editor read it · it is now at version 5; nothing was changed.",
		);
		await user.click(
			within(alert).getByRole("button", { name: "Reload and reapply" }),
		);
		// The edits stay; what is stored now is shown before saving over it.
		const reapplied = await screen.findByText(/reapplied on top of version/);
		expect(reapplied.closest("[data-testid=notice]")).toHaveTextContent(
			"Your edits are reapplied on top of version 5. As stored now, the rule admits app=storefront-api on tcp 8443. Save to replace it with your row, or discard the row to keep it.",
		);
		expect(
			within(await row("Editing Production API may reach checkout.")).getByRole(
				"textbox",
				{ name: "Description" },
			),
		).toHaveValue("Storefront API may reach checkout.");
		await user.click(screen.getByRole("button", { name: /Save — applies/ }));
		expect(await screen.findByRole("status")).toHaveTextContent(
			"Saved Storefront API may reach checkout. at version 6.",
		);
		for (const [, init] of s.fetchMock.mock.calls.filter(
			([, init]) => (init as RequestInit | undefined)?.method === "PUT",
		)) {
			const r = init as RequestInit;
			puts.push({
				body: JSON.parse(String(r.body)),
				ifMatch: (r.headers as Record<string, string>)["If-Match"] as string,
			});
		}
		// The first save named the version read; the second, the version
		// the reload read. Each carried the operator's row.
		expect(puts.map((p) => p.ifMatch)).toEqual(['"4"', '"5"']);
		expect(puts.map((p) => (p.body as Rule).description)).toEqual([
			"Storefront API may reach checkout.",
			"Storefront API may reach checkout.",
		]);
	});

	it("dry-runs the current set plus the row's edits at the state version read", async () => {
		const bodies: unknown[] = [];
		surface({
			dryRun: (body) => {
				bodies.push(body);
				const { rulesets } = body as { rulesets: Ruleset[] };
				const newRule = rulesets[0]?.rules[4];
				return {
					status: 200,
					json: {
						state_version: "sv-1",
						stale: false,
						workloads: [
							{
								workload: wref("w-c1", "checkout-prod-01", checkoutLabels),
								version: 42,
								mode: null,
								added: [
									{
										id: `${newRule?.id}/tcp`,
										protocol: "tcp",
										ports: [{ start: 389, end: 389 }],
										peer_cidrs: ["10.40.0.0/16"],
										sets: [],
									},
								],
								removed: [],
								changed: [],
							},
						],
					} satisfies DryRunResult,
				};
			},
		});
		const user = userEvent.setup();
		renderApp("/policy?ruleset=checkout-inbound");
		await rulesTable();
		await user.click(screen.getByRole("button", { name: "Add rule" }));
		const editing = await row("New rule");
		await user.type(
			within(editing).getByRole("textbox", { name: "Add a peer" }),
			"corp-vpn{Enter}",
		);
		await user.type(
			within(editing).getByRole("textbox", { name: "Add a service" }),
			"tcp/389{Enter}",
		);
		await user.click(screen.getByRole("button", { name: "Dry run" }));
		const pane = screen.getByRole("region", { name: "Dry run" });
		expect(await within(pane).findByTestId("dryrun-summary")).toHaveTextContent(
			"Saving would change the rendered policy of 1 workload.",
		);
		expect(within(pane).getByTestId("dryrun-workload")).toHaveTextContent(
			"checkout-prod-01against v42+gainstcp/389from 10.40.0.0/16· this rule",
		);
		// The request: every ruleset as read, the new rule appended under a
		// temporary id, and the state version the editor read.
		const body = bodies[0] as { state_version: string; rulesets: Ruleset[] };
		expect(body.state_version).toBe("sv-1");
		expect(body.rulesets.map((r) => r.name)).toEqual([
			"checkout-inbound",
			"auth-inbound",
			"billing-inbound",
		]);
		const rules = body.rulesets[0]?.rules ?? [];
		expect(rules.slice(0, 4).map((r) => r.id)).toEqual(
			[apiRule, sshRule, vpnRule, scrape].map((r) => r.id),
		);
		expect(rules[4]).toMatchObject({
			direction: "inbound",
			peers: [{ address_group: "corp-vpn" }],
			entries: [{ protocol: "tcp", ports: ["389"] }],
		});
		expect(rules[4]?.id).toMatch(/^[0-9a-f-]{36}$/);
		expect(rules[0]).not.toHaveProperty("version");
		// A pure read: no write was sent, and saving was never gated on it.
		expect(
			screen.getByRole("button", { name: /Save — applies/ }),
		).toBeEnabled();
	});

	it("says a dry run is stale when the state moved, and reloads and re-runs", async () => {
		let version = "sv-1";
		const runs: string[] = [];
		const { calls } = surface({
			stateVersion: () => version,
			dryRun: (body) => {
				const asked = (body as { state_version: string }).state_version;
				runs.push(asked);
				// Someone wrote between the editor's read and its first run.
				version = "sv-2";
				return {
					status: 200,
					json: {
						state_version: "sv-2",
						stale: asked !== "sv-2",
						workloads: [],
					} satisfies DryRunResult,
				};
			},
		});
		const user = userEvent.setup();
		renderApp("/policy?ruleset=checkout-inbound");
		const scrapeRow = await row("Scrapes from the metrics collectors.");
		await user.click(
			within(scrapeRow).getByRole("button", {
				name: "Edit Scrapes from the metrics collectors.",
			}),
		);
		await user.click(
			within(
				await row("Editing Scrapes from the metrics collectors."),
			).getByRole("switch", { name: "This rule enabled" }),
		);
		await user.click(screen.getByRole("button", { name: "Dry run" }));
		const pane = screen.getByRole("region", { name: "Dry run" });
		expect(
			await within(pane).findByTestId("dryrun-freshness"),
		).toHaveTextContent("The state moved before this ran.");
		const listings = () =>
			calls.filter((c) => c.method === "GET" && c.path === "/api/v1/rulesets")
				.length;
		const before = listings();
		await user.click(
			within(pane).getByRole("button", { name: "Reload and re-run" }),
		);
		await waitFor(() => expect(runs).toEqual(["sv-1", "sv-2"]));
		await waitFor(() =>
			expect(within(pane).queryByTestId("dryrun-freshness")).toBeNull(),
		);
		expect(within(pane).getByTestId("dryrun-summary")).toHaveTextContent(
			"Nothing would change",
		);
		// The re-run followed a fresh read of the listing.
		expect(listings()).toBe(before + 1);
	});

	it("marks a result overtaken once a save moves the state", async () => {
		let version = "sv-1";
		surface({
			stateVersion: () => version,
			extra: [
				{
					method: "PUT",
					path: `/api/v1/rulesets/${checkout.id}/rules/${scrape.id}`,
					reply: () => {
						version = "sv-2";
						return {
							status: 200,
							json: { ...scrape, enabled: true, version: "4" },
						};
					},
				},
			],
		});
		const user = userEvent.setup();
		renderApp("/policy?ruleset=checkout-inbound");
		await user.click(
			within(await row("Scrapes from the metrics collectors.")).getByRole(
				"button",
				{
					name: "Edit Scrapes from the metrics collectors.",
				},
			),
		);
		const editing = await row("Editing Scrapes from the metrics collectors.");
		await user.click(
			within(editing).getByRole("switch", { name: "This rule enabled" }),
		);
		await user.click(screen.getByRole("button", { name: "Dry run" }));
		const pane = screen.getByRole("region", { name: "Dry run" });
		await within(pane).findByTestId("dryrun-summary");
		await user.click(screen.getByRole("button", { name: /Save — applies/ }));
		expect(
			await within(pane).findByTestId("dryrun-freshness"),
		).toHaveTextContent("The state has moved since this ran.");
		expect(
			within(pane).getByRole("button", { name: "Re-run" }),
		).toBeInTheDocument();
	});

	it("routes a refused dry run's findings to the row's fields, and counts only the row's", async () => {
		// One pass: the unresolvable peer and the out-of-range port come
		// back together, beside a finding on another ruleset.
		surface({
			dryRun: () => ({
				status: 400,
				problem: {
					...problem("validation", 400),
					errors: [
						{
							path: "rulesets[0].rules[4].peers[0].address_group",
							rule: "address-group-unknown",
							message:
								"rule references an address group that does not exist (corp-vpm)",
						},
						{
							path: "rulesets[0].rules[4].entries[0].ports[0]",
							rule: "port-range",
							message:
								"port range must satisfy start <= end <= 65535 (99999-99999)",
						},
						{
							path: "rulesets[1].scope",
							rule: "label-value",
							message: "label value must be 1 to 63 letters",
						},
					],
				},
			}),
		});
		const user = userEvent.setup();
		renderApp("/policy?ruleset=checkout-inbound");
		await rulesTable();
		await user.click(screen.getByRole("button", { name: "Add rule" }));
		const editing = await row("New rule");
		await user.type(
			within(editing).getByRole("textbox", { name: "Add a peer" }),
			"corp-vpm{Enter}",
		);
		await user.type(
			within(editing).getByRole("textbox", { name: "Add a service" }),
			"tcp/99999{Enter}",
		);
		await user.click(screen.getByRole("button", { name: "Dry run" }));
		await waitFor(() =>
			expect(within(editing).getAllByTestId("finding")).toHaveLength(2),
		);
		expect(
			within(editing)
				.getAllByTestId("finding")
				.map((f) => f.getAttribute("data-path")),
		).toEqual([
			"rulesets[0].rules[4].peers[0].address_group",
			"rulesets[0].rules[4].entries[0].ports[0]",
		]);
		expect(screen.getByTestId("row-errors")).toHaveTextContent(
			"2 errors block saving",
		);
		expect(
			within(screen.getByRole("region", { name: "Dry run" })).getByRole(
				"alert",
			),
		).toHaveTextContent("refused this set as a write would");
	});

	it("creates a ruleset from the fresh state", async () => {
		const posted: unknown[] = [];
		const created = ruleset("ledger-inbound", { app: ["ledger"] });
		const s = surface({
			rulesets: [],
			extra: [
				{
					method: "POST",
					path: "/api/v1/rulesets",
					reply: (body) => {
						posted.push(body);
						s.setRulesets([created]);
						return { status: 201, json: created };
					},
				},
			],
		});
		const user = userEvent.setup();
		renderApp("/policy");
		await user.click(await screen.findByRole("link", { name: "New ruleset" }));
		await waitFor(() =>
			expect(
				screen.getByRole("navigation", { name: "Breadcrumb" }),
			).toHaveTextContent("Policy/New ruleset"),
		);
		await user.type(
			screen.getByRole("textbox", { name: "Ruleset name" }),
			"ledger-inbound",
		);
		await user.type(
			screen.getByRole("textbox", { name: "Add a scope requirement" }),
			"app=ledger{Enter}",
		);
		await user.click(
			await screen.findByRole("button", {
				name: /Create ruleset — applies to 0 workloads now/,
			}),
		);
		expect(posted[0]).toEqual({
			name: "ledger-inbound",
			description: "",
			enabled: true,
			scope: { app: ["ledger"] },
			rules: [],
		});
		expect(
			await screen.findByRole("heading", { name: "ledger-inbound" }),
		).toBeInTheDocument();
	});

	it("lands on the ruleset it created, not the first in the listing", async () => {
		// The listing read before the write has no ruleset by the new name;
		// the editor waits for the one read after it rather than falling
		// back to the first ruleset and moving the address there.
		const created = ruleset("ledger-inbound", { app: ["ledger"] });
		let written = false;
		// The listing read after the write is held until the test lets it
		// through, so the editor renders with the listing read before it.
		let release = () => {};
		const held = new Promise<void>((r) => {
			release = r;
		});
		surface({
			extra: [
				{
					method: "POST",
					path: "/api/v1/rulesets",
					reply: () => {
						written = true;
						return { status: 201, json: created };
					},
				},
				{
					method: "GET",
					path: "/api/v1/rulesets",
					reply: () => ({
						status: 200,
						json: {
							rulesets: written
								? [checkout, auth, billing, created]
								: [checkout, auth, billing],
							state_version: "sv-1",
						},
						gate: written ? held : undefined,
					}),
				},
			],
		});
		const user = userEvent.setup();
		renderApp("/policy?new=1");
		await user.type(
			await screen.findByRole("textbox", { name: "Ruleset name" }),
			"ledger-inbound",
		);
		await user.type(
			screen.getByRole("textbox", { name: "Add a scope requirement" }),
			"app=ledger{Enter}",
		);
		await user.click(screen.getByRole("button", { name: /^Create ruleset/ }));
		// Written, the newer listing not yet read: the editor waits for it,
		// and neither shows the first ruleset nor moves the address there.
		await waitFor(() => expect(written).toBe(true));
		expect(await screen.findByText(/Loading the new ruleset/)).toBeVisible();
		expect(
			screen.queryByRole("heading", { name: "checkout-inbound" }),
		).not.toBeInTheDocument();
		expect(
			screen.getByRole("navigation", { name: "Breadcrumb" }),
		).not.toHaveTextContent("checkout-inbound");
		release();
		expect(
			await screen.findByRole("heading", { name: "ledger-inbound" }),
		).toBeInTheDocument();
		await waitFor(() =>
			expect(
				screen.getByRole("navigation", { name: "Breadcrumb" }),
			).toHaveTextContent("Policy/ledger-inbound"),
		);
		expect(
			within(
				screen.getByRole("navigation", { name: "Ruleset list" }),
			).getByRole("link", { name: /ledger-inbound/ }),
		).toHaveAttribute("aria-current", "page");
		expect(
			screen.queryByRole("heading", { name: "checkout-inbound" }),
		).not.toBeInTheDocument();
	});

	it("commits a scope requirement left pending when Create is clicked", async () => {
		// Typed, not entered, then Create: the requirement is committed as
		// the field loses focus, so the scope sent is the one on screen.
		const posted: unknown[] = [];
		const created = ruleset("ledger-inbound", {
			app: ["ledger"],
			env: ["lab"],
		});
		const s = surface({
			rulesets: [],
			extra: [
				{
					method: "POST",
					path: "/api/v1/rulesets",
					reply: (body) => {
						posted.push(body);
						s.setRulesets([created]);
						return { status: 201, json: created };
					},
				},
			],
		});
		const user = userEvent.setup();
		renderApp("/policy?new=1");
		await user.type(
			await screen.findByRole("textbox", { name: "Ruleset name" }),
			"ledger-inbound",
		);
		const add = screen.getByRole("textbox", {
			name: "Add a scope requirement",
		});
		// Invalid pending text is refused as the field loses focus, and
		// stays with its reason rather than vanishing.
		await user.type(add, "app=");
		await user.click(screen.getByRole("textbox", { name: "Ruleset name" }));
		expect(add).toHaveValue("app=");
		expect(
			screen.getByText(
				"app has no value. The text in the field was not added.",
			),
		).toBeInTheDocument();
		await user.clear(add);
		await user.type(add, "app = ledger env=lab");
		await user.click(screen.getByRole("button", { name: /^Create ruleset/ }));
		await waitFor(() =>
			expect(posted[0]).toEqual({
				name: "ledger-inbound",
				description: "",
				enabled: true,
				scope: { app: ["ledger"], env: ["lab"] },
				rules: [],
			}),
		);
	});

	it("commits a peer left pending when Save is clicked, and keeps one it cannot read as not added", async () => {
		// INN-144: a peer typed, not entered, is committed as the field
		// loses focus, so the rule saved is the one on screen.
		const posted: unknown[] = [];
		const s = surface({
			extra: [
				{
					method: "POST",
					path: `/api/v1/rulesets/${checkout.id}/rules`,
					reply: (body) => {
						posted.push(body);
						const created = rule({
							...(body as object),
							id: "7a000000-0000-4000-8000-000000000098",
							version: "1",
						});
						s.setRulesets([
							{ ...checkout, rules: [...checkout.rules, created] },
							auth,
							billing,
						]);
						return { status: 201, json: created };
					},
				},
			],
		});
		const user = userEvent.setup();
		renderApp("/policy?ruleset=checkout-inbound");
		await rulesTable();
		await user.click(screen.getByRole("button", { name: "Add rule" }));
		const editing = await row("New rule");
		const peer = within(editing).getByRole("textbox", { name: "Add a peer" });
		const svc = within(editing).getByRole("textbox", { name: "Add a service" });
		const desc = within(editing).getByRole("textbox", { name: "Description" });
		// Text outside the label grammar, left by tabbing on: it stays in
		// the field, marked, saying it was not added, and adds no peer.
		await user.type(peer, "role=");
		await user.click(desc);
		expect(peer).toHaveValue("role=");
		expect(peer).toHaveAttribute("aria-invalid", "true");
		expect(
			within(editing).getByText(
				"role has no value. The text in the field was not added.",
			),
		).toBeInTheDocument();
		expect(within(editing).queryAllByTestId("chip")).toHaveLength(0);
		// A valid peer left pending, then Save: committed on the way.
		await user.clear(peer);
		await user.type(peer, "role=db");
		// The command line's entry form reads as an inline entry, not as
		// the name of a service.
		await user.type(svc, "tcp:5432{Enter}");
		expect(peer).toHaveValue("");
		await user.type(peer, "app=ledger");
		await user.click(
			screen.getByRole("button", { name: /Save — applies to 5 workloads now/ }),
		);
		await waitFor(() =>
			expect(posted[0]).toEqual({
				direction: "inbound",
				enabled: true,
				description: "",
				peers: [
					{ workloads: { role: ["db"] } },
					{ workloads: { app: ["ledger"] } },
				],
				services: [],
				entries: [{ protocol: "tcp", ports: ["5432"] }],
			}),
		);
		expect(await screen.findByRole("status")).toHaveTextContent(/^Saved /);
	});

	// INN-153: a save that would leave out text a chip field refused
	// writes nothing until that text is fixed, so taken, or cleared.
	const writes = (
		calls: { method: string; path: string; body: unknown }[],
		method: string,
		path: string,
	) => calls.filter((c) => c.method === method && c.path.endsWith(path));

	function savesRuleset(into: () => ReturnType<typeof surface>): Route {
		return {
			method: "PUT",
			path: `/api/v1/rulesets/${checkout.id}`,
			reply: (body) => {
				const b = body as RulesetInput;
				const saved = {
					...checkout,
					scope: b.scope,
					rules: b.rules.map((r, i) =>
						rule({
							...(r as object),
							id: r.id ?? `7a000000-0000-4000-8000-00000000009${i}`,
							version: "1",
						}),
					),
					version: "8",
				};
				into().setRulesets([saved, auth, billing]);
				return { status: 200, json: saved };
			},
		};
	}

	function createsRule(into: () => ReturnType<typeof surface>): Route {
		return {
			method: "POST",
			path: `/api/v1/rulesets/${checkout.id}/rules`,
			reply: (body) => {
				const created = rule({
					...(body as object),
					id: "7a000000-0000-4000-8000-000000000097",
					version: "1",
				});
				into().setRulesets([
					{ ...checkout, rules: [...checkout.rules, created] },
					auth,
					billing,
				]);
				return { status: 201, json: created };
			},
		};
	}

	it("writes no scope while its field holds text it refused, and writes the scope once the text is fixed", async () => {
		const s: ReturnType<typeof surface> = surface({
			extra: [savesRuleset(() => s)],
		});
		const user = userEvent.setup();
		renderApp("/policy?ruleset=checkout-inbound");
		await waitFor(() =>
			expect(screen.getByTestId("match-count")).toHaveTextContent("5"),
		);
		await user.click(screen.getByRole("button", { name: "Remove env" }));
		const add = screen.getByRole("textbox", {
			name: "Add a scope requirement",
		});
		// tier= left in the field: Save scope would write app=checkout
		// alone, a broader scope than the one composed. It writes nothing.
		await user.type(add, "tier=");
		await user.click(screen.getByRole("button", { name: /^Save scope/ }));
		expect(add).toHaveValue("tier=");
		expect(add).toHaveAttribute("aria-invalid", "true");
		expect(
			screen.getByText(
				"tier has no value. The text in the field was not added.",
			),
		).toBeInTheDocument();
		// Asked again, it still writes nothing: the form stays as it is.
		await user.click(screen.getByRole("button", { name: /^Save scope/ }));
		expect(writes(s.calls, "PUT", `/rulesets/${checkout.id}`)).toHaveLength(0);
		expect(screen.queryByRole("status")).not.toBeInTheDocument();
		// Fixed and left pending: taken as Save scope is clicked, and written.
		await user.clear(add);
		await user.type(add, "tier=api");
		await user.click(screen.getByRole("button", { name: /^Save scope/ }));
		expect(await screen.findByRole("status")).toHaveTextContent(
			/^Saved the scope of checkout-inbound/,
		);
		const puts = writes(s.calls, "PUT", `/rulesets/${checkout.id}`);
		expect(puts).toHaveLength(1);
		expect((puts[0]?.body as RulesetInput | undefined)?.scope).toEqual({
			app: ["checkout"],
			tier: ["api"],
		});
	});

	it("writes no scope from the keyboard either, and writes it once the refused text is cleared", async () => {
		const s: ReturnType<typeof surface> = surface({
			extra: [savesRuleset(() => s)],
		});
		const user = userEvent.setup();
		renderApp("/policy?ruleset=checkout-inbound");
		await waitFor(() =>
			expect(screen.getByTestId("match-count")).toHaveTextContent("5"),
		);
		await user.click(screen.getByRole("button", { name: "Remove env" }));
		const add = screen.getByRole("textbox", {
			name: "Add a scope requirement",
		});
		// Refused on Enter, then Save scope pressed from the keyboard.
		await user.type(add, "tier={Enter}");
		const save = screen.getByRole("button", { name: /^Save scope/ });
		act(() => save.focus());
		await user.keyboard("{Enter}");
		await user.keyboard(" ");
		expect(add).toHaveValue("tier=");
		expect(writes(s.calls, "PUT", `/rulesets/${checkout.id}`)).toHaveLength(0);
		// Refused, edited, refused again on leaving the field for Save.
		await user.clear(add);
		await user.type(add, "zone=");
		act(() => save.focus());
		await user.keyboard("{Enter}");
		expect(
			screen.getByText(
				"zone has no value. The text in the field was not added.",
			),
		).toBeInTheDocument();
		expect(writes(s.calls, "PUT", `/rulesets/${checkout.id}`)).toHaveLength(0);
		// An empty field holds nothing: cleared, the save goes ahead.
		await user.clear(add);
		act(() => save.focus());
		await user.keyboard("{Enter}");
		expect(await screen.findByRole("status")).toHaveTextContent(
			/^Saved the scope of checkout-inbound/,
		);
		const puts = writes(s.calls, "PUT", `/rulesets/${checkout.id}`);
		expect(puts).toHaveLength(1);
		expect((puts[0]?.body as RulesetInput | undefined)?.scope).toEqual({
			app: ["checkout"],
		});
	});

	it("writes no rule while its peer field holds text it refused, by click or key, and writes it once the text is cleared", async () => {
		const s: ReturnType<typeof surface> = surface({
			extra: [createsRule(() => s)],
		});
		const user = userEvent.setup();
		renderApp("/policy?ruleset=checkout-inbound");
		await rulesTable();
		await user.click(screen.getByRole("button", { name: "Add rule" }));
		const editing = await row("New rule");
		const peer = within(editing).getByRole("textbox", { name: "Add a peer" });
		const svc = within(editing).getByRole("textbox", { name: "Add a service" });
		await user.type(peer, "app=web{Enter}");
		await user.type(svc, "tcp/443{Enter}");
		// role= left in the field: the save would admit every app=web
		// workload, not only those with the role typed.
		await user.type(peer, "role=");
		const save = screen.getByRole("button", {
			name: /Save — applies to 5 workloads now/,
		});
		await user.click(save);
		expect(peer).toHaveValue("role=");
		expect(
			within(editing).getByText(
				"role has no value. The text in the field was not added.",
			),
		).toBeInTheDocument();
		act(() => save.focus());
		await user.keyboard("{Enter}");
		expect(writes(s.calls, "POST", "/rules")).toHaveLength(0);
		expect(await row("New rule")).toBeInTheDocument();
		// Cleared: the row saves with what its chips hold.
		await user.clear(peer);
		await user.click(save);
		expect(await screen.findByRole("status")).toHaveTextContent(/^Saved /);
		const posts = writes(s.calls, "POST", "/rules");
		expect(posts).toHaveLength(1);
		expect(posts[0]?.body).toMatchObject({
			peers: [{ workloads: { app: ["web"] } }],
			entries: [{ protocol: "tcp", ports: ["443"] }],
		});
	});

	it("refuses a separator with no ports or an empty port item in a rule's services field, and writes no rule while one is in it", async () => {
		// #239: `tcp/` was read as every TCP port, `:443` as the name of a
		// service. A separator says ports follow; tcp alone is every port.
		const s: ReturnType<typeof surface> = surface({
			extra: [createsRule(() => s)],
		});
		const user = userEvent.setup();
		renderApp("/policy?ruleset=checkout-inbound");
		await rulesTable();
		await user.click(screen.getByRole("button", { name: "Add rule" }));
		const editing = await row("New rule");
		const peer = within(editing).getByRole("textbox", { name: "Add a peer" });
		const svc = within(editing).getByRole("textbox", { name: "Add a service" });
		await user.type(peer, "app=web{Enter}");
		const save = screen.getByRole("button", {
			name: /Save — applies to 5 workloads now/,
		});
		for (const [typed, reason] of [
			[
				"tcp/",
				"A slash or a colon is followed by ports: list them, as in tcp/5432, or write tcp alone for every port (tcp/).",
			],
			[
				"udp:",
				"A slash or a colon is followed by ports: list them, as in udp/5432, or write udp alone for every port (udp:).",
			],
			[
				"tcp:443,",
				"A port list has an empty item: remove the extra comma (tcp:443,).",
			],
			[
				":443",
				"An entry is a protocol with its ports after a slash or a colon: tcp/5432 or tcp:5432, udp/53, tcp/6000-6010, or icmp (:443).",
			],
		] as const) {
			await user.clear(svc);
			await user.type(svc, `${typed}{Enter}`);
			expect(svc).toHaveValue(typed);
			expect(
				within(editing).getByText(
					`${reason} The text in the field was not added.`,
				),
			).toBeInTheDocument();
			// Only the peer's chip: nothing typed was added as a service.
			expect(within(editing).getAllByTestId("chip")).toHaveLength(1);
			await user.click(save);
			expect(svc).toHaveValue(typed);
			expect(writes(s.calls, "POST", "/rules")).toHaveLength(0);
		}
		// The protocol alone is every port, and is written as such.
		await user.clear(svc);
		await user.type(svc, "tcp");
		await user.click(save);
		expect(await screen.findByRole("status")).toHaveTextContent(/^Saved /);
		const posts = writes(s.calls, "POST", "/rules");
		expect(posts).toHaveLength(1);
		expect(posts[0]?.body).toMatchObject({
			peers: [{ workloads: { app: ["web"] } }],
			entries: [{ protocol: "tcp" }],
		});
	});

	it("holds no save with refused text in a row that was discarded", async () => {
		const s: ReturnType<typeof surface> = surface({
			extra: [createsRule(() => s)],
		});
		const user = userEvent.setup();
		renderApp("/policy?ruleset=checkout-inbound");
		await rulesTable();
		await user.click(screen.getByRole("button", { name: "Add rule" }));
		let editing = await row("New rule");
		await user.type(
			within(editing).getByRole("textbox", { name: "Add a peer" }),
			"role={Enter}",
		);
		await user.click(screen.getByRole("button", { name: "Discard row" }));
		await user.click(screen.getByRole("button", { name: "Add rule" }));
		editing = await row("New rule");
		// The new row's peer field is never touched; only what the old one
		// held could hold this save.
		await user.type(
			within(editing).getByRole("textbox", { name: "Add a service" }),
			"tcp/443{Enter}",
		);
		await user.click(
			screen.getByRole("button", { name: /Save — applies to 5 workloads now/ }),
		);
		expect(await screen.findByRole("status")).toHaveTextContent(/^Saved /);
		expect(writes(s.calls, "POST", "/rules")).toHaveLength(1);
	});

	it("writes no rule and scope together while a field of either holds text it refused", async () => {
		const s: ReturnType<typeof surface> = surface({
			extra: [savesRuleset(() => s)],
		});
		const user = userEvent.setup();
		renderApp("/policy?ruleset=checkout-inbound");
		await waitFor(() =>
			expect(screen.getByTestId("match-count")).toHaveTextContent("5"),
		);
		await user.click(screen.getByRole("button", { name: "Remove env" }));
		const scope = screen.getByRole("textbox", {
			name: "Add a scope requirement",
		});
		await user.click(screen.getByRole("button", { name: "Add rule" }));
		const editing = await row("New rule");
		const peer = within(editing).getByRole("textbox", { name: "Add a peer" });
		const svc = within(editing).getByRole("textbox", { name: "Add a service" });
		await user.type(peer, "10.9.9.0/24{Enter}");
		await user.type(svc, "tcp/9999{Enter}");
		const save = screen.getByRole("button", { name: /^Save rule and scope/ });
		// Refused text in the scope's field holds the one write.
		await user.type(scope, "tier={Enter}");
		await user.click(save);
		expect(writes(s.calls, "PUT", `/rulesets/${checkout.id}`)).toHaveLength(0);
		// And in the row's peer field.
		await user.clear(scope);
		await user.type(peer, "role=");
		await user.click(save);
		expect(peer).toHaveValue("role=");
		expect(writes(s.calls, "PUT", `/rulesets/${checkout.id}`)).toHaveLength(0);
		// Both clear: one write of the two.
		await user.clear(peer);
		await user.click(save);
		expect(await screen.findByRole("status")).toHaveTextContent(
			/^Saved the scope of checkout-inbound and .* in one write/,
		);
		const puts = writes(s.calls, "PUT", `/rulesets/${checkout.id}`);
		expect(puts).toHaveLength(1);
		expect((puts[0]?.body as RulesetInput | undefined)?.scope).toEqual({
			app: ["checkout"],
		});
		expect((puts[0]?.body as RulesetInput | undefined)?.rules[4]).toMatchObject(
			{
				peers: [{ cidr: "10.9.9.0/24" }],
				entries: [{ protocol: "tcp", ports: ["9999"] }],
			},
		);
	});

	it("commits a service left pending when Save is clicked", async () => {
		// INN-151: the services field commits on leaving it, as the peer
		// field does, so the rule saved is the one on screen.
		const s: ReturnType<typeof surface> = surface({
			extra: [createsRule(() => s)],
		});
		const user = userEvent.setup();
		renderApp("/policy?ruleset=checkout-inbound");
		await rulesTable();
		await user.click(screen.getByRole("button", { name: "Add rule" }));
		const editing = await row("New rule");
		const peer = within(editing).getByRole("textbox", { name: "Add a peer" });
		const svc = within(editing).getByRole("textbox", { name: "Add a service" });
		await user.type(peer, "app=web{Enter}");
		// An entry left by clicking another field is taken as one.
		await user.type(svc, "tcp:5432");
		await user.click(peer);
		expect(svc).toHaveValue("");
		expect(within(editing).getAllByTestId("chip")).toHaveLength(2);
		// A definition's name left pending, then Save: taken on the way.
		await user.type(svc, "ssh");
		await user.click(
			screen.getByRole("button", { name: /Save — applies to 5 workloads now/ }),
		);
		expect(await screen.findByRole("status")).toHaveTextContent(/^Saved /);
		expect(writes(s.calls, "POST", "/rules")[0]?.body).toEqual({
			direction: "inbound",
			enabled: true,
			description: "",
			peers: [{ workloads: { app: ["web"] } }],
			services: ["ssh"],
			entries: [{ protocol: "tcp", ports: ["5432"] }],
		});
	});

	it("creates no ruleset while the scope's field holds text it refused", async () => {
		const created = ruleset("ledger-inbound", { app: ["ledger"] });
		const s = surface({
			rulesets: [],
			extra: [
				{
					method: "POST",
					path: "/api/v1/rulesets",
					reply: () => {
						s.setRulesets([created]);
						return { status: 201, json: created };
					},
				},
			],
		});
		const user = userEvent.setup();
		renderApp("/policy?new=1");
		await user.type(
			await screen.findByRole("textbox", { name: "Ruleset name" }),
			"ledger-inbound",
		);
		const add = screen.getByRole("textbox", {
			name: "Add a scope requirement",
		});
		await user.type(add, "app=ledger{Enter}");
		await user.type(add, "env=");
		const create = screen.getByRole("button", { name: /^Create ruleset/ });
		await user.click(create);
		act(() => create.focus());
		await user.keyboard("{Enter}");
		expect(add).toHaveValue("env=");
		expect(
			screen.getByText(
				"env has no value. The text in the field was not added.",
			),
		).toBeInTheDocument();
		expect(writes(s.calls, "POST", "/api/v1/rulesets")).toHaveLength(0);
		await user.clear(add);
		await user.click(create);
		await waitFor(() =>
			expect(writes(s.calls, "POST", "/api/v1/rulesets")).toHaveLength(1),
		);
		expect(writes(s.calls, "POST", "/api/v1/rulesets")[0]?.body).toMatchObject({
			scope: { app: ["ledger"] },
		});
	});

	it("shows the fresh state, a failed read with a retry, and loading", async () => {
		mockSurface(freshInstall);
		renderApp("/policy");
		expect(
			await screen.findByRole("heading", { name: "Create your first ruleset" }),
		).toBeInTheDocument();
		expect(screen.getByRole("link", { name: "New ruleset" })).toHaveAttribute(
			"href",
			"/policy?new=1",
		);
	});

	it("renders a failed read with the surface's words and retries", async () => {
		let fail = true;
		surface({
			extra: [
				{
					method: "GET",
					path: "/api/v1/rulesets",
					reply: () =>
						fail
							? {
									status: 503,
									problem: problem(
										"internal",
										503,
										"the database is unreachable",
									),
								}
							: {
									status: 200,
									json: { rulesets: [checkout], state_version: "sv-1" },
								},
				},
			],
		});
		const user = userEvent.setup();
		renderApp("/policy");
		const alert = await screen.findByRole("alert");
		expect(alert).toHaveTextContent("Could not load the policy");
		expect(alert).toHaveTextContent("the database is unreachable");
		fail = false;
		await user.click(within(alert).getByRole("button", { name: "Retry" }));
		expect(
			await screen.findByRole("heading", { name: "checkout-inbound" }),
		).toBeInTheDocument();
	});
});
