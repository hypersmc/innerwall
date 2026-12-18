import { useState } from "react";
import { Link } from "react-router";
import { getRollup } from "@/api/fleet";
import type { EvidenceGaps, RenderedPolicy, Workload } from "@/api/schema";
import { previewTemplates, type TemplatePreview } from "@/api/templates";
import { ModePill } from "@/components/fleet/status";
import { Icon } from "@/components/Icon";
import { LoadingRow, ProblemNotice } from "@/components/Problem";
import { Button } from "@/components/ui/button";
import { activationLabel, countsText, reconciliationText, revision, setPeersText, shortId } from "@/lib/effective";
import { ago, count } from "@/lib/format";
import { asProblem, type Resource, useResource, useWrite } from "@/lib/resource";

import { AttackSurfaceEvidence, attackGroupLimit } from "./AttackSurface";

const card = "flex min-w-0 flex-col gap-3 rounded-panel border border-overlay bg-card p-5";
const hint = "type-caption text-tertiary";
const rows = "grid grid-cols-[minmax(0,1fr)_minmax(0,1fr)] items-baseline gap-x-3 gap-y-2 type-dense [&>dt]:text-tertiary [&>dd]:min-w-0 [&>dd]:break-words [&>dd]:text-right";

function Stamp({ value }: { value: string | null }) {
	return value ? <time dateTime={value} title={value} className="type-mono-sm">{ago(value)}</time> : <span>Not reported</span>;
}

// This tab deliberately has no mode or enforcement writes. The workload
// read is the source of agent evidence; rendered-policy is desired only.
export function ProtectionTab({ w, policy, inboundFlows, outboundFlows, rangeLabel, rangeFrom, gaps, onRefresh }: {
	w: Workload;
	policy: Resource<RenderedPolicy>;
	inboundFlows: number | null;
	outboundFlows: number | null;
	rangeLabel: string;
	rangeFrom: string;
	gaps: Resource<EvidenceGaps>;
	onRefresh: () => void;
}) {
	const { resource: attackEvidence, reload: reloadAttackEvidence } = useResource(
		() => getRollup({ group_by: "peer,service", direction: "inbound", workload: w.id, from: rangeFrom, limit: attackGroupLimit, order: "connections" }),
		[w.id, rangeFrom],
	);
	const d = w.sync.inbound.desired;
	const e = w.sync.inbound.effective;
	const r = w.sync.inbound.reconciliation;
	const windows = [w.os?.family, w.os?.name].some(v => v?.toLowerCase().includes("windows"));
	const historical = w.lifecycle === "retired" || w.sync.state === "offline";
	const table = w.health.owned_table.state;
	const [preview, setPreview] = useState<TemplatePreview | null>(null);
	const [busy, setBusy] = useState(false);
	const [error, setError] = useState("");
	const read = useWrite();
	const run = async () => {
		setBusy(true);
		setError("");
		try {
			setPreview(await read(() => previewTemplates(preview?.diff.state_version)));
		} catch (err) {
			setError(asProblem(err).message);
		} finally {
			setBusy(false);
		}
	};
	const future = preview?.future.find(p => p.workload.id === w.id);
	const diff = preview?.diff.workloads.find(p => p.workload.id === w.id);
	const desiredRules = policy.status === "ready" && d && policy.data.version === d.revision && policy.data.mode === d.mode ? policy.data.rules.length : null;
	return (
		<div className="min-h-0 flex-1 overflow-auto px-8 pt-6 pb-8 max-sm:px-4">
			<div className="mx-auto flex max-w-[1440px] flex-col gap-6">
				<div className="flex flex-wrap items-center justify-between gap-3">
					<div className="flex flex-col gap-1"><h2 className="type-page-title text-primary">Protection</h2><p className="type-dense text-secondary">Traffic exposure and policy status for {w.hostname || w.id}</p></div>
					<Button variant="secondary" onClick={() => { onRefresh(); reloadAttackEvidence(); }}>Refresh agent and desired state</Button>
				</div>
				<div className="grid items-start gap-4 lg:grid-cols-2">
					<section aria-label="Attack Surface" className={card}>
						<div className="flex flex-wrap items-start justify-between gap-3">
							<div className="flex items-center gap-3">
								<span className="flex size-10 items-center justify-center rounded-control border border-overlay bg-card"><Icon name="shield" className="size-5" /></span>
								<div><h3 className="type-section text-primary">Attack Surface</h3><p className={hint}>Inbound traffic</p></div>
							</div>
							{windows ? <span className="rounded-full border border-overlay px-2.5 py-1 type-control text-secondary">Visibility only</span> : <span className="flex items-center gap-1.5"><span className={hint}>Desired</span><ModePill mode={d?.mode ?? w.mode} /></span>}
						</div>
						<AttackSurfaceEvidence w={w} evidence={attackEvidence} gaps={gaps} current={desiredRules !== null && policy.status === "ready" ? policy.data.rules : null} proposed={future && !error && !busy && (!diff || diff.version === d?.revision) ? future.rules : null} onRetry={reloadAttackEvidence} />
						<div className="grid grid-cols-2 divide-x divide-hairline rounded-control border border-overlay">
							<Metric label="Recorded inbound flows" value={inboundFlows} />
							<Metric label="Listening services" value={w.listening_services.length} />
						</div>
						<p className={hint}>Flow records in the last {rangeLabel}; listening services are the last reported inventory. Neither measures reachable hosts.</p>
						<div className="flex flex-wrap items-center justify-between gap-2 rounded-control border border-overlay px-3 py-2 type-dense">
							<span className="text-secondary">Inbound policy rules</span>
							<span className="flex items-baseline gap-2 tabular-nums"><span className={hint}>Desired</span><strong className="text-primary">{desiredRules === null ? "—" : count(desiredRules)}</strong><span className="text-tertiary">/</span><span className={hint}>Draft snapshot</span><strong className="text-primary">{future && !error ? count(future.rules.length) : "—"}</strong></span>
						</div>
						<div className="flex flex-wrap gap-x-5 gap-y-2 border-t border-hairline pt-3 type-dense">
							<Link className="link" to={`/workloads/${encodeURIComponent(w.id)}/flows`}>Explore inbound flows</Link>
							<Link className="link" to={`/workloads/${encodeURIComponent(w.id)}/services`}>View listening services</Link>
						</div>
					</section>
					<section aria-label="Outbound protection support" className={card}>
						<div className="flex flex-wrap items-start justify-between gap-3">
							<div className="flex items-center gap-3">
								<span className="flex size-10 items-center justify-center rounded-control border border-overlay bg-card"><Icon name="network" className="size-5" /></span>
								<div><h3 className="type-section text-primary">Blast Radius</h3><p className={hint}>Outbound traffic</p></div>
							</div>
							<span className="rounded-full border border-overlay px-2.5 py-1 type-control text-secondary">Observation only</span>
						</div>
						<TrafficDiagram direction="outbound" />
						<div className="grid grid-cols-2 divide-x divide-hairline rounded-control border border-overlay">
							<Metric label="Recorded outbound flows" value={outboundFlows} />
							<Metric label="Potential reachability" value={null} />
						</div>
						<p className={hint}>Outbound enforcement is not supported in this release. Reachability analysis is not available; observations are not enforced limits.</p>
						<div className="rounded-control border border-overlay px-3 py-2 type-dense text-secondary">Outbound policy preview not available</div>
						<div className="border-t border-hairline pt-3 type-dense">
							<Link className="link" to={`/workloads/${encodeURIComponent(w.id)}/outbound`}>Explore outbound flows</Link>
						</div>
					</section>
				</div>
				{windows || historical || table === "absent" || w.sync.refusal ? <section aria-label="Protection notices" className="flex flex-col gap-2">
					{windows ? <div role="status" className="flex items-start gap-2 rounded-control border border-overlay p-3 type-dense text-secondary"><Icon name="info" className="mt-1" /><p>Windows enforcement is not supported in this release. Inventory and traffic visibility are not proof of firewall protection.</p></div> : null}
					{historical ? <p role="status" className="rounded-control border border-overlay p-3 type-dense text-status-warn-fg">Historical agent evidence: {w.lifecycle === "retired" ? "workload retired" : "control channel offline"}. Current host state is not verified.</p> : null}
					{table === "absent" ? <p role={windows ? "status" : "alert"} className={`rounded-control border border-overlay p-3 type-dense ${windows ? "text-secondary" : "text-status-warn-fg"}`}>Owned firewall table reported absent. {windows ? "Expected on the current Windows preview." : "Do not treat the last effective revision as active protection."}</p> : null}
					{w.sync.refusal ? <p role="alert" className="type-dense text-status-warn-fg">Policy refused: {w.sync.refusal.kind}{w.sync.error ? ` — ${w.sync.error}` : ""}</p> : null}
				</section> : null}
				<div className="flex flex-col gap-1">
					<h3 className="type-section text-primary">Policy Status</h3>
					<p className={hint}>Follow policy from saved draft to the last agent report. No enforcement changes are made here.</p>
				</div>
				<div className="grid gap-3 md:grid-cols-2 xl:grid-cols-4">
					<FuturePolicy preview={preview} busy={busy} error={error} future={future} diff={diff} run={run} />
					<section aria-label="Desired policy state" className={card}>
						<CardHeading label="Desired Policy" description="Controller configuration" icon="scroll-text" />
						<dl className={rows}>
							<dt>Desired revision</dt><dd>{d ? revision(d.revision) : "Not rendered"}</dd>
							<dt>Desired mode</dt><dd>{d?.mode ?? "Not rendered"}</dd>
							<dt>Rendered at</dt><dd><Stamp value={d?.rendered_at ?? null} /></dd>
							<dt>Desired rules</dt><dd>{desiredRules === null ? "Unknown" : count(desiredRules)}</dd>
						</dl>
						{policy.status === "loading" ? <LoadingRow what="desired policy" /> : policy.status === "error" ? <ProblemNotice what="desired policy" error={policy.error} onRetry={onRefresh} /> : null}
						{policy.status === "ready" && (policy.data.version !== (d?.revision ?? 0) || (d && policy.data.mode !== d.mode)) ? <p role="status" className="type-dense text-status-warn-fg">Desired reads disagree. Refresh before comparing revisions.</p> : null}
						<Link to={`/workloads/${encodeURIComponent(w.id)}/policy`} className="link self-start">View desired rules</Link>
					</section>
					<section aria-label="Agent-held and installation evidence" className={card}>
						<CardHeading label="Installed Evidence" description="Agent-held policy and firewall" icon="server" />
						<dl className={rows}>
							<dt>Held revision</dt><dd>{e ? revision(e.held_revision) : "Not reported"}</dd>
							<dt>Owned firewall table</dt><dd>{table}</dd>
							<dt>Control channel</dt><dd>{w.sync.state}</dd>
						</dl>
						<p className={hint}>Held means persisted by the agent, not necessarily installed. Table presence is not proof of complete rule installation.</p>
						{e && (e.sets_behind_floor.length > 0 || e.missing_segment_ids.length > 0) ? <div>
							<h4 className="type-dense-strong">Waiting for policy dependencies</h4>
							<ul className="flex flex-col gap-1 type-dense">
								{e.sets_behind_floor.map(set => <li key={set.set_id}>{setPeersText(set.peers)} · set {shortId(set.set_id)} · needs generation {set.floor}, holds {set.held_generation}</li>)}
								{e.missing_segment_ids.map(id => <li key={id}>Missing segment {shortId(id)}</li>)}
							</ul>
						</div> : null}
						<p className={hint}>The current API does not expose a complete installed rule or set-membership snapshot.</p>
					</section>
					<section aria-label="Effective policy report" className={card}>
						<CardHeading label="Effective Policy" description="Last agent report" icon="shield" />
						<dl className={rows}>
							<dt>Reported revision</dt><dd>{e ? revision(e.revision) : "Not reported"}</dd>
							<dt>Reported mode</dt><dd>{e?.mode ?? "Unknown"}</dd>
							<dt>Activation</dt><dd>{e ? activationLabel[e.activation] : "Unknown"}</dd>
							<dt>Reported at</dt><dd><Stamp value={e?.reported_at ?? null} /></dd>
							<dt>Activated at</dt><dd><Stamp value={e?.activated_at ?? null} /></dd>
						</dl>
						{e?.reason ? <p className="type-dense text-status-warn-fg">{e.reason}</p> : null}
						{e?.mode === "visibility" ? <p className={hint}>Visibility mode observes; it does not block unmatched traffic.</p> : e?.mode === "simulation" ? <p className={hint}>Simulation reports would-block decisions; it does not block unmatched traffic.</p> : null}
						<p className={hint}>Last agent report, not a live firewall query. Matching revisions alone do not prove rule or set convergence.</p>
					</section>
				</div>
				<div className="grid items-start gap-3 lg:grid-cols-2">
					<section aria-label="Connection reconciliation" className={card}>
						<CardHeading label="Reconciliation" description="Existing connections" icon="network" />
						{r ? <>
							<p className="type-dense">{reconciliationText(r)}</p>
							<dl className={rows}>
								<dt>Started</dt><dd><Stamp value={r.started_at} /></dd>
								<dt>Finished</dt><dd><Stamp value={r.finished_at} /></dd>
							</dl>
							{r.reason ? <p className="type-dense">{r.reason}</p> : null}
							{r.counts.length > 0 ? <p className="type-dense">{countsText(r.counts)}</p> : null}
						</> : <p className="type-dense text-secondary">No reconciliation reported.</p>}
						<p className={hint}>A completed pass targets matching connections; it does not confirm that all sessions ended.</p>
					</section>
					<section aria-label="Agent status" className={card}>
						<CardHeading label="Agent Status" description="Last reported capabilities and contact" icon="server" />
						<dl className={rows}>
							<dt>Agent version</dt><dd>{w.agent?.version || "Not reported"}</dd>
							<dt>Control channel</dt><dd>{w.sync.state}</dd>
							<dt>Last contact</dt><dd><Stamp value={w.health.last_seen_at} /></dd>
						</dl>
						<div className="border-t border-hairline pt-3">
							<p className="mb-2 type-caption text-secondary">Advertised capabilities</p>
							<div className="flex flex-wrap gap-1.5">
								{w.agent?.capabilities.length ? w.agent.capabilities.map(capability => <span key={capability} className="max-w-full break-all rounded-control border border-overlay px-2 py-1 type-mono-xs text-secondary">{capability}</span>) : <span className={hint}>Not reported</span>}
							</div>
						</div>
						<p className={hint}>Capabilities are informational, not an enforcement guarantee.</p>
					</section>
				</div>
			</div>
		</div>
	);
}

// A schematic of direction, not a topology or a count of peers. Until
// directional reachability is implemented, no edge denotes allow/block.
function TrafficDiagram({ direction }: { direction: "inbound" | "outbound" }) {
	const inbound = direction === "inbound";
	const ys = [24, 66, 108];
	const peerX = inbound ? 54 : 306;
	const hostX = inbound ? 276 : 28;
	const fromX = inbound ? 66 : 100;
	const toX = inbound ? 266 : 294;
	const tone = inbound ? "text-status-ok-fg" : "text-status-warn-fg";
	return (
		<figure aria-label={inbound ? "Inbound traffic diagram" : "Outbound traffic diagram"} className="flex flex-col items-center gap-1 py-2">
			<svg viewBox="0 0 360 132" className="h-[132px] w-full max-w-[390px] text-secondary" aria-hidden="true" focusable="false">
				<g stroke="currentColor" fill="none" strokeWidth="1.5">
					{ys.map(y => <circle key={y} cx={peerX} cy={y} r="11" />)}
					<rect x={hostX} y="39" width="56" height="54" rx="8" strokeWidth="2" className="text-primary" />
					{[53, 66, 79].map(y => <path key={y} d={`M${hostX + 11} ${y}h34`} strokeLinecap="round" />)}
				</g>
				<g className={tone} fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
					{ys.map(y => <path key={y} d={inbound ? `M${fromX} ${y}L${toX} 66` : `M${fromX} 66L${toX} ${y}`} strokeDasharray="5 6" />)}
					{inbound ? <path d="M253 59l13 7-13 7" /> : ys.map(y => <path key={y} d={`M${toX - 10} ${y - 5}l10 5-10 5`} />)}
				</g>
			</svg>
			<div className="flex w-full max-w-[390px] justify-between px-4 type-caption text-secondary">
				<span>{inbound ? "Inbound peers" : "Workload"}</span>
				<span>{inbound ? "Workload" : "Outbound destinations"}</span>
			</div>
			<figcaption className={`${hint} text-center`}>Schematic · direction only, not a peer count or verdict</figcaption>
		</figure>
	);
}

function Metric({ label, value }: { label: string; value: number | null }) {
	return <div className="min-w-0 px-4 py-4">
		<p className="type-caption text-secondary">{label}</p>
		<p className="mt-1 text-[28px] font-medium leading-9 tabular-nums text-primary">{value === null ? <span title="Not available" aria-label="Not available">—</span> : count(value)}</p>
	</div>;
}

function CardHeading({ label, description, icon }: { label: string; description: string; icon: "shield" | "server" | "scroll-text" | "network" | "clock" }) {
	return <div className="flex min-w-0 items-start gap-2 border-b border-hairline pb-3">
		<Icon name={icon} className="mt-1" />
		<div><h4 className="type-card-title text-primary">{label}</h4><p className={hint}>{description}</p></div>
	</div>;
}

function FuturePolicy({ preview, busy, error, future, diff, run }: {
	preview: TemplatePreview | null;
	busy: boolean;
	error: string;
	future: TemplatePreview["future"][number] | undefined;
	diff: TemplatePreview["diff"]["workloads"][number] | undefined;
	run: () => Promise<void>;
}) {
	return (
		<section aria-label="Future policy preview" className={card}>
			<CardHeading label="Future Policy" description="Saved template preview" icon="clock" />
			<p className={hint}>Hypothetical inbound rules for this workload from saved template assignments. Not published or installed.</p>
			{error ? <p role="alert" className="type-dense text-status-warn-fg">{error}. Previous preview is not verified.</p> : null}
			{preview ? <>
				{preview.diff.stale ? <p role="status" className="type-dense text-status-warn-fg">Previous draft preview was stale; recomputed from the latest snapshot.</p> : null}
				<p className={`${hint} truncate`} title={preview.diff.state_version}>Snapshot {preview.diff.state_version}</p>
				{future ? <p className="type-dense">{future.rules.length} hypothetical inbound rules · {future.mode}</p> : <p className="type-dense text-secondary">No active saved draft assignments.</p>}
				{diff ? <p className="type-dense">Compared with desired: {diff.added.length} added · {diff.changed.length} changed · {diff.removed.length} removed</p> : <p className="type-dense text-secondary">No desired policy changes for this workload.</p>}
			</> : null}
			<Button variant="secondary" disabled={busy} onClick={() => void run()}>{busy ? "Rendering…" : preview ? "Refresh draft preview" : "Preview saved drafts"}</Button>
			<Link className="link self-start" to="/policy/templates">View templates</Link>
		</section>
	);
}
