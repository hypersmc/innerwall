import { usePermissions } from "@/auth/permissions";
import { useEffect, useMemo, useState } from "react";
import { Link } from "react-router";
import type { ProblemError } from "@/api/client";
import { getRollup, listFlows } from "@/api/fleet";
import { listServices, putRule } from "@/api/policy";
import {
	type AddressGroup,
	type Entry,
	type FlowsPage,
	type Peer,
	ProblemType,
	type RollupGroup,
	type Rule,
	type Ruleset,
} from "@/api/schema";
import { Eyebrow, VerdictPill } from "@/components/fleet/status";
import { Icon } from "@/components/Icon";
import { LoadingRow, ProblemNotice } from "@/components/Problem";
import { SeverityNote, StatusGlyph } from "@/components/StatusGlyph";
import { Button } from "@/components/ui/button";
import { count, shortId, since } from "@/lib/format";
import { asProblem, useResource, useWrite } from "@/lib/resource";
import { cn } from "@/lib/utils";
import { peerKey } from "../map/model";
import { peerName } from "../map/names";
import { type PairContext, pairLink } from "../policy/link";
import { rowLimit } from "./data";
import { type ReviewRow, scopeRequirements, scopeText } from "./model";

const inert = "Address groups have no screen in this version";

// ReviewDrawer is one row expanded: what it is, the rule that admitted
// it or the fact that none did, the disabled rules of the ruleset an
// operator may enable, and the workload pairs behind it, each opening
// its stored windows.
export function ReviewDrawer({
	row,
	ruleset,
	rulesets,
	addressGroups,
	from,
	to,
	onClose,
	onChanged,
}: {
	row: ReviewRow;
	ruleset: Ruleset;
	rulesets: Ruleset[];
	addressGroups: AddressGroup[];
	from: string;
	to: string;
	onClose: () => void;
	onChanged: () => void;
}) {
	const scope = useMemo(() => scopeRequirements(ruleset.scope), [ruleset]);
	const keys = useMemo(() => new Set(row.members.map((m) => m.key)), [row]);
	// The pairs behind the row: the source-by-destination rollup of the
	// scope under the row's decision, on the row's service, restricted to
	// the row's peers.
	const { resource: pairs, reload } = useResource(
		() =>
			getRollup({
				group_by: "src,dst",
				verdict: row.verdict,
				service: row.service,
				label: scope,
				from,
				to,
				limit: rowLimit,
			}).then((r) => ({
				truncated: r.truncated,
				groups: r.groups.filter(
					(g) => g.keys.src && keys.has(peerKey(g.keys.src)),
				),
			})),
		[row.id, from, to],
	);
	const exact =
		pairs.status === "ready" && !pairs.data.truncated
			? new Set(pairs.data.groups.map((g) => g.keys.dst?.id)).size
			: null;
	// An allowed row's windows name the rules that admitted it; the link
	// points at one, in the ruleset under review when it holds one.
	const [admitting, setAdmitting] = useState<Found[]>([]);
	const pointed =
		admitting.find((f) => f.rule && f.ruleset?.id === ruleset.id) ??
		admitting.find((f) => f.rule && f.ruleset);
	const pair: PairContext = {
		via: "review",
		peers: rowPeers(row),
		services: [row.service],
		rule: pointed?.id ?? null,
	};
	const link = pairLink(
		{ ruleset: pointed?.ruleset?.name ?? ruleset.name },
		pair,
	);

	return (
		<aside
			aria-label="Pair detail"
			className="mb-6 flex max-h-full w-[360px] shrink-0 flex-col self-start overflow-hidden rounded-panel border border-overlay bg-card"
		>
			<div className="flex flex-col gap-2 border-b border-hairline px-5 pt-5 pb-[18px]">
				<div className="flex items-center gap-2">
					<VerdictPill verdict={row.verdict} variant="tinted" />
					<Button
						variant="ghost"
						size="sm"
						aria-label="Close"
						onClick={onClose}
						className="ml-auto size-6 px-0 text-tertiary"
					>
						<Icon name="x" />
					</Button>
				</div>
				<h2 className="type-dialog-title break-words">
					{row.peer.full ?? row.peer.title}{" "}
					<span className="text-tertiary" aria-hidden="true">
						→
					</span>
					<span className="sr-only">on</span> {row.service}
				</h2>
				<p className="type-dense text-secondary" data-testid="explain">
					{explain(row, exact)}
				</p>
				<div className="mt-1 flex flex-wrap gap-2">
					{row.peer.kind === "address" ? (
						<InertAction label="Add to an address group" />
					) : null}
					<Button variant="secondary" size="sm" asChild>
						<Link to={link}>Open in policy editor</Link>
					</Button>
				</div>
			</div>
			<div className="min-h-0 flex-1 overflow-auto">
				<RuleSection
					row={row}
					ruleset={ruleset}
					rulesets={rulesets}
					addressGroups={addressGroups}
					scope={scope}
					keys={keys}
					from={from}
					to={to}
					onChanged={onChanged}
					onFound={setAdmitting}
				/>
				<div className="px-5 pt-[18px] pb-2">
					<Eyebrow>
						Flows ·{" "}
						<span className="font-mono">
							{pairs.status === "ready" ? pairs.data.groups.length : "…"}
						</span>{" "}
						{pairs.status === "ready" && pairs.data.groups.length === 1
							? "pair"
							: "pairs"}
					</Eyebrow>
				</div>
				<div className="px-5 pb-5">
					{pairs.status === "loading" ? (
						<LoadingRow what="the pairs" />
					) : pairs.status === "error" ? (
						<ProblemNotice
							what="the pairs"
							error={pairs.error}
							onRetry={reload}
						/>
					) : (
						<Pairs groups={pairs.data.groups} row={row} from={from} to={to} />
					)}
				</div>
			</div>
		</aside>
	);
}

function hostBits(addr: string): string {
	return addr.includes(":") ? "128" : "32";
}

// rowPeers is a row's peer as a rule names it: the peer workloads' label
// set, the address group, or the address itself; none for a peer no
// rule can name.
export function rowPeers(row: ReviewRow): Peer[] {
	switch (row.peer.kind) {
		case "workloads":
			return [
				{
					workloads: Object.fromEntries(
						Object.entries(row.peer.labels).map(([k, v]) => [k, [v]]),
					),
				},
			];
		case "group":
			return row.peer.addressGroupId
				? [{ address_group: row.peer.addressGroupId }]
				: [];
		case "address":
			return [{ cidr: `${row.peer.title}/${hostBits(row.peer.title)}` }];
		default:
			return [];
	}
}

function InertAction({ label }: { label: string }) {
	return (
		<Button
			variant="secondary"
			size="sm"
			aria-disabled="true"
			title={inert}
			onClick={(ev) => ev.preventDefault()}
		>
			{label}
		</Button>
	);
}

// explain says what the row is in a sentence, from its facts alone.
export function explain(row: ReviewRow, exact: number | null): string {
	const who =
		row.peer.kind === "workloads" || row.peer.kind === "unlabeled"
			? `${row.members.length === 1 ? "the workload" : `the ${row.members.length} workloads`} ${row.peer.kind === "unlabeled" ? "with no labels" : `labeled ${row.peer.full ?? row.peer.title}`}`
			: row.peer.kind === "group"
				? `address group ${row.peer.title}`
				: row.peer.kind === "address"
					? `${row.peer.title}, which no workload has and no address group contains`
					: `the unrecognized stored peer ${row.peer.title}`;
	const n = exact ?? row.workloads;
	const reach = `${n}${exact === null && !row.workloadsExact ? " or more" : ""} ${n === 1 ? "workload" : "workloads"} in scope`;
	return row.verdict === "would_block"
		? `Traffic from ${who} to ${row.service} matched no enabled rule, so enforcing this scope would drop it. It reached ${reach}, last ${since(row.lastSeen)} ago.`
		: `Traffic from ${who} to ${row.service} matched an enabled rule; enforcing leaves it flowing. It reached ${reach}, last ${since(row.lastSeen)} ago.`;
}

// --- the rule ----------------------------------------------------------------

function RuleSection({
	row,
	ruleset,
	rulesets,
	addressGroups,
	scope,
	keys,
	from,
	to,
	onChanged,
	onFound,
}: {
	row: ReviewRow;
	ruleset: Ruleset;
	rulesets: Ruleset[];
	addressGroups: AddressGroup[];
	scope: string[];
	keys: ReadonlySet<string>;
	from: string;
	to: string;
	onChanged: () => void;
	onFound: (found: Found[]) => void;
}) {
	return (
		<div className="flex flex-col gap-2.5 border-b border-hairline px-5 py-[18px]">
			<Eyebrow>Rule</Eyebrow>
			{row.verdict === "allowed" ? (
				<MatchedRules
					row={row}
					rulesets={rulesets}
					scope={scope}
					keys={keys}
					from={from}
					to={to}
					onFound={onFound}
				/>
			) : (
				<>
					<p className="type-dense text-secondary" data-testid="rule-statement">
						No enabled rule matched: nothing in the policy these workloads run
						admits this peer on {row.service}.
					</p>
					<Candidates
						ruleset={ruleset}
						addressGroups={addressGroups}
						onChanged={onChanged}
					/>
				</>
			)}
		</div>
	);
}

// MatchedRules names the rules that admitted an allowed row's traffic:
// the rule-by-peer rollup on the row's service, restricted to its peers,
// resolved to the authored rules the listing holds.
// Found is an authored rule a row's windows name, with the ruleset that
// holds it; both null when the listing no longer holds the rule.
export interface Found {
	id: string;
	rule: Rule | null;
	ruleset: Ruleset | null;
}

function MatchedRules({
	row,
	rulesets,
	scope,
	keys,
	from,
	to,
	onFound,
}: {
	row: ReviewRow;
	rulesets: Ruleset[];
	scope: string[];
	keys: ReadonlySet<string>;
	from: string;
	to: string;
	onFound: (found: Found[]) => void;
}) {
	const { resource, reload } = useResource(
		() =>
			getRollup({
				group_by: "rule,peer",
				verdict: "allowed",
				service: row.service,
				label: scope,
				from,
				to,
				limit: rowLimit,
			}),
		[row.id, from, to],
	);
	const found = useMemo<Found[]>(() => {
		if (resource.status !== "ready") return [];
		const authored = new Set<string>();
		for (const g of resource.data.groups) {
			if (g.keys.peer && keys.has(peerKey(g.keys.peer)) && g.keys.rule) {
				authored.add(g.keys.rule.authored_rule_id ?? g.keys.rule.id);
			}
		}
		return [...authored].map((id) => {
			for (const rs of rulesets) {
				const rule = rs.rules.find((r) => r.id === id);
				if (rule) return { id, rule, ruleset: rs };
			}
			return { id, rule: null, ruleset: null };
		});
	}, [resource, keys, rulesets]);
	useEffect(() => onFound(found), [found, onFound]);
	if (resource.status === "loading") return <LoadingRow what="the rule" />;
	if (resource.status === "error") {
		return (
			<ProblemNotice what="the rule" error={resource.error} onRetry={reload} />
		);
	}
	if (found.length === 0) {
		return (
			<p className="type-dense text-secondary">
				The windows name no rule this listing holds.
			</p>
		);
	}
	return (
		<ul className="flex flex-col gap-1 type-dense" data-testid="rule-statement">
			{found.map((f) => (
				<li key={f.id}>
					{f.rule && f.ruleset ? (
						<>
							Matched{" "}
							<span className="type-mono-data font-medium text-primary">
								{ruleName(f.rule)}
							</span>{" "}
							in <span className="type-mono-data">{f.ruleset.name}</span>
						</>
					) : (
						<>
							Matched rule{" "}
							<span className="type-mono-data">{shortId(f.id)}</span>, which no
							longer exists
						</>
					)}
				</li>
			))}
		</ul>
	);
}

export function ruleName(r: Rule): string {
	return r.description || shortId(r.id ?? "");
}

function entryText(e: Entry): string {
	const ports = e.ports ?? [];
	if (ports.length === 0)
		return e.protocol === "icmp" ? "icmp" : `${e.protocol} (every port)`;
	return ports.map((p) => `${e.protocol}/${p}`).join(", ");
}

type Outcome =
	| { rule: string; kind: "enabled" }
	| { rule: string; kind: "stale"; current?: string }
	| { rule: string; kind: "failed"; message: string };

// Candidates are the ruleset's disabled rules, offered to enable. The
// console does not decide whether one covers the row's traffic: that is
// the policy's own evaluation, which only rendering performs. Enabling
// is conditioned on the version the review read, so a rule changed since
// is refused with its current version and never overwritten.
function Candidates({
	ruleset,
	addressGroups,
	onChanged,
}: {
	ruleset: Ruleset;
	addressGroups: AddressGroup[];
	onChanged: () => void;
}) {
	const { canEdit } = usePermissions();
	const write = useWrite();
	const disabled = ruleset.rules.filter((r) => r.enabled === false);
	const { resource: services } = useResource(
		() =>
			disabled.length > 0 ? listServices() : Promise.resolve({ services: [] }),
		[disabled.length > 0],
	);
	const [busy, setBusy] = useState<string | null>(null);
	const [outcome, setOutcome] = useState<Outcome | null>(null);
	const groupName = (id: string) =>
		addressGroups.find((g) => g.id === id)?.name ??
		`address group ${shortId(id)}`;
	const serviceNameOf = (id: string) =>
		services.status === "ready"
			? (services.data.services.find((s) => s.id === id)?.name ?? shortId(id))
			: shortId(id);

	async function enable(rule: Rule) {
		if (!canEdit) return;
		const id = rule.id ?? "";
		setBusy(id);
		setOutcome(null);
		try {
			await write(() => putRule(ruleset.id ?? "", rule, { enabled: true }));
			setOutcome({ rule: ruleName(rule), kind: "enabled" });
			onChanged();
		} catch (err) {
			const p = err as ProblemError;
			setOutcome(
				p.type === ProblemType.preconditionFailed
					? {
							rule: ruleName(rule),
							kind: "stale",
							current: p.problem.current_version,
						}
					: {
							rule: ruleName(rule),
							kind: "failed",
							message:
								p.problem.errors?.map((f) => f.message).join(" ") ||
								p.problem.detail ||
								p.problem.title,
						},
			);
		} finally {
			setBusy(null);
		}
	}

	return (
		<div className="flex flex-col gap-2">
			{outcome?.kind === "enabled" ? (
				<p
					role="status"
					className="flex items-start gap-1.5 type-dense text-primary"
				>
					<StatusGlyph status="allowed" size="md" className="mt-[3px]" />
					<span className="min-w-0">
						Enabled <span className="type-mono-data">{outcome.rule}</span>. It
						takes effect as each workload in scope activates its next desired
						revision; stored windows keep the decision they were recorded with.
					</span>
				</p>
			) : outcome?.kind === "stale" ? (
				<div
					role="alert"
					className="flex flex-col gap-1.5 rounded-control bg-wash-selected px-3 py-2.5 type-dense"
				>
					<SeverityNote level="alert" prose className="font-medium">
						{outcome.rule} changed since this review read it
					</SeverityNote>
					<span className="text-secondary">
						The rule is now at version{" "}
						<span className="type-mono-data">
							{outcome.current ?? "unknown"}
						</span>
						{"; nothing was changed."} Reload to see the rule as it stands, then
						decide again.
					</span>
					<Button
						variant="secondary"
						size="sm"
						className="mt-1 self-start"
						onClick={() => {
							setOutcome(null);
							onChanged();
						}}
					>
						Reload
					</Button>
				</div>
			) : outcome?.kind === "failed" ? (
				<SeverityNote level="error" role="alert" prose className="type-dense">
					{outcome.message}
				</SeverityNote>
			) : null}
			{disabled.length === 0 ? (
				<p className="type-dense text-secondary">
					<span className="type-mono-data">{ruleset.name}</span> has no disabled
					rules.
				</p>
			) : (
				<>
					<p className="type-dense text-secondary">
						Disabled rules in{" "}
						<span className="type-mono-data">{ruleset.name}</span>. Whether one
						covers this traffic is for you to judge; enabling it renders a new
						version for the scope.
					</p>
					<ul className="flex flex-col gap-1.5" aria-label="Disabled rules">
						{disabled.map((r) => (
							<li
								key={r.id}
								className="flex items-start gap-2.5 rounded-control bg-wash-selected px-3 py-2.5"
							>
								<div className="flex min-w-0 flex-1 flex-col gap-0.5">
									<span className="type-mono-data font-medium text-primary">
										{ruleName(r)}
									</span>
									<span className="break-words type-mono-sm text-tertiary">
										{(r.peers ?? [])
											.map((p) =>
												p.workloads
													? scopeText(p.workloads)
													: p.address_group
														? groupName(p.address_group)
														: (p.cidr ?? ""),
											)
											.join(", ") || "no peers"}
										{" · "}
										{[
											...(r.services ?? []).map(serviceNameOf),
											...(r.entries ?? []).map(entryText),
										].join(", ")}
									</span>
								</div>
								<Button
									variant="secondary"
									size="sm"
									className="shrink-0"
									disabled={!canEdit || busy !== null}
									onClick={() => enable(r)}
								>
									{busy === r.id ? "Enabling…" : `Enable ${ruleName(r)}`}
								</Button>
							</li>
						))}
					</ul>
				</>
			)}
		</div>
	);
}

// --- the pairs ---------------------------------------------------------------

type PairGroup = RollupGroup;

function Pairs({
	groups,
	row,
	from,
	to,
}: {
	groups: PairGroup[];
	row: ReviewRow;
	from: string;
	to: string;
}) {
	const [open, setOpen] = useState<string | null>(null);
	if (groups.length === 0) {
		return <p className="type-dense text-secondary">No pairs in this range.</p>;
	}
	return (
		<div className="overflow-x-auto rounded-panel border border-overlay">
			<table className="w-full border-collapse">
				<caption className="sr-only">Workload pairs behind this row</caption>
				<thead>
					<tr className="h-row-header">
						<th className={pth}>Source</th>
						<th className={pth}>Destination</th>
						<th className={cn(pth, "text-right")}>Conns</th>
						<th className={cn(pth, "text-right")}>Last</th>
					</tr>
				</thead>
				<tbody className="type-mono-xs">
					{groups.map((g) => {
						const src = g.keys.src;
						const dst = g.keys.dst;
						if (!src || !dst) return null;
						const k = `${dst.id}|${peerKey(src)}`;
						const isOpen = open === k;
						return (
							<PairRow
								key={k}
								isOpen={isOpen}
								onToggle={() => setOpen(isOpen ? null : k)}
								cells={
									<>
										<td className={cn(ptd, "text-secondary")}>
											<button
												type="button"
												aria-expanded={isOpen}
												onClick={() => setOpen(isOpen ? null : k)}
												className="cursor-pointer text-left"
											>
												{peerName(src)}
											</button>
										</td>
										<td className={ptd}>
											<Link
												to={`/workloads/${dst.id}`}
												className="link"
												onClick={(ev) => ev.stopPropagation()}
											>
												{dst.hostname}
											</Link>
											<span className="text-tertiary">
												{row.service.includes("/")
													? `:${row.service.split("/")[1]}`
													: ""}
											</span>
										</td>
										<td className={cn(ptd, "text-right text-primary")}>
											{count(g.connection_count)}
										</td>
										<td className={cn(ptd, "text-right text-secondary")}>
											{since(g.last_seen)}
										</td>
									</>
								}
								windows={
									isOpen ? (
										<PairWindows
											workload={dst.id}
											peer={peerKey(src)}
											row={row}
											from={from}
											to={to}
										/>
									) : null
								}
							/>
						);
					})}
				</tbody>
			</table>
		</div>
	);
}

// The drawer's tables: the shared table pattern at the drawer's width.
const pth =
	"h-row-header whitespace-nowrap border-b border-hairline px-2 text-left type-meta-label text-tertiary first:pl-2.5 last:pr-2.5";
const ptd =
	"whitespace-nowrap border-t border-hairline px-2 py-2 first:pl-2.5 last:pr-2.5";

function PairRow({
	cells,
	windows,
	isOpen,
	onToggle,
}: {
	cells: React.ReactNode;
	windows: React.ReactNode;
	isOpen: boolean;
	onToggle: () => void;
}) {
	return (
		<>
			<tr
				onClick={onToggle}
				className={cn(
					"h-row-pitch cursor-pointer [&:first-child>td]:border-t-0",
					isOpen ? "bg-wash-selected" : "hover:bg-wash-hover",
				)}
			>
				{cells}
			</tr>
			{windows ? (
				<tr>
					<td colSpan={4} className="bg-card px-2.5 pt-1 pb-2.5">
						{windows}
					</td>
				</tr>
			) : null}
		</>
	);
}

// PairWindows is one pair's stored windows on the row's service under
// its decision, newest first, from GET /flows: each window's count and
// the process that listened, which no rollup carries.
function PairWindows({
	workload,
	peer,
	row,
	from,
	to,
}: {
	workload: string;
	peer: string;
	row: ReviewRow;
	from: string;
	to: string;
}) {
	const filter = useMemo(
		() => ({
			workload,
			peer,
			verdict: row.verdict,
			service: row.service,
			from,
			to,
		}),
		[workload, peer, row, from, to],
	);
	const { resource, reload } = useResource(() => listFlows(filter), [filter]);
	const [pages, setPages] = useState<FlowsPage[]>([]);
	const [more, setMore] = useState<{ loading: boolean; error?: string }>({
		loading: false,
	});
	useEffect(() => {
		if (resource.status === "ready") setPages([resource.data]);
	}, [resource]);
	const cursor = pages.at(-1)?.next_cursor ?? null;

	async function loadMore() {
		if (!cursor) return;
		setMore({ loading: true });
		try {
			const page = await listFlows(filter, cursor);
			setPages((p) => [...p, page]);
			setMore({ loading: false });
		} catch (err) {
			setMore({ loading: false, error: asProblem(err).message });
		}
	}

	if (resource.status === "loading") return <LoadingRow what="windows" />;
	if (resource.status === "error") {
		return (
			<ProblemNotice what="windows" error={resource.error} onRetry={reload} />
		);
	}
	const flows = pages.flatMap((p) => p.flows);
	return (
		<div className="flex flex-col gap-1.5 font-sans" data-testid="pair-windows">
			<table className="w-full border-collapse">
				<caption className="sr-only">Stored windows of this pair</caption>
				<thead>
					<tr>
						<th className="h-7 pr-2 text-left type-control text-tertiary">
							window
						</th>
						<th className="h-7 pr-2 text-left type-control text-tertiary">
							process
						</th>
						<th className="h-7 pl-2 text-right type-control text-tertiary">
							conns
						</th>
						<th className="h-7 pl-2 text-right type-control text-tertiary">
							last seen
						</th>
					</tr>
				</thead>
				<tbody className="type-mono-xs">
					{flows.map((f) => (
						<tr key={f.id} className="border-t border-hairline">
							<td className="py-1 pr-2 text-secondary">
								{since(f.window_end)} ago
							</td>
							<td className="py-1 pr-2">{f.process_name || "—"}</td>
							<td className="py-1 pl-2 text-right">
								{count(f.connection_count)}
							</td>
							<td className="py-1 pl-2 text-right text-secondary">
								{since(f.last_seen)}
							</td>
						</tr>
					))}
				</tbody>
			</table>
			{cursor ? (
				<button
					type="button"
					onClick={loadMore}
					disabled={more.loading}
					className="cursor-pointer self-start type-caption link"
				>
					{more.loading ? "Loading…" : "Load more windows"}
				</button>
			) : null}
			{more.error ? (
				<SeverityNote level="error" role="alert" className="type-caption">
					{more.error}
				</SeverityNote>
			) : null}
		</div>
	);
}
