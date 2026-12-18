import { useState } from "react";
import { Link } from "react-router";
import { getWorkload } from "@/api/fleet";
import { listRulesets, previewSelector, renderDryRun, rulesetInput } from "@/api/policy";
import { createTemplate, listTemplates, updateTemplate, type PolicyTemplate, type DraftFlowRule } from "@/api/templates";
import type { DryRunResult, Peer, PeerRef, RenderedRuleDelta, Selector } from "@/api/schema";
import { usePermissions } from "@/auth/permissions";
import { Button } from "@/components/ui/button";
import { Dialog, DialogBody, DialogContent, DialogFooter, DialogHeader } from "@/components/ui/dialog";
import { asProblem, useWrite } from "@/lib/resource";

export type FlowProposal = {
	workload: string;
	workloadName?: string;
	direction: "inbound" | "outbound";
	peer?: PeerRef;
	address?: string;
	service?: { protocol: "tcp" | "udp" | "icmp"; port: number };
};

export function hostCIDR(address: string | undefined): string | null {
	if (!address) return null;
	const parts = address.split(".");
	if (parts.length === 4 && parts.every(p => /^(0|[1-9][0-9]{0,2})$/.test(p) && Number(p) <= 255)) {
		return address + "/32";
	}
	if (!address.includes(":") || !/^[0-9a-f:.]+$/i.test(address)) return null;
	try {
		const host = new URL("http://[" + address + "]/").hostname;
		return host.slice(1, -1) + "/128";
	} catch {
		return null;
	}
}

function scopeOf(labels: Record<string, string>): Selector {
	return Object.fromEntries(Object.entries(labels).map(([key, value]) => [key, [value]]));
}

function serviceText(service: FlowProposal["service"]): string {
	if (!service) return "Unknown service";
	return service.protocol === "icmp" ? "ICMP" : service.protocol.toUpperCase() + " " + service.port;
}

function validService(service: FlowProposal["service"]): boolean {
	return !!service && (service.protocol === "icmp" || ((service.protocol === "tcp" || service.protocol === "udp") && Number.isInteger(service.port) && service.port > 0 && service.port <= 65535));
}

// Render only a hypothetical inbound allow rule. The current API is an
// allow-list and has no explicit block or outbound rule semantics.
export async function previewFlowAllow(flow: FlowProposal): Promise<DryRunResult> {
	const svc = flow.service;
	const cidr = hostCIDR(flow.address ?? (flow.peer?.kind === "address" ? flow.peer.address : undefined));
	if (flow.direction !== "inbound" || !svc || !validService(svc) || !cidr) {
		throw new Error("An inbound service and a single observed source address are required.");
	}
	const { rulesets, state_version } = await listRulesets();
	const workload = await getWorkload(flow.workload);
	const scope = scopeOf(workload.labels);
	if (workload.lifecycle === "retired" || Object.keys(scope).length === 0) {
		throw new Error("The workload must be active and have labels before an allow rule can be previewed.");
	}
	const matched = await previewSelector(scope);
	if (matched.count !== 1 || matched.matched.length !== 1 || matched.matched[0]?.id !== workload.id) {
		throw new Error("The current labels do not uniquely select this workload. Narrow its scope before previewing.");
	}
	const peer: Peer = { cidr };
	let index = 1;
	while (rulesets.some(rs => rs.name === "Observed flow preview " + index)) index += 1;
	const name = "Observed flow preview " + index;
	return renderDryRun({
		state_version,
		rulesets: [...rulesets.map(rulesetInput), {
			name,
			enabled: true,
			scope,
			rules: [{
				direction: "inbound",
				enabled: true,
				description: "Hypothetical observed-flow allow",
				peers: [peer],
				entries: [{ protocol: svc.protocol, ports: svc.protocol === "icmp" ? [] : [String(svc.port)] }],
			}],
		}],
	});
}

export function FlowProposalButton({ flow }: { flow: FlowProposal }) {
	const { canEdit } = usePermissions();
	const [open, setOpen] = useState(false);
	if (!canEdit || !validService(flow.service)) return null;
	return <>
		<Button variant="secondary" size="sm" onClick={() => setOpen(true)} aria-label={"Propose policy for " + (flow.peer?.name ?? flow.address ?? flow.peer?.address ?? flow.peer?.workload_id ?? "peer") + " " + serviceText(flow.service)}>Propose</Button>
		{open ? <ProposalDialog flow={flow} onClose={() => setOpen(false)} /> : null}
	</>;
}

function deltaText(rule: RenderedRuleDelta): string {
	const ports = rule.ports.map(p => p.start === p.end ? String(p.start) : p.start + "-" + p.end).join(", ");
	return rule.protocol.toUpperCase() + (rule.protocol === "icmp" ? "" : " " + (ports || "all ports")) + " · " + (rule.peer_cidrs.join(", ") || "No resolved CIDRs");
}

function ProposalDialog({ flow, onClose }: { flow: FlowProposal; onClose: () => void }) {
	const [action, setAction] = useState<"allow" | "block" | null>(null);
	const [busy, setBusy] = useState(false);
	const [error, setError] = useState("");
	const [result, setResult] = useState<DryRunResult | null>(null);
	const read = useWrite();
	const [templates, setTemplates] = useState<PolicyTemplate[] | null>(null);
	const [savingDraft, setSavingDraft] = useState(false);
	const [choosingTemplate, setChoosingTemplate] = useState(false);
	const [templateID, setTemplateID] = useState("");
	const [newName, setNewName] = useState("");
	const [saved, setSaved] = useState<string | null>(null);
	const inbound = flow.direction === "inbound";
	const cidr = hostCIDR(flow.address ?? (flow.peer?.kind === "address" ? flow.peer.address : undefined));
	const remote = flow.peer?.name || flow.address || flow.peer?.address || flow.peer?.workload_id || flow.peer?.address_group_id || "Unresolved peer";
	const local = flow.workloadName || flow.workload;
	const eligible = inbound && action === "allow" && !!cidr;
	const canSave = !!action && !!cidr && validService(flow.service) && !saved;
	const working = busy || savingDraft;
	async function preview() {
		setBusy(true);
		setError("");
		setResult(null);
		try {
			setResult(await read(() => previewFlowAllow(flow)));
		} catch (err) {
			setError(asProblem(err).message);
		} finally {
			setBusy(false);
		}
	}
	async function chooseTemplate() {
		setChoosingTemplate(true);
		setSavingDraft(true);
		setError("");
		try {
			const list = await read(listTemplates);
			setTemplates(list);
			setTemplateID(list[0]?.id ?? "new");
		} catch (err) {
			setTemplates(null);
			setError(asProblem(err).message);
		} finally {
			setSavingDraft(false);
		}
	}
	async function saveDraft() {
		if (!canSave || !cidr || !flow.service || !action || !templates) return;
		const rule: DraftFlowRule = { workload_id: flow.workload, direction: flow.direction, action, remote_cidr: cidr, protocol: flow.service.protocol, port: flow.service.protocol === "icmp" ? 0 : flow.service.port };
		setSavingDraft(true);
		setError("");
		try {
			const t = templates.find(t => t.id === templateID);
			const result = templateID === "new"
				? await read(() => createTemplate({ name: newName.trim(), description: "", ruleset_ids: [], workload_ids: [], draft_rules: [rule] }))
				: t ? await read(() => updateTemplate(t, { name: t.name, description: t.description, ruleset_ids: t.ruleset_ids, workload_ids: t.workload_ids, draft_rules: [...(t.draft_rules ?? []), rule] })) : null;
			if (!result) throw new Error("Choose a template first.");
			setSaved(result.name);
			setChoosingTemplate(false);
		} catch (err) {
			const problem = asProblem(err);
			setError(problem.problem.status === 412 ? "Template changed on the server. Reload templates before saving again." : problem.message);
		} finally {
			setSavingDraft(false);
		}
	}
	return <Dialog open onOpenChange={v => { if (!v && !working) onClose(); }}>
		<DialogContent>
			<DialogHeader title="Policy proposal">
				<p className="type-caption text-secondary">Proposal from observed traffic. Saving only changes draft data, never live policy or firewall configuration.</p>
			</DialogHeader>
			<DialogBody>
				<dl className="grid grid-cols-2 gap-3 rounded-control border border-overlay p-3 break-words">
					<dt className="text-secondary">Direction</dt><dd>{inbound ? "Inbound" : "Outbound"}</dd>
					<dt className="text-secondary">Source</dt><dd>{inbound ? remote : local}</dd>
					<dt className="text-secondary">Destination</dt><dd>{inbound ? local : remote}</dd>
					<dt className="text-secondary">Service</dt><dd>{serviceText(flow.service)}</dd>
					<dt className="text-secondary">Observed remote address</dt><dd>{cidr ?? "Not a single address"}</dd>
				</dl>
				<fieldset disabled={working || !!saved} className="flex flex-col gap-2">
					<legend className="mb-2 type-card-title">Proposed action</legend>
					<label className="flex items-center gap-2"><input type="radio" name="proposal-action" checked={action === "allow"} onChange={() => { setAction("allow"); setResult(null); setError(""); }} /> Allow</label>
					<label className="flex items-center gap-2"><input type="radio" name="proposal-action" checked={action === "block"} onChange={() => { setAction("block"); setResult(null); setError(""); }} /> Block</label>
				</fieldset>
				{!inbound ? <p className="type-dense text-status-warn-fg">Outbound policy rendering is not supported. This is intent only; it can be saved as a draft.</p> : action === "block" ? <p className="type-dense text-status-warn-fg">Explicit block rules are not supported by the current allow-list model. This is intent only; it can be saved as a draft.</p> : !cidr ? <p className="type-caption text-secondary">This group is not one observed address. Open the recorded flow rows to select a specific remote address rather than broadening the rule.</p> : <p className="type-caption text-secondary">An allow preview uses only the observed source host address, the observed service, and the destination's current labels. The controller checks that the labels select just this workload.</p>}
				{choosingTemplate ? <section aria-label="Save proposal" className="flex flex-col gap-2 rounded-control border border-overlay p-3">
					<h3 className="type-card-title">Save in policy template</h3>
					<p className="type-caption text-tertiary">The proposal is pinned to this workload. Existing rulesets and assignments are unchanged. Saved flow proposals are not rendered by the template preview yet.</p>
					{templates ? <>
						<label>Template<select className="block w-full rounded-control border border-overlay bg-canvas p-2" value={templateID} disabled={working} onChange={e => setTemplateID(e.target.value)}>
							{templates.map(t => <option key={t.id} value={t.id}>{t.name}</option>)}
							<option value="new">New template</option>
						</select></label>
						{templateID === "new" ? <label>New template name<input className="block w-full rounded-control border border-overlay bg-canvas p-2" value={newName} disabled={working} onChange={e => setNewName(e.target.value)} /></label> : null}
					</> : null}
					<Button variant="secondary" disabled={working} onClick={() => void chooseTemplate()}>Reload templates</Button>
				</section> : null}
				{saved ? <p role="status" className="type-dense">Saved in {saved}. Not published or enforced. <Link className="link" to="/policy/templates">View policy templates</Link></p> : null}
				{error ? <p role="alert" className="type-dense text-status-warn-fg">{error}</p> : null}
				{result ? <section aria-label="Hypothetical rule changes" className="flex flex-col gap-2 rounded-control border border-overlay p-3">
					<h3 className="type-card-title">Controller dry run</h3>
					{result.stale || result.workloads.some(w => w.workload.id !== flow.workload) ? <p role="alert" className="text-status-warn-fg">State or scope differs from the intended snapshot. Do not rely on this preview; review the affected workloads and re-run.</p> : null}
					<p>{result.workloads.length} affected workloads</p>
					{result.workloads.map(w => <div key={w.workload.id} className="border-t border-hairline pt-2">
						<p className="text-primary">{w.workload.hostname || w.workload.id}</p>
						<p className="text-secondary">{w.added.length} added · {w.changed.length} changed · {w.removed.length} removed{w.mode ? " · mode " + w.mode.from + " → " + w.mode.to : ""}</p>
						{w.added.map(rule => <p key={rule.id} className="type-mono-sm break-words">Added: {deltaText(rule)}</p>)}
						{w.removed.map(rule => <p key={rule.id} className="type-mono-sm break-words">Removed: {deltaText(rule)}</p>)}
						{w.changed.map(change => <p key={change.after.id} className="type-mono-sm break-words">Changed: {deltaText(change.before)} → {deltaText(change.after)}</p>)}
					</div>)}
					<p className="type-caption text-tertiary">Desired-rule delta only, not a replay of traffic, a firewall verdict, or proof of reachability. Preview itself saves nothing.</p>
				</section> : null}
			</DialogBody>
			<DialogFooter>
				<Button variant="secondary" disabled={working} onClick={onClose}>Close</Button>
				{choosingTemplate ? <Button disabled={!canSave || working || !templates || !templateID || (templateID === "new" && !newName.trim())} onClick={() => void saveDraft()}>{savingDraft ? "Saving…" : "Save in template"}</Button> : !saved ? <Button variant="secondary" disabled={!canSave || working} onClick={() => void chooseTemplate()}>Save as draft</Button> : null}
				<Button disabled={!eligible || working} onClick={() => void preview()}>{busy ? "Rendering…" : "Preview allow rule"}</Button>
			</DialogFooter>
		</DialogContent>
	</Dialog>;
}
