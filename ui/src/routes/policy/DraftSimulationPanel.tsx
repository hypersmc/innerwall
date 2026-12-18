import { useState } from "react";
import { simulateDrafts, type DraftSimulation } from "@/api/templates";
import type { Workload } from "@/api/schema";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { asProblem } from "@/lib/resource";

type Outcome = DraftSimulation["results"][number]["outcome"];
const labels: Record<Outcome, string> = { allow: "Proposed allow", block: "Proposed block", conflict: "Conflict", no_proposal: "No proposal" };
const colors: Record<Outcome, string> = { allow: "text-primary", block: "text-status-critical-fg", conflict: "text-status-warn-fg", no_proposal: "text-tertiary" };
const control = "rounded-control border border-overlay bg-canvas p-2";

export function DraftSimulationPanel({ workloads }: { workloads: Workload[] }) {
	const [workload, setWorkload] = useState(workloads[0]?.id ?? "");
	const [direction, setDirection] = useState<"inbound" | "outbound">("inbound");
	const [days, setDays] = useState("14");
	const [service, setService] = useState("");
	const [remote, setRemote] = useState("");
	const [inboundDefault, setInboundDefault] = useState<"allow" | "block">("block");
	const [outboundDefault, setOutboundDefault] = useState<"allow" | "block">("allow");
	const [result, setResult] = useState<DraftSimulation | null>(null);
	const [busy, setBusy] = useState(false);
	const [error, setError] = useState("");
	const [filter, setFilter] = useState<Outcome | "all">("all");
	const run = async () => {
		setBusy(true);
		setResult(null);
		setError("");
		setFilter("all");
		const to = new Date();
		const from = new Date(to.getTime() - Number(days) * 86400000);
		try {
			setResult(await simulateDrafts({ workload, direction, from: from.toISOString(), to: to.toISOString(), service: service.trim() || undefined, remote_address: remote.trim() || undefined, inbound_default: inboundDefault, outbound_default: outboundDefault }));
		} catch (err) {
			setError(asProblem(err).message);
		} finally {
			setBusy(false);
		}
	};
	const outcomes = new Map(result?.results.map(r => [r.flow_id, r.outcome]));
	const decisions = new Map(result?.results.map(r => [r.flow_id, r.decision]));
	const futureCounts = { allow: 0, block: 0, conflict: 0, unknown: 0 };
	for (const r of result?.results ?? []) futureCounts[r.decision?.future ?? "unknown"]++;
	const counts = { allow: 0, block: 0, conflict: 0, no_proposal: 0 };
	for (const r of result?.results ?? []) counts[r.outcome]++;
	const conflicts = result?.groups.filter(g => g.outcome === "conflict") ?? [];
	const rows = result?.page.flows.filter(f => filter === "all" || outcomes.get(f.id) === filter) ?? [];
	return <article className="flex flex-col gap-3 rounded-panel border border-overlay bg-card p-4">
		<div><h2 className="type-dense-strong">Flow proposal simulation</h2><p className="type-dense text-secondary">Compare desired inbound rules with a hypothetical policy for new connections. Nothing is published or installed.</p></div>
		<form onSubmit={e => { e.preventDefault(); if (!busy && workload) void run(); }}>
			<fieldset disabled={busy} className="flex flex-wrap items-end gap-3">
				<label className="flex flex-col gap-1">Workload<select className={control} value={workload} onChange={e => { setWorkload(e.target.value); setResult(null); }}>
					<option value="">Select workload</option>{workloads.map(w => <option key={w.id} value={w.id}>{w.hostname}</option>)}
				</select></label>
				<label className="flex flex-col gap-1">Direction<select className={control} value={direction} onChange={e => { setDirection(e.target.value === "outbound" ? "outbound" : "inbound"); setResult(null); }}><option value="inbound">Inbound · Attack Surface</option><option value="outbound">Outbound · Blast Radius</option></select></label>
				<label className="flex flex-col gap-1">Range<select className={control} value={days} onChange={e => { setDays(e.target.value); setResult(null); }}><option value="1">24 hours</option><option value="7">7 days</option><option value="14">14 days</option></select></label>
				<label className="flex flex-col gap-1">Service (optional)<Input value={service} placeholder="udp/443" onChange={e => { setService(e.target.value); setResult(null); }} /></label>
				<label className="flex flex-col gap-1">{direction === "inbound" ? "Remote source IP" : "Remote destination IP"}<Input value={remote} placeholder="192.0.2.10" onChange={e => { setRemote(e.target.value); setResult(null); }} /></label>
				<label className="flex flex-col gap-1">Inbound default<select className={control} value={inboundDefault} onChange={e => { setInboundDefault(e.target.value === "allow" ? "allow" : "block"); setResult(null); }}><option value="block">Block unmatched</option><option value="allow">Allow unmatched</option></select></label>
				<label className="flex flex-col gap-1">Outbound default<select className={control} value={outboundDefault} onChange={e => { setOutboundDefault(e.target.value === "block" ? "block" : "allow"); setResult(null); }}><option value="allow">Allow unmatched</option><option value="block">Block unmatched</option></select></label>
				<Button type="submit" disabled={!workload || busy || (!!remote.trim() && !service.trim())}>{busy ? "Simulating…" : "Run simulation"}</Button>
			</fieldset>
		</form>
		{error ? <p role="alert" className="text-status-critical-fg">{error}</p> : null}
		{result ? <>
			<p className="type-caption text-tertiary">{result.page.flows.length} recorded flow windows · {new Date(result.page.from).toLocaleString()} – {new Date(result.page.to).toLocaleString()}. {result.page.next_cursor ? "Partial sample: older matching windows exist." : result.page.flows.length >= 500 ? "Sample limit reached; older matching windows may exist." : "End of returned windows."} Telemetry can be incomplete. These are historical windows, not firewall verdicts. Current desired is inbound allow-list membership, not installed state. Outbound current is unknown. Defaults apply only to this simulation.</p>
			{result.probe ? <section className="rounded-control border border-overlay p-4">
				<h3 className="type-dense-strong">Direct connection test</h3>
				<p className="type-dense">{direction === "inbound" ? remote + " → " + workloads.find(w => w.id === workload)?.hostname : workloads.find(w => w.id === workload)?.hostname + " → " + remote} · {service.toUpperCase()}</p>
				<div className="grid grid-cols-2 gap-3 mt-2"><div><p className="type-caption text-tertiary">Current desired (allow-list)</p><p className="font-medium">{result.probe.current} · mode {result.probe.current_mode}</p></div><div><p className="type-caption text-tertiary">Future decision</p><p className={result.probe.future === "block" ? "text-status-critical-fg" : result.probe.future === "conflict" ? "text-status-warn-fg" : "text-primary"}>{result.probe.future.toUpperCase()}</p><p className="type-caption">{result.probe.reason}</p></div></div>
				{result.probe.legacy_rule_ids.length ? <p className="type-caption text-secondary">Inherited matching rule IDs: {result.probe.legacy_rule_ids.join(", ")}</p> : null}
				<p className="type-caption text-tertiary">Works even without recorded traffic. No packets are sent; reachability and agent firewall are not tested.</p>
			</section> : null}
			<h3 className="type-dense-strong">Future policy decisions (sample)</h3>
			<div className="grid grid-cols-2 gap-2 lg:grid-cols-4">{(Object.keys(futureCounts) as (keyof typeof futureCounts)[]).map(o => <div key={o} className="rounded-control border border-overlay p-3"><span className={o === "block" ? "text-status-critical-fg" : o === "conflict" ? "text-status-warn-fg" : "text-primary"}>{o.toUpperCase()}</span><div className="text-xl">{futureCounts[o]}</div><span className="type-caption text-tertiary">flow windows</span></div>)}</div>
			<p className="type-caption text-tertiary">Opposing explicit proposals are unresolved; explicit block overrides inherited allows. An unmatched connection uses the chosen directional default.</p>
			<h3 className="type-dense-strong">Proposal matches (sample)</h3>
			<div className="grid grid-cols-2 gap-2 lg:grid-cols-4">
				{(Object.keys(labels) as Outcome[]).map(o => <button key={o} type="button" aria-pressed={filter === o} className="rounded-control border border-overlay p-3 text-left" onClick={() => setFilter(filter === o ? "all" : o)}><span className={colors[o]}>{labels[o]}</span><div className="text-xl">{counts[o]}</div><span className="type-caption text-tertiary">flow windows</span></button>)}
			</div>
			{conflicts.length > 0 ? <div role="alert" className="rounded-control border border-overlay p-3 text-status-warn-fg">{conflicts.length} conflicting proposal group(s). Opposing intents are unresolved; neither action wins. Conflicts are listed even without matching recorded traffic.</div> : null}
			<h3 className="type-dense-strong">Saved proposal groups ({result.groups.length})</h3>
			<p className="type-caption text-tertiary">All saved groups for this workload and direction, independent of filters. Exact duplicate conflicts are shown here; overlapping prefixes are evaluated for each connection.</p>
			{result.groups.length === 0 ? <p className="type-dense text-tertiary">No saved proposals for this scope.</p> : <div className="max-h-64 overflow-auto"><table aria-label="Saved proposal groups" className="w-full text-left type-dense"><thead><tr><th className="p-2">Remote address</th><th className="p-2">Service</th><th className="p-2">Outcome</th><th className="p-2">Templates</th></tr></thead><tbody>
				{result.groups.map(g => <tr key={JSON.stringify([g.direction, g.remote_cidr, g.protocol, g.port])} className="border-t border-overlay"><td className="p-2 type-mono-data">{g.remote_cidr}</td><td className="p-2">{g.protocol.toUpperCase()} {g.port || ""}</td><td className={"p-2 " + colors[g.outcome]}>{labels[g.outcome]}</td><td className="p-2">{g.matches.map(m => <div key={m.template_id + "/" + m.rule_id}>{m.template_name} · v{m.template_version} · {m.action}</div>)}</td></tr>)}
			</tbody></table></div>}
			<div className="flex items-center justify-between"><h3 className="type-dense-strong">Recorded traffic ({rows.length})</h3>{filter !== "all" ? <Button variant="secondary" onClick={() => setFilter("all")}>Clear filter</Button> : null}</div>
			{rows.length === 0 ? <p className="type-dense text-tertiary">No recorded windows in this sample/filter.</p> : <div className="max-h-96 overflow-auto"><table aria-label="Simulated traffic" className="w-full text-left type-dense"><thead><tr><th className="p-2">Remote address</th><th className="p-2">Service</th><th className="p-2">Connections</th><th className="p-2">Recorded verdict</th><th className="p-2">Proposal outcome</th><th className="p-2">Current desired</th><th className="p-2">Future decision</th></tr></thead><tbody>
				{rows.map(f => { const o = outcomes.get(f.id); return <tr key={f.id} className="border-t border-overlay"><td className="p-2 type-mono-data">{f.direction === "inbound" ? f.src_address : f.dst_address}</td><td className="p-2">{f.service.protocol.toUpperCase()} {f.service.port || ""}</td><td className="p-2">{f.connection_count}</td><td className="p-2">{f.verdict}</td><td className={"p-2 " + (o ? colors[o] : "text-tertiary")}>{o ? labels[o] : "Unknown"}</td><td className="p-2">{decisions.get(f.id)?.current ?? "unknown"}</td><td className="p-2">{decisions.get(f.id)?.future ?? "unknown"}<div className="type-caption text-tertiary">{decisions.get(f.id)?.reason}</div></td></tr>; })}
			</tbody></table></div>}
		</> : null}
	</article>;
}
