import { describe, expect, it } from "vitest";
import type { DryRunResult, Rollup } from "@/api/schema";
import { minutesAgo, notActivated, workload } from "@/test/fixtures";
import { rollupOf, wref } from "@/test/map";
import { rule, ruleset } from "@/test/review";
import { pairSuggestion } from "./link";
import {
	attachFindings,
	bannerText,
	combinedSave,
	defined,
	deltaLines,
	dirty,
	draftInput,
	draftOf,
	entryText,
	freshness,
	labelMeant,
	matchedHosts,
	namesOf,
	outstanding,
	parseEntry,
	parsePeer,
	parseService,
	peerChip,
	planDryRun,
	recency,
	referencesTo,
	ruleLabeler,
	scopeFindings,
	scopeMix,
	servicesCell,
	splitEntries,
	splitList,
	trafficByRule,
	unknownOf,
	withLabelHint,
} from "./model";

const ssh = {
	id: "5f000000-0000-4000-8000-000000000001",
	name: "ssh",
	entries: [{ protocol: "tcp" as const, ports: ["22"] }],
	version: "1",
	created_at: minutesAgo(600),
	updated_at: minutesAgo(600),
};
const vpn = {
	id: "6f000000-0000-4000-8000-000000000001",
	name: "corp-vpn",
	cidrs: ["10.40.0.0/16"],
	version: "1",
	created_at: minutesAgo(600),
	updated_at: minutesAgo(600),
};
const names = namesOf([ssh], [vpn]);

describe("cells", () => {
	it("draws a selector peer as one chip requiring all of its labels", () => {
		expect(
			peerChip(
				{ workloads: { env: ["prod"], app: ["storefront-api"] } },
				names,
			),
		).toEqual({
			tag: "LABELS",
			text: "app=storefront-api env=prod",
			reference: false,
			requirements: [
				{ key: "app", values: ["storefront-api"] },
				{ key: "env", values: ["prod"] },
			],
		});
		expect(peerChip({ workloads: { app: ["a", "b"] } }, names).text).toBe(
			"app=a|b",
		);
		expect(peerChip({ address_group: vpn.id }, names)).toEqual({
			tag: "GROUP",
			text: "corp-vpn",
			reference: true,
			detail: "10.40.0.0/16",
		});
		expect(peerChip({ cidr: "10.40.0.0/33" }, names)).toEqual({
			tag: "CIDR",
			text: "10.40.0.0/33",
			reference: false,
		});
	});

	it("lists the union of referenced services and inline entries, each in its own form", () => {
		expect(
			servicesCell(
				{
					services: [ssh.id, "svc_legacy_ldap"],
					entries: [
						{ protocol: "tcp", ports: ["389", "6000-6010"] },
						{ protocol: "icmp" },
						{ protocol: "udp" },
					],
				},
				names,
			),
		).toEqual([
			{ tag: "REF", text: "ssh", reference: true, detail: "tcp/22" },
			{ tag: "REF", text: "svc_legacy_ldap", reference: true },
			{ tag: "TCP", text: "389, 6000-6010", reference: false },
			{ tag: "ICMP", text: "", reference: false },
			{ tag: "UDP", text: "every port", reference: false },
		]);
		expect(servicesCell({ services: [ssh.id] }, names)).toHaveLength(1);
		expect(servicesCell({ entries: [{ protocol: "tcp" }] }, names)).toEqual([
			{ tag: "TCP", text: "every port", reference: false },
		]);
	});

	it("cues a rule created or changed in the last day, from its instants", () => {
		const now = Date.parse("2026-10-04T12:00:00Z");
		const ago = (m: number) => new Date(now - m * 60_000).toISOString();
		expect(recency(rule({ created_at: ago(180) }), now)).toBe("added 3h ago");
		expect(
			recency(rule({ created_at: ago(4000), updated_at: ago(30) }), now),
		).toBe("changed 30m ago");
		expect(
			recency(rule({ created_at: ago(4000), updated_at: ago(3000) }), now),
		).toBeNull();
	});
});

describe("traffic", () => {
	const group = (
		authored: string,
		protocol: string,
		connections: number,
		workloads: number,
	) => ({
		keys: {
			rule: {
				id: `${authored}/${protocol}`,
				authored_rule_id: authored,
				protocol: protocol as "tcp",
			},
		},
		workload_count: workloads,
		flow_count: 1,
		connection_count: connections,
		byte_count: 0,
		first_seen: minutesAgo(60),
		last_seen: minutesAgo(1),
	});

	it("folds a rule's protocols, with the workload count a lower bound across them", () => {
		const r: Rollup = {
			...rollupOf([
				group("a", "tcp", 400_000, 40),
				group("b", "tcp", 88, 12),
				group("b", "udp", 12, 9),
				{ ...group("x", "tcp", 5, 1), keys: { rule: null } },
			]),
			group_by: ["rule"],
		};
		const t = trafficByRule(r);
		expect(t.get("a")).toEqual({
			connections: 400_000,
			workloads: 40,
			atLeast: false,
		});
		expect(t.get("b")).toEqual({
			connections: 100,
			workloads: 12,
			atLeast: true,
		});
		expect(t.size).toBe(2);
	});
});

describe("scope", () => {
	it("joins the preview with the scoped walk for the mode mix and the list", () => {
		const a = workload({ hostname: "checkout-prod-02", mode: "simulation" });
		const b = workload({
			hostname: "checkout-prod-07",
			mode: "simulation",
			sync: { state: "degraded", inbound: notActivated(41, 42) },
		});
		const c = workload({ hostname: "checkout-prod-01", mode: "visibility" });
		const d = workload({ hostname: "checkout-prod-03", mode: "enforced" });
		const m = {
			count: 4,
			matched: [a, b, c, d].map((w) => wref(w.id, w.hostname, w.labels)),
			byId: new Map([a, b, c, d].map((w) => [w.id, w])),
		};
		expect(scopeMix(m)).toEqual({
			simulation: 2,
			visibility: 1,
			enforced: 1,
			degraded: 1,
			offline: 0,
			pending: 0,
		});
		expect(matchedHosts(m).map((h) => [h.hostname, h.issue])).toEqual([
			["checkout-prod-07", "degraded"],
			["checkout-prod-01", null],
			["checkout-prod-02", null],
			["checkout-prod-03", null],
		]);
	});

	it("states the immediate effect, and what enforced workloads do only when there are some", () => {
		const mix = {
			simulation: 40,
			visibility: 2,
			enforced: 0,
			degraded: 1,
			offline: 0,
			pending: 0,
		};
		expect(bannerText({ enabled: true, count: 42, mix })).toBe(
			"There is no draft. Saving an enabled rule re-renders the 42 workloads in scope and pushes the change to their agents immediately. Workloads in simulation still drop nothing.",
		);
		expect(
			bannerText({ enabled: true, count: 3, mix: { ...mix, enforced: 1 } }),
		).toContain(
			"1 enforced workload drops what no enabled rule admits; workloads in simulation still drop nothing.",
		);
		expect(bannerText({ enabled: false, count: 42, mix })).toContain(
			"This ruleset is disabled, so its rules render onto no workload",
		);
	});

	it("places a scope's findings on its keys", () => {
		expect(
			scopeFindings(
				[
					{ path: "scope[tier]", rule: "label-values-required", message: "m" },
					{ path: "scope", rule: "selector-empty", message: "e" },
				],
				"scope",
			),
		).toEqual({
			keys: {
				tier: [
					{ path: "scope[tier]", rule: "label-values-required", message: "m" },
				],
			},
			whole: [{ path: "scope", rule: "selector-empty", message: "e" }],
		});
	});
});

describe("drafts and findings", () => {
	it("reads typed peers and services: selectors through the label grammar, the rest kept for admission", () => {
		expect(parsePeer("app=storefront-api env=prod")).toEqual({
			workloads: { app: ["storefront-api"], env: ["prod"] },
		});
		expect(parsePeer("app = a | b")).toEqual({
			workloads: { app: ["a", "b"] },
		});
		expect(parsePeer("tier=")).toEqual({ error: "tier has no value." });
		expect(parsePeer('app="web env"')).toHaveProperty("error");
		expect(parsePeer("10.40.0.0/33")).toEqual({ cidr: "10.40.0.0/33" });
		expect(parsePeer("corp-vpn")).toEqual({ address_group: "corp-vpn" });
		// Text shaped like an address is a CIDR however it is mistyped, so
		// admission refuses it as one rather than as an unknown group.
		for (const typo of [
			"10.0.0.999/8",
			"10.0.0.999/8!!",
			"10.0.0.0/8/",
			"10.0.0.0 /8",
			"192.168.1.0/24x",
			"fe80::1%eth0",
			"2001:db8::/129",
			"::1/",
		]) {
			expect(parsePeer(typo)).toEqual({ cidr: typo });
		}
		// Names stay names, digits and dots in them or not.
		for (const name of ["office", "db.prod", "vpn-10.40", "v6-edge", "cafe"]) {
			expect(parsePeer(name)).toEqual({ address_group: name });
		}
		// A label typed with ":" is a group name, as admission reads it.
		for (const name of ["role:db", "app:web env:prod", "team/owner:sre"]) {
			expect(parsePeer(name)).toEqual({ address_group: name });
		}
		// Addresses and prefixes with colons are read as addresses (#233).
		for (const addr of [
			"fd00::1",
			"::1",
			"2001:db8::8a2e:370:7334",
			"::ffff:10.0.0.1",
			"fe80::/10",
			"2001:db8::/32",
			"fd00::/8",
			"10.0.0.0/8",
			"10.1.2.3",
		]) {
			expect(parsePeer(addr)).toEqual({ cidr: addr });
		}
		expect(parseService("TCP/389")).toEqual({
			entry: { protocol: "tcp", ports: ["389"] },
		});
		expect(parseService("tcp/6000-6010, 6012")).toEqual({
			entry: { protocol: "tcp", ports: ["6000-6010", "6012"] },
		});
		expect(parseService("icmp")).toEqual({ entry: { protocol: "icmp" } });
		expect(parseService("svc_legacy_ldap")).toEqual({ ref: "svc_legacy_ldap" });
	});

	it("reads a rule's inline entry in either form, the one grammar a definition admits", () => {
		// The command line's colon form is the same entry as the slash
		// form the console draws, never the name of a service.
		for (const [colon, slash] of [
			["tcp:5432", "tcp/5432"],
			["UDP:53", "udp/53"],
			["tcp:6000-6010,6012", "tcp/6000-6010,6012"],
		] as const) {
			expect(parseService(colon)).toEqual(parseService(slash));
			expect(parseService(colon)).toEqual(parseEntry(slash));
			expect("entry" in parseService(colon)).toBe(true);
		}
		// A protocol alone is every port.
		expect(parseService("tcp")).toEqual({ entry: { protocol: "tcp" } });
		// Text written as an entry that the entry grammar refuses is
		// refused with its reason, never read as the name of a service.
		for (const text of [
			"tcp:",
			"tcp/",
			"udp:",
			"tcp:5432,",
			":5432",
			"/5432",
		]) {
			expect(parseService(text)).toEqual(parseEntry(text));
			expect(parseService(text)).toHaveProperty("error");
		}
		// A protocol the surface does not take is a name, as before.
		expect(parseService("sctp:5432")).toEqual({ ref: "sctp:5432" });
		// A link's service is read the same way: a refused entry is
		// unread, with its reason, not a name and not every port.
		const q = new URLSearchParams();
		q.set("via", "map");
		q.append("service", "tcp/");
		q.append("service", "tcp/443");
		const s = pairSuggestion(q);
		expect(s?.entries).toEqual([{ protocol: "tcp", ports: ["443"] }]);
		expect(s?.refs).toEqual([]);
		expect(s?.unread).toEqual([
			"tcp/: A slash or a colon is followed by ports: list them, as in tcp/5432, or write tcp alone for every port (tcp/).",
		]);
	});

	it("reads whitespace around a rule's inline entry as the control plane does (#242)", () => {
		// Whitespace before the separator is an entry, as on the command
		// line, never the name of a service definition.
		for (const text of ["tcp :5432", "tcp / 5432", " TCP : 5432 "]) {
			expect(parseService(text)).toEqual({
				entry: { protocol: "tcp", ports: ["5432"] },
			});
		}
		// Text written as an entry that the grammar refuses stays refused
		// with whitespace present, and is not read as a name.
		for (const text of ["tcp :", "tcp / ", "tcp :5432, ", " :5432", "icmp :"]) {
			expect(parseService(text)).toEqual(parseEntry(text));
			expect(parseService(text)).toHaveProperty("error");
		}
		expect(parseService(" tcp ")).toEqual({ entry: { protocol: "tcp" } });
		// A service definition's name is free text: one with spaces that
		// is not shaped as an entry is still a name.
		for (const name of ["tcp proxy", "Postgres primary", "udp 53 legacy"]) {
			expect(parseService(name)).toEqual({ ref: name });
		}
	});

	it("writes a new rule without an id, and a persisted one under its own", () => {
		const fresh = draftOf(null, "temp-1");
		expect(draftInput(fresh)).not.toHaveProperty("id");
		expect(draftInput(fresh, true).id).toBe("temp-1");
		const r = rule();
		const d = draftOf(r, "temp-2");
		expect(draftInput(d, true).id).toBe(r.id);
		expect(dirty(d)).toBe(false);
		expect(dirty({ ...d, description: "changed" })).toBe(true);
		expect(dirty(fresh)).toBe(true);
	});

	it("attaches findings at the paths they name, and drops one with its element", () => {
		const d = draftOf(null, "t");
		d.peers = [
			{ key: "p0", value: { cidr: "10.40.0.0/33" } },
			{ key: "p1", value: { workloads: { tier: [] } } },
		];
		d.refs = [{ key: "s0", value: "svc_legacy_ldap" }];
		d.entries = [{ key: "e0", value: { protocol: "tcp", ports: ["389"] } }];
		const cidr = {
			path: "rulesets[0].rules[4].peers[0].cidr",
			rule: "cidr",
			message: "10.40.0.0/33 is not a valid CIDR",
		};
		const tier = {
			path: "rulesets[0].rules[4].peers[1].workloads[tier]",
			rule: "label-values-required",
			message: "no values",
		};
		const ref = {
			path: "rulesets[0].rules[4].services[0]",
			rule: "service-unknown",
			message: "unknown",
		};
		const other = {
			path: "rulesets[1].name",
			rule: "name-required",
			message: "",
		};
		const a = attachFindings(
			d,
			[cidr, tier, ref, other],
			"rulesets[0].rules[4]",
		);
		expect(a.elements).toEqual({ p0: [cidr], p1: [tier], s0: [ref] });
		// Another ruleset's finding is not this row's, and does not block
		// its save.
		expect(a.row).toEqual([]);
		expect(outstanding(d, a)).toBe(3);
		// Removing the bad prefix takes its finding with it; the others stay
		// on their own elements.
		const fixed = { ...d, peers: d.peers.slice(1) };
		expect(outstanding(fixed, a)).toBe(2);
		// A rule-level write's paths are relative to the rule.
		const b = attachFindings(d, [
			{
				path: "peers[1].workloads[tier]",
				rule: "label-values-required",
				message: "",
			},
			{ path: "services", rule: "services-required", message: "" },
		]);
		expect(Object.keys(b.elements)).toEqual(["p1"]);
		expect(b.columns.services).toHaveLength(1);
	});
});

describe("a label typed as a group name", () => {
	it("reads key:value text as the label it would be with =", () => {
		expect(labelMeant("role:db")).toBe("role=db");
		expect(labelMeant("app:web env:prod")).toBe("app=web env=prod");
		expect(labelMeant("app:web, env:prod")).toBe("app=web env=prod");
		expect(labelMeant("role:db|cache")).toBe("role=db|cache");
		expect(labelMeant("team/owner:sre")).toBe("team/owner=sre");
		// Not a label with "=" either, or not shaped key:value.
		for (const name of [
			"corp-vpn",
			"role:",
			":db",
			"a:b:c",
			"role:-db",
			"app:web corp",
			"fd00::1",
			"2001:db8::/32",
			"",
		]) {
			expect(labelMeant(name)).toBeNull();
		}
	});

	it("adds the hint to an unknown group's refusal only", () => {
		const unknown = {
			path: "peers[0]",
			rule: "address-group-unknown",
			message: "rule references an address group that does not exist (role:db)",
		};
		const other = { path: "peers[0]", rule: "cidr", message: "x" };
		expect(
			withLabelHint([unknown, other], { kind: "group", name: "role:db" }),
		).toEqual([
			{
				...unknown,
				message:
					"rule references an address group that does not exist (role:db). A label is written key=value: role=db.",
			},
			other,
		]);
		const plain = [unknown];
		expect(withLabelHint(plain, { kind: "group", name: "corp" })).toBe(plain);
		expect(withLabelHint(plain, null)).toBe(plain);
		expect(withLabelHint(plain, { kind: "service", name: "role:db" })).toBe(
			plain,
		);
		expect(withLabelHint(undefined, { kind: "group", name: "role:db" })).toBe(
			undefined,
		);
	});
});

describe("the dry run", () => {
	const api = rule({ description: "api-to-checkout" });
	const scrape = rule({ description: "metrics-scrape", enabled: false });
	const checkout = ruleset("checkout-inbound", { app: ["checkout"] }, [
		api,
		scrape,
	]);
	const auth = ruleset("auth-inbound", { app: ["auth"] }, [rule()]);

	it("submits every ruleset as read, with the row's edit in place, at the state version read", () => {
		const d = draftOf(scrape, "t1");
		d.enabled = true;
		const plan = planDryRun([auth, checkout], "sv-1", {
			rulesetId: checkout.id ?? null,
			rule: d,
		});
		expect(plan.body.state_version).toBe("sv-1");
		expect(plan.body.rulesets.map((r) => r.name)).toEqual([
			"auth-inbound",
			"checkout-inbound",
		]);
		const edited = plan.body.rulesets[1];
		expect(edited?.rules.map((r) => [r.id, r.enabled])).toEqual([
			[api.id, true],
			[scrape.id, true],
		]);
		// Versions and instants are not part of what is authored.
		expect(edited?.rules[0]).not.toHaveProperty("version");
		expect(edited).not.toHaveProperty("created_at");
		expect(plan.rulePrefix).toBe("rulesets[1].rules[1]");
		// The untouched ruleset goes as it was read.
		expect(plan.body.rulesets[0]?.rules[0]?.id).toBe(auth.rules[0]?.id);
	});

	it("saves a pending scope and row as exactly the set their dry run previews", () => {
		const scope = { app: ["checkout"], tier: ["api"] };
		for (const d of [
			Object.assign(draftOf(scrape, "t1"), { enabled: true }),
			Object.assign(draftOf(null, "t2"), {
				peers: [{ key: "p", value: { cidr: "10.9.9.0/24" } }],
			}),
		]) {
			const plan = planDryRun([auth, checkout], "sv-1", {
				rulesetId: checkout.id ?? null,
				ruleset: { scope },
				rule: d,
			});
			const saved = combinedSave(checkout, scope, d);
			const previewed = plan.body.rulesets[1];
			expect(saved.change.scope).toEqual(previewed?.scope);
			// The same rules in the same places; only the temporary id a dry
			// run gives a new rule is not written.
			expect(saved.change.rules).toEqual(
				previewed?.rules.map((r) => (r.id === d.tempId ? draftInput(d) : r)),
			);
			expect(`rulesets[1].rules[${saved.index}]`).toBe(plan.rulePrefix);
		}
	});

	it("appends a new rule under its temporary id, and applies a scope edit", () => {
		const d = draftOf(null, "temp-new");
		d.peers = [{ key: "p", value: { cidr: "10.40.0.0/16" } }];
		const plan = planDryRun([checkout], "sv-1", {
			rulesetId: checkout.id ?? null,
			ruleset: { scope: { app: ["checkout"], env: ["prod"] } },
			rule: d,
		});
		const rs = plan.body.rulesets[0];
		expect(rs?.scope).toEqual({ app: ["checkout"], env: ["prod"] });
		expect(rs?.rules.map((r) => r.id)).toEqual([api.id, scrape.id, "temp-new"]);
		expect(plan.rulePrefix).toBe("rulesets[0].rules[2]");
	});

	it("adds a ruleset not yet created at the end of the set", () => {
		const plan = planDryRun([checkout], "sv-1", {
			rulesetId: null,
			ruleset: { name: "ledger-inbound", scope: { app: ["ledger"] } },
		});
		expect(plan.body.rulesets[1]).toEqual({
			name: "ledger-inbound",
			description: undefined,
			enabled: true,
			scope: { app: ["ledger"] },
			rules: [],
		});
		expect(plan.rulesetPrefix).toBe("rulesets[1]");
		expect(plan.rulePrefix).toBeNull();
	});

	it("tells a stale result from one the editor has since overtaken", () => {
		const r = (state_version: string, stale: boolean): DryRunResult => ({
			state_version,
			stale,
			workloads: [],
		});
		expect(freshness(r("sv-1", false), "sv-1")).toBe("current");
		expect(freshness(r("sv-2", true), "sv-1")).toBe("stale");
		expect(freshness(r("sv-1", false), "sv-2")).toBe("overtaken");
	});

	it("names each delta by the rule it came from", () => {
		const d = draftOf(null, "temp-new");
		const label = ruleLabeler([checkout], d);
		const lines = deltaLines(
			{
				workload: wref("w1", "checkout-prod-01", {}),
				version: 42,
				mode: null,
				added: [
					{
						id: "temp-new/tcp",
						protocol: "tcp",
						ports: [{ start: 389, end: 389 }],
						peer_cidrs: ["10.40.0.0/16"],
						sets: [],
					},
				],
				removed: [
					{
						id: `${api.id}/tcp`,
						protocol: "tcp",
						ports: [{ start: 8443, end: 8443 }],
						peer_cidrs: ["10.0.0.1/32"],
						sets: [],
					},
				],
				changed: [
					{
						before: {
							id: `${scrape.id}/tcp`,
							protocol: "tcp",
							ports: [{ start: 9100, end: 9100 }],
							peer_cidrs: ["10.0.0.5/32", "10.0.0.6/32"],
							sets: [],
						},
						after: {
							id: `${scrape.id}/tcp`,
							protocol: "tcp",
							ports: [{ start: 9100, end: 9101 }],
							peer_cidrs: ["10.0.0.6/32", "10.0.0.7/32"],
							sets: [],
						},
					},
				],
			},
			label,
		);
		expect(lines).toEqual([
			{
				kind: "added",
				rule: "this rule",
				service: "tcp/389",
				peers: "10.40.0.0/16",
			},
			{
				kind: "removed",
				rule: "api-to-checkout",
				service: "tcp/8443",
				peers: "10.0.0.1/32",
			},
			{
				kind: "changed",
				rule: "metrics-scrape",
				service: "tcp/9100-9101",
				peers: "10.0.0.6/32, 10.0.0.7/32",
				detail: "tcp/9100 → tcp/9100-9101 · + 10.0.0.7/32 · − 10.0.0.5/32",
			},
		]);
	});
});

describe("definitions", () => {
	it("reads an entry in the input's form or the command line's", () => {
		expect(parseEntry("tcp/5432")).toEqual({
			entry: { protocol: "tcp", ports: ["5432"] },
		});
		expect(parseEntry(" TCP:6000-6010, 6012 ")).toEqual({
			entry: { protocol: "tcp", ports: ["6000-6010", "6012"] },
		});
		expect(parseEntry("udp")).toEqual({ entry: { protocol: "udp" } });
		expect(parseEntry("icmp")).toEqual({ entry: { protocol: "icmp" } });
		// Ports are kept as typed: admission names what is wrong with them.
		expect(parseEntry("tcp/70000")).toEqual({
			entry: { protocol: "tcp", ports: ["70000"] },
		});
		// Either separator, the same entry: what is sent does not depend
		// on which was typed, and the console draws it as tcp/5432.
		expect(parseEntry("tcp:5432")).toEqual(parseEntry("tcp/5432"));
		expect(parseEntry("udp:53")).toEqual({
			entry: { protocol: "udp", ports: ["53"] },
		});
		const colon = parseEntry("tcp:5432");
		expect("entry" in colon && entryText(colon.entry)).toBe("tcp/5432");
		// A protocol alone is every port; a separator says ports follow,
		// so one with nothing after it is refused, naming both fixes.
		expect(parseEntry("tcp")).toEqual({ entry: { protocol: "tcp" } });
		for (const t of ["tcp:", "tcp/", " tcp: ", "tcp/ "]) {
			expect(parseEntry(t)).toEqual({
				error: `A slash or a colon is followed by ports: list them, as in tcp/5432, or write tcp alone for every port (${t.trim()}).`,
			});
		}
		for (const t of ["udp:", "udp/"]) {
			expect(parseEntry(t)).toEqual({
				error: `A slash or a colon is followed by ports: list them, as in udp/5432, or write udp alone for every port (${t}).`,
			});
		}
		expect(parseEntry("icmp:")).toEqual({
			error: "icmp has no ports: write it alone (icmp:).",
		});
		// An empty item is refused, never dropped.
		for (const t of [
			"tcp:5432,",
			"tcp:,5432",
			"tcp:5432,,6000",
			"tcp/5432, ,6000",
		]) {
			expect(parseEntry(t)).toEqual({
				error: `A port list has an empty item: remove the extra comma (${t}).`,
			});
		}
		// An empty protocol is no entry.
		for (const t of [":5432", "/5432", "", "  "]) {
			expect(parseEntry(t)).toHaveProperty("error");
		}
		// What is no entry in either form is refused, naming both forms.
		expect(parseEntry("sctp:5432")).toHaveProperty("error");
		expect(parseEntry("5432/tcp")).toHaveProperty("error");
		expect(parseEntry("postgres")).toEqual({
			error:
				"An entry is a protocol with its ports after a slash or a colon: tcp/5432 or tcp:5432, udp/53, tcp/6000-6010, or icmp (postgres).",
		});
		// Whitespace is read where the control plane reads it: around the
		// text, between the protocol and the separator, and around each
		// port item (#242). Ports are sent trimmed, as before.
		for (const t of [
			"tcp :5432",
			"tcp/ 5432",
			"tcp : 5432 ",
			"\ttcp\u00a0:5432",
		]) {
			expect(parseEntry(t)).toEqual({
				entry: { protocol: "tcp", ports: ["5432"] },
			});
		}
		expect(parseEntry("udp : 53 , 5353")).toEqual({
			entry: { protocol: "udp", ports: ["53", "5353"] },
		});
		expect(parseEntry(" tcp ")).toEqual({ entry: { protocol: "tcp" } });
		// #239's refusals hold with whitespace present.
		for (const t of ["tcp :", "tcp / ", " tcp : "]) {
			expect(parseEntry(t)).toEqual({
				error: `A slash or a colon is followed by ports: list them, as in tcp/5432, or write tcp alone for every port (${t.trim()}).`,
			});
		}
		for (const t of ["tcp :5432, ", "tcp : , 5432"]) {
			expect(parseEntry(t)).toEqual({
				error: `A port list has an empty item: remove the extra comma (${t.trim()}).`,
			});
		}
		expect(parseEntry("icmp :")).toEqual({
			error: "icmp has no ports: write it alone (icmp :).",
		});
		for (const t of [" :5432", " / 5432"]) {
			expect(parseEntry(t)).toHaveProperty("error");
		}
		// The control plane's whitespace, no more: Unicode's White_Space,
		// not the byte order mark that String.prototype.trim also removes,
		// and never inside a protocol.
		expect(parseEntry("tcp\u0085:5432")).toEqual({
			entry: { protocol: "tcp", ports: ["5432"] },
		});
		expect(parseEntry("\ufefftcp:5432")).toHaveProperty("error");
		expect(parseEntry("t cp:5432")).toHaveProperty("error");
		// A definition's field holds entries separated by whitespace; the
		// whitespace inside one entry stays with it.
		expect(splitEntries("tcp : 5432, 6000 - 6010 udp/53  icmp")).toEqual([
			"tcp:5432,6000-6010",
			"udp/53",
			"icmp",
		]);
		expect(splitEntries("tcp :5432").map(parseEntry)).toEqual([
			{ entry: { protocol: "tcp", ports: ["5432"] } },
		]);
		expect(splitEntries("tcp 5432")).toEqual(["tcp", "5432"]);
		expect(splitEntries("tcp :")).toEqual(["tcp:"]);
		expect(entryText({ protocol: "tcp", ports: ["5432", "6000-6010"] })).toBe(
			"tcp/5432,6000-6010",
		);
		expect(entryText({ protocol: "icmp" })).toBe("icmp");
		expect(splitList("10.0.0.0/8, 192.168.0.0/16\nfd00::/8")).toEqual([
			"10.0.0.0/8",
			"192.168.0.0/16",
			"fd00::/8",
		]);
	});

	it("lists the rules that reference a definition, by the id stored", () => {
		const a = rule({ services: [ssh.id], peers: [{ address_group: vpn.id }] });
		const b = rule({ services: ["other"] });
		const c = rule({ peers: [{ address_group: vpn.id }] });
		const one = ruleset("one", { app: ["a"] }, [a, b]);
		const two = ruleset("two", { app: ["b"] }, [c]);
		expect(
			referencesTo([one, two], "service", ssh.id).map((r) => r.rule.id),
		).toEqual([a.id]);
		expect(
			referencesTo([one, two], "group", vpn.id).map(
				(r) => `${r.ruleset.name}/${r.rule.id}`,
			),
		).toEqual([`one/${a.id}`, `two/${c.id}`]);
		expect(referencesTo([one, two], "service", "ssh")).toEqual([]);
	});

	it("offers to create what an unknown-reference finding names, and clears it once created", () => {
		const d = draftOf(null, "t");
		const draft = {
			...d,
			peers: [
				{ key: "p1", value: { address_group: "corp" } },
				{ key: "p2", value: { cidr: "10.0.0.0/33" } },
			],
			refs: [{ key: "r1", value: "postgres" }],
		};
		const missing = (path: string, rule: string) => ({
			path,
			rule,
			message: "",
		});
		const findings = attachFindings(draft, [
			missing("peers[0]", "address-group-unknown"),
			missing("peers[1]", "cidr"),
			missing("services[0]", "service-unknown"),
		]);
		expect(unknownOf(findings.elements.r1, { ref: "postgres" })).toEqual({
			kind: "service",
			name: "postgres",
		});
		expect(
			unknownOf(findings.elements.p1, { peer: { address_group: "corp" } }),
		).toEqual({ kind: "group", name: "corp" });
		expect(
			unknownOf(findings.elements.p2, { peer: { cidr: "10.0.0.0/33" } }),
		).toBeNull();

		const row = { draft, findings, refused: "the refused write" };
		const after = defined(row, { kind: "service", name: "postgres" });
		expect(after.refused).toBeNull();
		expect(after.findings.elements.r1).toBeUndefined();
		expect(Object.keys(after.findings.elements).sort()).toEqual(["p1", "p2"]);
		expect(after.draft.refs[0]?.value).toBe("postgres");

		// Created under another name, the row names the one created.
		const renamed = defined(row, { kind: "group", name: "corp" }, "corp-net");
		expect(renamed.draft.peers[0]?.value).toEqual({
			address_group: "corp-net",
		});
		expect(renamed.findings.elements.p1).toBeUndefined();
		expect(renamed.findings.elements.r1).toHaveLength(1);
	});
});
