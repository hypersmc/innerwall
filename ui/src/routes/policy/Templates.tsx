import { useState } from "react";
import { Link } from "react-router";
import { listWorkloads } from "@/api/fleet";
import { listRulesets } from "@/api/policy";
import type { Workload } from "@/api/schema";
import { createTemplate, deleteTemplate, listTemplates, type DraftFlowRule, type PolicyTemplate, updateTemplate } from "@/api/templates";
import { usePermissions } from "@/auth/permissions";
import { LoadingRow, ProblemNotice } from "@/components/Problem";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { asProblem, useResource, useWrite } from "@/lib/resource";
import { DeploymentPreview } from "./DeploymentPreview";
import { DraftSimulationPanel } from "./DraftSimulationPanel";

async function load() {
	const [templates, rules] = await Promise.all([listTemplates(), listRulesets()]);
	const workloads: Workload[] = [];
	let cursor: string | undefined;
	do {
		const page = await listWorkloads({}, cursor);
		workloads.push(...page.workloads);
		cursor = page.next_cursor ?? undefined;
	} while (cursor);
	return { templates, rulesets: rules.rulesets, workloads };
}

export function Templates() {
	const { canEdit } = usePermissions();
	const { resource, reload } = useResource(load, []);
	const [editing, setEditing] = useState<PolicyTemplate | "new" | null>(null);
	return (
		<section className="flex min-w-0 flex-1 flex-col gap-5 overflow-auto px-8 py-5">
			<Link to="/policy" className="link self-start">Back to rulesets</Link>
			<div className="flex items-center justify-between gap-4">
				<h1 className="text-xl text-primary">Policy Templates</h1>
				{canEdit && !editing && resource.status === "ready" ? <Button onClick={() => setEditing("new")}>New template</Button> : null}
			</div>
			<p className="type-dense text-secondary">Draft assignments and flow proposals only. Saving a template does not publish policy or change firewall enforcement. Existing rulesets remain live.</p>
			{resource.status === "loading" ? <LoadingRow what="templates" /> : resource.status === "error" ? <ProblemNotice what="templates" error={resource.error} onRetry={reload} /> : <>
				{canEdit && editing ? <TemplateEditor key={editing === "new" ? "new" : editing.id} template={editing === "new" ? null : editing} data={resource.data} onClose={() => { setEditing(null); reload(); }} onSaved={() => { setEditing(null); reload(); }} /> : null}
				{!editing ? <><DeploymentPreview templates={resource.data.templates} rulesets={resource.data.rulesets} onRefresh={reload} /><DraftSimulationPanel workloads={resource.data.workloads} /></> : null}
				{resource.data.templates.length === 0 ? <p className="text-tertiary">No policy templates yet.</p> : null}
				{resource.data.templates.map((t) => <article key={t.id} className="rounded-panel border border-overlay bg-card p-4">
					<div className="flex items-center justify-between gap-3">
						<h2 className="type-dense-strong">{t.name}</h2>
						{canEdit && !editing ? <Button variant="secondary" onClick={() => setEditing(t)}>Edit {t.name}</Button> : null}
					</div>
					<p className="type-dense text-secondary">{t.description}</p>
					<p className="type-caption text-tertiary">Draft · Version {t.version} · {t.ruleset_ids.length} rulesets · {t.workload_ids.length} workloads</p>
					<p className="type-dense">Rulesets: {t.ruleset_ids.map(id => resource.data.rulesets.find(r => r.id === id)?.name ?? id).join(", ") || "None"}</p>
					<p className="type-dense">Workloads: {t.workload_ids.map(id => resource.data.workloads.find(w => w.id === id)?.hostname ?? id).join(", ") || "None"}</p>
					<DraftRuleList rules={t.draft_rules ?? []} workloads={resource.data.workloads} />
				</article>)}
			</>}
		</section>
	);
}

function TemplateEditor({ template, data, onClose, onSaved }: { template: PolicyTemplate | null; data: Awaited<ReturnType<typeof load>>; onClose: () => void; onSaved: () => void }) {
	const [name, setName] = useState(template?.name ?? "");
	const [description, setDescription] = useState(template?.description ?? "");
	const [rules, setRules] = useState(template?.ruleset_ids ?? []);
	const [hosts, setHosts] = useState(template?.workload_ids ?? []);
	const [drafts, setDrafts] = useState<DraftFlowRule[]>(template?.draft_rules ?? []);
	const [busy, setBusy] = useState(false);
	const [error, setError] = useState("");
	const [confirmDelete, setConfirmDelete] = useState(false);
	const write = useWrite();
	const toggle = (ids: string[], id: string) => ids.includes(id) ? ids.filter(x => x !== id) : [...ids, id];
	const save = async (remove = false) => {
		setBusy(true);
		setError("");
		try {
			if (remove && template) await write(() => deleteTemplate(template));
			else {
				const input = { name: name.trim(), description, ruleset_ids: rules, workload_ids: hosts, ...(template || drafts.length > 0 ? { draft_rules: drafts } : {}) };
				if (template) await write(() => updateTemplate(template, input));
				else await write(() => createTemplate(input));
			}
			onSaved();
		} catch (err) {
			const p = asProblem(err);
			setError(p.problem.status === 412 ? "Template changed on the server. Cancel and reopen it before saving again." : p.message);
		} finally { setBusy(false); }
	};
	const ruleOptions = new Map(data.rulesets.flatMap(r => r.id ? [[r.id, r.name] as const] : []));
	const hostOptions = new Map(data.workloads.map(w => [w.id, w.hostname]));
	for (const id of rules) if (!ruleOptions.has(id)) ruleOptions.set(id, id);
	for (const id of hosts) if (!hostOptions.has(id)) hostOptions.set(id, id);
	for (const draft of drafts) if (!hostOptions.has(draft.workload_id)) hostOptions.set(draft.workload_id, draft.workload_id);
	return (
		<form className="flex flex-col gap-3 rounded-panel border border-overlay bg-card p-4" onSubmit={e => { e.preventDefault(); if (!busy && name.trim()) void save(); }}>
			<h2 className="type-dense-strong">{template ? "Edit draft" : "New draft"}</h2>
			<fieldset disabled={busy} className="flex flex-col gap-3">
				<label>Name<Input required value={name} onChange={e => setName(e.target.value)} /></label>
				<label>Description<textarea className="block w-full rounded-control border border-overlay bg-canvas p-2" value={description} onChange={e => setDescription(e.target.value)} /></label>
				<fieldset className="flex max-h-48 flex-col gap-2 overflow-auto"><legend>Rulesets</legend>
					{[...ruleOptions].map(([id, label]) => <label key={id}><input type="checkbox" checked={rules.includes(id)} onChange={() => setRules(toggle(rules, id))} /> {label}</label>)}
				</fieldset>
				<fieldset className="flex max-h-48 flex-col gap-2 overflow-auto"><legend>Draft workload assignments</legend>
					{[...hostOptions].map(([id, label]) => <label key={id}><input type="checkbox" checked={hosts.includes(id)} onChange={() => setHosts(toggle(hosts, id))} /> {label}</label>)}
				</fieldset>
				<fieldset className="flex flex-col gap-3"><legend className="type-dense-strong">Draft connection rules</legend>
					<p className="type-caption text-tertiary">Changes affect draft data only. Use a remote IPv4 or IPv6 CIDR (single host: /32 or /128). Choose which end of the connection the workload represents.</p>
					{drafts.map((draft, index) => <DraftRuleEditor key={draft.id ?? index} rule={draft} number={index + 1} workloads={hostOptions} onChange={next => setDrafts(rows => rows.map((r, i) => i === index ? next : r))} onRemove={() => setDrafts(rows => rows.filter((_, i) => i !== index))} />)}
				<Button type="button" variant="secondary" disabled={drafts.length >= 200 || data.workloads.length === 0} onClick={() => setDrafts(rows => [...rows, { workload_id: data.workloads[0]?.id ?? "", direction: "inbound", action: "allow", remote_cidr: "", protocol: "tcp", port: 443 }])}>Add connection rule</Button>
				</fieldset>
				{error ? <p role="alert" className="text-status-critical-fg">{error}</p> : null}
				<div className="flex flex-wrap gap-2">
					<Button type="submit" disabled={!name.trim() || drafts.some(r => !r.remote_cidr.trim() || (r.protocol !== "icmp" && (!Number.isInteger(r.port) || r.port < 1 || r.port > 65535)))}>Save draft</Button>
					<Button type="button" variant="secondary" onClick={onClose}>Cancel</Button>
					{template && template.workload_ids.length === 0 ? <Button type="button" variant="secondary" onClick={() => setConfirmDelete(true)}>Delete draft</Button> : null}
					{confirmDelete ? <><p className="type-caption text-status-warn-fg">Deleting this template also deletes its saved flow proposals.</p><Button type="button" onClick={() => void save(true)}>Confirm deletion</Button></> : null}
				</div>
			</fieldset>
		</form>
	);
}

function DraftRuleList({ rules, workloads }: { rules: DraftFlowRule[]; workloads: Workload[] }) {
	if (rules.length === 0) return null;
	return <div className="mt-3 flex flex-col gap-2 border-t border-overlay pt-3">
		<h3 className="type-dense-strong">Saved flow proposals ({rules.length})</h3>
		<p className="type-caption text-tertiary">Draft only. Not included in current deployment preview or enforcement.</p>
		<div className="overflow-x-auto">
			<table aria-label="Saved flow proposals" className="w-full text-left type-dense">
				<thead className="text-secondary"><tr><th className="p-2">Action</th><th className="p-2">Direction</th><th className="p-2">Workload</th><th className="p-2">Remote address</th><th className="p-2">Service</th></tr></thead>
				<tbody>{rules.map((r, i) => <tr key={r.id ?? i} className="border-t border-overlay">
					<td className="p-2 font-medium">{r.action === "allow" ? "Allow" : "Block"}</td>
					<td className="p-2">{r.direction === "inbound" ? "Inbound" : "Outbound"}</td>
					<td className="p-2"><Link className="link" to={`/workloads/${encodeURIComponent(r.workload_id)}`}>{workloads.find(w => w.id === r.workload_id)?.hostname ?? r.workload_id}</Link></td>
					<td className="p-2 type-mono-data">{r.remote_cidr}</td>
					<td className="p-2">{r.protocol.toUpperCase()}{r.protocol === "icmp" ? "" : " " + r.port}</td>
				</tr>)}</tbody>
			</table>
		</div>
	</div>;
}

function DraftRuleEditor({ rule, number, workloads, onChange, onRemove }: { rule: DraftFlowRule; number: number; workloads: Map<string, string>; onChange: (rule: DraftFlowRule) => void; onRemove: () => void }) {
	const control = "block w-full rounded-control border border-overlay bg-canvas p-2";
	return <div className="flex flex-col gap-2 rounded-control border border-overlay p-3">
		<div className="flex flex-wrap items-center justify-between gap-2">
			<p className="type-dense-strong">{workloads.get(rule.workload_id) ?? rule.workload_id}</p>
			<Button type="button" variant="secondary" size="sm" onClick={onRemove} aria-label={`Remove proposal ${number}`}>Remove proposal</Button>
		</div>
		<div className="grid gap-3 sm:grid-cols-2">
			<label>Action<select aria-label={`Action ${number}`} className={control} value={rule.action} onChange={e => onChange({ ...rule, action: e.target.value === "block" ? "block" : "allow" })}><option value="allow">Allow</option><option value="block">Block</option></select></label>
			<label>Direction<select aria-label={`Direction ${number}`} className={control} value={rule.direction} onChange={e => onChange({ ...rule, direction: e.target.value === "outbound" ? "outbound" : "inbound" })}><option value="inbound">Inbound</option><option value="outbound">Outbound</option></select></label>
			<label>{rule.direction === "inbound" ? "Destination workload" : "Source workload"}<select aria-label={`Workload ${number}`} className={control} value={rule.workload_id} onChange={e => onChange({ ...rule, workload_id: e.target.value })}>{[...workloads].map(([id, name]) => <option key={id} value={id}>{name}</option>)}</select></label>
			<label>{rule.direction === "inbound" ? "Source CIDR" : "Destination CIDR"}<Input aria-label={`Remote host CIDR ${number}`} value={rule.remote_cidr} onChange={e => onChange({ ...rule, remote_cidr: e.target.value })} required /></label>
			<label>Protocol<select aria-label={`Protocol ${number}`} className={control} value={rule.protocol} onChange={e => {
				const protocol = e.target.value as DraftFlowRule["protocol"];
				onChange({ ...rule, protocol, port: protocol === "icmp" ? 0 : rule.port });
			}}><option value="tcp">TCP</option><option value="udp">UDP</option><option value="icmp">ICMP</option></select></label>
			{rule.protocol !== "icmp" ? <label>Destination port<Input aria-label={`Port ${number}`} type="number" min={1} max={65535} value={rule.port || ""} required onChange={e => onChange({ ...rule, port: Number(e.target.value) })} /></label> : null}
		</div>
	</div>;
}

export function WorkloadTemplates({ id }: { id: string }) {
	const { resource, reload } = useResource(listTemplates, []);
	return <section className="mb-5 rounded-panel border border-overlay p-4">
		<h2 className="type-dense-strong">Draft policy templates</h2>
		<p className="type-caption text-tertiary">Not deployed or enforced by template assignment.</p>
		{resource.status === "loading" ? <LoadingRow what="draft templates" /> : resource.status === "error" ? <ProblemNotice what="draft templates" error={resource.error} onRetry={reload} /> : <p>{resource.data.filter(t => t.workload_ids.includes(id)).map(t => t.name).join(", ") || "No draft assignments"}</p>}
		{resource.status === "ready" ? <p className="type-caption text-secondary">Saved flow proposals for this workload: {resource.data.reduce((n, t) => n + (t.draft_rules ?? []).filter(r => r.workload_id === id).length, 0)}</p> : null}
		<Link to="/policy/templates" className="link">View policy templates</Link>
	</section>;
}
