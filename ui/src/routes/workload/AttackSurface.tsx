import { useState } from "react";
import { Link } from "react-router";
import type { EvidenceGaps, PeerRef, RenderedRule, Rollup, RollupGroup, Workload } from "@/api/schema";
import { Icon } from "@/components/Icon";
import { LoadingRow, ProblemNotice } from "@/components/Problem";
import { Button } from "@/components/ui/button";
import { ago, count, stamp } from "@/lib/format";
import type { Resource } from "@/lib/resource";
import { FlowProposalButton } from "./FlowProposal";
import { usePermissions } from "@/auth/permissions";

export const directionalGroupLimit = 200;
type Service = NonNullable<RollupGroup["keys"]["service"]>;
type Rule = Pick<RenderedRule, "protocol" | "ports">;
type Peer = {
	key: string;
	label: string;
	kind: string;
	workloadId?: string;
	connections: number;
	rows: RollupGroup[];
};

// Peer keys are stored identities, not current IPs or individual hosts
// inside address groups. Unknown keys never merge with known identities.
function peerIdentity(peer: PeerRef | undefined): Pick<Peer, "key" | "label" | "kind" | "workloadId"> {
	if (peer?.workload_id) return { key: `workload:${peer.workload_id}`, label: peer.name || peer.workload_id, kind: "Workload", workloadId: peer.workload_id };
	if (peer?.address_group_id) return { key: `group:${peer.address_group_id}`, label: peer.name || peer.address_group_id, kind: "Address group" };
	if (peer?.address) return { key: `${peer.kind}:${peer.address}`, label: peer.address, kind: peer.kind === "address" ? "Address" : "Unresolved" };
	return { key: "unclassified", label: "Unresolved peer", kind: "Unknown" };
}

export function observedPeers(groups: RollupGroup[]): Peer[] {
	const peers = new Map<string, Peer>();
	for (const group of groups) {
		const identity = peerIdentity(group.keys.peer);
		const peer = peers.get(identity.key) ?? { ...identity, connections: 0, rows: [] };
		peer.connections += group.connection_count;
		peer.rows.push(group);
		peers.set(identity.key, peer);
	}
	return [...peers.values()].sort((a, b) => b.connections - a.connections || a.key.localeCompare(b.key));
}

// Port/protocol coverage only. Rollups do not retain the individual
// source IP behind a workload or address group; counting matching service
// rules is not an allow verdict, a replay, or proof of reachability.
export function matchingServiceRules(rules: Rule[] | null, service: Service | undefined): number | null {
	if (!rules || !service) return null;
	return rules.filter(r => r.protocol === service.protocol && (r.ports.length === 0 || r.ports.some(p => service.port >= p.start && service.port <= p.end))).length;
}

function serviceLabel(s: Service | undefined): string {
	if (!s) return "Unknown service";
	return s.protocol === "icmp" ? "ICMP" : `${s.protocol.toUpperCase()} ${s.port}`;
}

export function DirectionalEvidence({ direction, w, evidence, gaps, current = null, proposed = null, onRetry }: {
	direction: "inbound" | "outbound";
	w: Workload;
	evidence: Resource<Rollup>;
	gaps: Resource<EvidenceGaps>;
	current?: Rule[] | null;
	proposed?: Rule[] | null;
	onRetry: () => void;
}) {
	const inbound = direction === "inbound";
	const { canEdit } = usePermissions();
	const evidenceLabel = inbound ? "inbound peer evidence" : "outbound destination evidence";
	const [selected, setSelected] = useState<string | null>(null);
	const [visible, setVisible] = useState(8);
	if (evidence.status === "loading") return <LoadingRow what={evidenceLabel} />;
	if (evidence.status === "error") return <ProblemNotice what={evidenceLabel} error={evidence.error} onRetry={onRetry} />;
	const data = evidence.data;
	const peers = observedPeers(data.groups);
	const chosen = peers.find(p => p.key === selected);
	const graphPeers = peers.slice(0, 4);
	const graphHeight = graphPeers.length * 60 - 8;
	const rows = chosen ? chosen.rows : data.groups;
	const services = new Map<string, Service>();
	for (const group of data.groups) {
		const svc = group.keys.service;
		if (svc) services.set(serviceLabel(svc), svc);
	}
	const covered = (rules: Rule[] | null) => rules === null ? null : [...services.values()].filter(svc => (matchingServiceRules(rules, svc) ?? 0) > 0).length;
	const peerCount = data.truncated ? `≥${count(peers.length)}` : count(peers.length);
	const gapKnown = gaps.status === "ready";
	const hasGaps = gaps.status === "ready" && (gaps.data.gaps.length > 0 || gaps.data.truncated);
	const select = (key: string | null) => { setSelected(key); setVisible(8); };
	return (
		<div className="flex min-w-0 flex-col gap-3">
			<figure aria-label={inbound ? "Inbound traffic diagram" : "Outbound traffic diagram"} className="flex flex-col gap-2 rounded-control border border-overlay p-3">
				<div className="flex items-center justify-between gap-2 type-caption text-secondary">
					<span>{inbound ? "Observed peer identities" : "Observed destination identities"}</span>
					<strong className="type-card-title text-primary">{peerCount}</strong>
				</div>
				{graphPeers.length ? <div className={`flex items-center ${inbound ? "" : "flex-row-reverse"}`}>
					<div className="flex min-w-0 flex-1 flex-col gap-2">
						{graphPeers.map(peer => <div key={peer.key} className="flex h-[52px] items-center">
							<button type="button" aria-pressed={chosen?.key === peer.key} onClick={() => select(chosen?.key === peer.key ? null : peer.key)} className={`h-full min-w-0 flex-1 rounded-control border px-3 py-1 text-left type-dense hover:bg-card ${chosen?.key === peer.key ? (inbound ? "border-status-ok-fg" : "border-status-warn-fg") : "border-overlay"}`}>
								<span className="block truncate text-primary" title={peer.label}>{peer.label}</span>
								<span className="block type-caption text-tertiary">{peer.kind} · {count(peer.connections)} connections</span>
							</button>
						</div>)}
					</div>
					<svg aria-hidden="true" focusable="false" viewBox={`0 0 64 ${graphHeight}`} height={graphHeight} preserveAspectRatio="none" className={`w-8 shrink-0 sm:w-16 ${inbound ? "text-status-ok-fg" : "text-status-warn-fg"}`}>
						{graphPeers.map((peer, i) => <path key={peer.key} d={inbound ? `M0 ${i * 60 + 26} L60 ${graphHeight / 2}` : `M4 ${graphHeight / 2} L64 ${i * 60 + 26}`} stroke="currentColor" fill="none" strokeWidth="1.5" strokeDasharray="4 4" />)}
						{inbound ? <path d={`M54 ${graphHeight / 2 - 4} L60 ${graphHeight / 2} L54 ${graphHeight / 2 + 4}`} stroke="currentColor" fill="none" strokeWidth="1.5" /> : graphPeers.map((peer, i) => <path key={peer.key} d={`M58 ${i * 60 + 22} L64 ${i * 60 + 26} L58 ${i * 60 + 30}`} stroke="currentColor" fill="none" strokeWidth="1.5" />)}
					</svg>
					<div className="flex w-[100px] shrink-0 flex-col items-center gap-2 rounded-control border border-overlay p-2 text-center">
						<Icon name="server" className="size-8 text-primary" />
						<span className="max-w-full break-words type-caption text-primary">{w.hostname || w.id}</span>
					</div>
				</div> : <p className="py-6 text-center type-dense text-secondary">{inbound ? "No inbound peer evidence in this range." : "No outbound destination evidence in this range. Absence of records is not proof of no outbound traffic."}</p>}
				<figcaption className="type-caption text-tertiary">{graphPeers.length ? `Showing ${graphPeers.length} of ${peerCount} observed ${inbound ? "peer" : "destination"} identities; select ${inbound ? "a peer" : "a destination"} to inspect its services. ` : ""}Lines denote recorded traffic, not permission or reachability.</figcaption>
			</figure>
			<div className="grid grid-cols-2 divide-x divide-hairline rounded-control border border-overlay">
				<div className="px-3 py-2"><p className="type-caption text-secondary">{inbound ? "Recorded connections" : "Reported outbound connections"}</p><p className="type-section tabular-nums text-primary">{count(data.totals.connection_count)}</p></div>
				<div className="px-3 py-2"><p className="type-caption text-secondary">{inbound ? "Peer/service groups" : "Destination/service groups"}</p><p className="type-section tabular-nums text-primary">{count(data.group_count)}</p></div>
			</div>
			{data.truncated ? <p role="status" className="type-caption text-status-warn-fg">Partial analysis: showing {count(data.groups.length)} of {count(data.group_count)} {inbound ? "peer/service" : "destination/service"} groups, ranked by connections. {inbound ? "Peer" : "Destination"} counts are lower bounds.</p> : null}
			{hasGaps ? <p role="status" className="type-caption text-status-warn-fg">Known evidence gaps in this range. Missing traffic cannot be treated as absence of access.{inbound ? "" : " Gaps are workload-wide, not direction-specific."}</p> : !gapKnown ? <p className="type-caption text-tertiary">Evidence completeness is not verified.</p> : null}
			{data.effective_from && data.effective_to ? <p className="type-caption text-tertiary">Recorded windows: {stamp(data.effective_from)} – {stamp(data.effective_to)}</p> : <p className="type-caption text-tertiary">No recorded window coverage reported.</p>}
			{inbound ? <div className="rounded-control border border-overlay px-3 py-2 type-caption">
				<p className="text-secondary">Observed services with a matching protocol/port rule{data.truncated ? " (returned groups only)" : ""}</p>
				<p className="mt-1 text-primary">Desired: {covered(current) ?? "—"} / {count(services.size)} · Draft: {covered(proposed) ?? "—"} / {count(services.size)}</p>
			</div> : null}
			<div className="flex items-center justify-between gap-2">
				<h4 className="type-card-title text-primary">{inbound ? "Observed services" : "Observed destination services"}</h4>
				{chosen ? <Button variant="secondary" onClick={() => select(null)}>{inbound ? "All peers" : "All destinations"}</Button> : null}
			</div>
			{chosen ? <p className="type-caption text-secondary">Filtered to {chosen.label}{chosen.workloadId ? <> · <Link className="link" to={`/workloads/${encodeURIComponent(chosen.workloadId)}`}>Open workload</Link></> : null}</p> : null}
			{rows.length > 0 ? <div className="overflow-x-auto rounded-control border border-overlay">
				<table aria-label={inbound ? "Observed inbound services" : "Observed outbound services"} className="w-full text-left type-caption">
					<thead className="border-b border-overlay text-secondary"><tr><th scope="col" className="px-2 py-2">{inbound ? "Peer / service" : "Destination / service"}</th><th scope="col" className="px-2 py-2 text-right">Connections</th>{inbound ? <><th scope="col" className="px-2 py-2 text-right">Desired rule matches</th><th scope="col" className="px-2 py-2 text-right">Draft rule matches</th></> : null}{canEdit ? <th scope="col" className="px-2 py-2 text-right">Policy</th> : null}</tr></thead>
					<tbody>{rows.slice(0, visible).map(group => {
						const peer = peerIdentity(group.keys.peer);
						const svc = group.keys.service;
						const currentCount = matchingServiceRules(current, svc);
						const draftCount = matchingServiceRules(proposed, svc);
						return <tr key={`${peer.key}:${serviceLabel(svc)}`} className="border-b border-hairline last:border-0">
							<td className="max-w-[200px] px-2 py-2"><button type="button" className="block break-words text-left text-primary hover:underline" onClick={() => select(peer.key)}>{peer.label}</button><span className="type-mono-xs text-secondary">{serviceLabel(svc)} · {ago(group.last_seen)}</span></td>
							<td className="px-2 py-2 text-right tabular-nums">{count(group.connection_count)}</td>
							{inbound ? <><td className="px-2 py-2 text-right tabular-nums">{currentCount ?? "—"}</td><td className="px-2 py-2 text-right tabular-nums">{draftCount ?? "—"}</td></> : null}
							{canEdit ? <td className="px-2 py-2 text-right"><FlowProposalButton flow={{ workload: w.id, workloadName: w.hostname, direction, peer: group.keys.peer, service: svc }} /></td> : null}
						</tr>;
					})}</tbody>
				</table>
			</div> : <p className="type-caption text-secondary">{inbound ? "No observed services to compare." : "No observed destination services."}</p>}
			{rows.length > visible ? <Button variant="secondary" onClick={() => setVisible(n => n + 8)}>Show more ({count(rows.length - visible)})</Button> : null}
			<p className="type-caption text-tertiary">{inbound ? "Rule matches compare protocol and port only; peer CIDRs, actual enforcement and future reachability are not inferred. Draft matches require an applicable preview snapshot." : "Counts are from this workload’s outbound reporting perspective. Recorded connection attempts or observations do not prove establishment, permission, or potential reachability."}</p>
		</div>
	);
}
