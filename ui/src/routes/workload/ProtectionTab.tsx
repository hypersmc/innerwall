import { useState } from "react";
import { Link } from "react-router";
import type { RenderedPolicy, Workload } from "@/api/schema";
import { previewTemplates, type TemplatePreview } from "@/api/templates";
import { LoadingRow, ProblemNotice } from "@/components/Problem";
import { Button } from "@/components/ui/button";
import { activationLabel, countsText, reconciliationText, revision, setPeersText, shortId } from "@/lib/effective";
import { asProblem, type Resource, useWrite } from "@/lib/resource";

const card = "flex flex-col gap-3 rounded-panel border border-overlay bg-card p-4";
const hint = "type-caption text-tertiary";
const rows = "grid grid-cols-[minmax(120px,1fr)_minmax(0,2fr)] gap-x-3 gap-y-2 type-dense";

function Stamp({ value }: { value: string | null }) {
	return value ? <time dateTime={value} className="type-mono-sm">{value}</time> : <span>Not reported</span>;
}

// This tab deliberately has no mode or enforcement writes. The workload
// read is the source of agent evidence; rendered-policy is desired only.
export function ProtectionTab({ w, policy, onRefresh }: {
	w: Workload;
	policy: Resource<RenderedPolicy>;
	onRefresh: () => void;
}) {
	const d = w.sync.inbound.desired;
	const e = w.sync.inbound.effective;
	const r = w.sync.inbound.reconciliation;
	const windows = [w.os?.family, w.os?.name].some(v => v?.toLowerCase().includes("windows"));
	const historical = w.lifecycle === "retired" || w.sync.state === "offline";
	const table = w.health.owned_table.state;
	return (
		<div className="min-h-0 flex-1 overflow-auto px-8 pt-5 pb-6">
			<div className="flex flex-col gap-4">
				<div className="flex flex-wrap items-center justify-between gap-3">
					<h2 className="text-xl text-primary">Protection</h2>
					<Button variant="secondary" onClick={onRefresh}>Refresh agent and desired state</Button>
				</div>
				<p className={hint}>Inbound policy evidence. Desired configuration, held revision, effective report and reconciliation are separate. No enforcement changes are made here.</p>
				{windows ? <p role="status" className="rounded-panel border border-overlay p-3 type-dense">Windows enforcement is not supported in this release. Inventory and traffic visibility are not proof of firewall protection.</p> : null}
				{historical ? <p role="status" className="rounded-panel border border-overlay p-3 type-dense text-status-warn-fg">Historical agent evidence: {w.lifecycle === "retired" ? "workload retired" : "control channel offline"}. Current host state is not verified.</p> : null}
				{table === "absent" ? <p role="alert" className="rounded-panel border border-overlay p-3 type-dense text-status-warn-fg">Owned firewall table reported absent. Do not treat the last effective revision as active protection.</p> : null}
				{w.sync.refusal ? <p role="alert" className="type-dense text-status-warn-fg">Policy refused: {w.sync.refusal.kind}{w.sync.error ? ` — ${w.sync.error}` : ""}</p> : null}
				<FuturePolicy w={w} />
				<div className="grid gap-3 xl:grid-cols-2">
					<section aria-label="Desired policy state" className={card}>
						<h3 className="type-card-title text-primary">Desired Policy</h3>
						<dl className={rows}>
							<dt>Desired revision</dt><dd>{d ? revision(d.revision) : "Not rendered"}</dd>
							<dt>Desired mode</dt><dd>{d?.mode ?? "Not rendered"}</dd>
							<dt>Rendered at</dt><dd><Stamp value={d?.rendered_at ?? null} /></dd>
							<dt>Desired rules</dt><dd>{policy.status === "ready" ? policy.data.rules.length : "Unknown"}</dd>
						</dl>
						{policy.status === "loading" ? <LoadingRow what="desired policy" /> : policy.status === "error" ? <ProblemNotice what="desired policy" error={policy.error} onRetry={onRefresh} /> : null}
						{policy.status === "ready" && (policy.data.version !== (d?.revision ?? 0) || (d && policy.data.mode !== d.mode)) ? <p role="status" className="type-dense text-status-warn-fg">Desired reads disagree. Refresh before comparing revisions.</p> : null}
						<Link to={`/workloads/${encodeURIComponent(w.id)}/policy`} className="link self-start">View desired rules</Link>
					</section>
					<section aria-label="Agent-held and installation evidence" className={card}>
						<h3 className="type-card-title text-primary">Agent-held &amp; Installed Evidence</h3>
						<dl className={rows}>
							<dt>Held revision</dt><dd>{e ? revision(e.held_revision) : "Not reported"}</dd>
							<dt>Owned firewall table</dt><dd>{table}</dd>
							<dt>Control channel</dt><dd>{w.sync.state}</dd>
							<dt>Agent version</dt><dd>{w.agent?.version || "Not reported"}</dd>
							<dt>Advertised capabilities</dt><dd>{w.agent?.capabilities.join(", ") || "Not reported"}</dd>
							<dt>Last contact</dt><dd><Stamp value={w.health.last_seen_at} /></dd>
						</dl>
						<p className={hint}>Held means persisted by the agent, not necessarily installed. Table presence is last reported evidence, not proof that all desired rules are installed. Advertised capabilities are informational, not an enforcement guarantee.</p>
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
						<h3 className="type-card-title text-primary">Effective Policy</h3>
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
					<section aria-label="Connection reconciliation" className={card}>
						<h3 className="type-card-title text-primary">Reconciliation</h3>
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
				</div>
				<section aria-label="Outbound protection support" className={card}>
					<h3 className="type-card-title text-primary">Outbound Policy</h3>
					<p className="type-dense text-secondary">Outbound enforcement is not supported in this release. Outbound flow observations do not establish enforced limits.</p>
					<Link className="link self-start" to={`/workloads/${encodeURIComponent(w.id)}/outbound`}>View outbound flows</Link>
				</section>
			</div>
		</div>
	);
}

function FuturePolicy({ w }: { w: Workload }) {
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
	return (
		<section aria-label="Future policy preview" className={card}>
			<div className="flex flex-wrap items-center justify-between gap-2">
				<h3 className="type-card-title text-primary">Future Policy</h3>
				<Button variant="secondary" disabled={busy} onClick={() => void run()}>{busy ? "Rendering…" : preview ? "Refresh draft preview" : "Preview saved drafts"}</Button>
			</div>
			<p className={hint}>Hypothetical inbound rules for this workload from saved template assignments. Not published or installed.</p>
			{error ? <p role="alert" className="type-dense text-status-warn-fg">{error}. Previous preview is not verified.</p> : null}
			{preview ? <>
				{preview.diff.stale ? <p role="status" className="type-dense text-status-warn-fg">Previous draft preview was stale; recomputed from the latest snapshot.</p> : null}
				<p className={`${hint} break-all`}>Snapshot {preview.diff.state_version}</p>
				{future ? <p className="type-dense">{future.rules.length} hypothetical inbound rules · {future.mode}</p> : <p className="type-dense text-secondary">No active saved draft assignments.</p>}
				{diff ? <p className="type-dense">Compared with desired: {diff.added.length} added · {diff.changed.length} changed · {diff.removed.length} removed</p> : <p className="type-dense text-secondary">No desired policy changes for this workload.</p>}
			</> : null}
			<Link className="link self-start" to="/policy/templates">View templates and complete deployment preview</Link>
		</section>
	);
}
