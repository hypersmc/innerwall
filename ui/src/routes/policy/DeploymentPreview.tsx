import { useState } from "react";
import { Link } from "react-router";
import type { components } from "@/api/generated";
import type { Ruleset } from "@/api/schema";
import { type PolicyTemplate, previewTemplates, type TemplatePreview } from "@/api/templates";
import { Button } from "@/components/ui/button";
import { asProblem, useWrite } from "@/lib/resource";
import { shortRuleId } from "./model";

type Rule = components["schemas"]["RenderedRuleDelta"];

function RuleDetails({ rule }: { rule: Rule }) {
	return <span>
		<span className="font-medium">{rule.protocol.toUpperCase()} {rule.ports.map(p => p.start === p.end ? p.start : `${p.start}–${p.end}`).join(", ") || "all"}</span>
		{" · From "}{rule.peer_cidrs.join(", ") || "no resolved peers"}
		<span className="block break-all type-caption text-tertiary">{rule.id}</span>
	</span>;
}

export function DeploymentPreview({ templates, rulesets, onRefresh }: { templates: PolicyTemplate[]; rulesets: Ruleset[]; onRefresh: () => void }) {
	const [result, setResult] = useState<TemplatePreview | null>(null);
	const [busy, setBusy] = useState(false);
	const [error, setError] = useState("");
	const read = useWrite();
	const run = async () => {
		setBusy(true);
		setError("");
		try {
			setResult(await read(() => previewTemplates(result?.diff.state_version)));
			// The preview is read from the latest server snapshot. Refresh the
			// authoring list too, without remounting and losing the preview.
			onRefresh();
		} catch (err) {
			setError(asProblem(err).message);
		} finally {
			setBusy(false);
		}
	};
	const templateName = (id: string) => templates.find(t => t.id === id)?.name ?? id;
	const rulesetName = (id: string) => rulesets.find(r => r.id === id)?.name ?? id;
	const ruleLabels = new Map<string, string>();
	for (const rs of rulesets) {
		for (const rule of rs.rules) {
			if (rule.id) ruleLabels.set(rule.id, `${rule.description?.trim() || shortRuleId(rule.id)} (${rs.name})`);
		}
	}
	const ruleName = (id: string) => {
		const [authored, protocol] = id.split("/");
		const label = authored ? ruleLabels.get(authored) : undefined;
		return label ? `${label}${protocol ? ` · ${protocol.toUpperCase()}` : ""}` : id;
	};
	const hostName = (id: string) => result?.future.find(w => w.workload.id === id)?.workload.hostname || result?.diff.workloads.find(w => w.workload.id === id)?.workload.hostname || id;
	return <section aria-label="Deployment Preview" className="flex flex-col gap-3 rounded-panel border border-overlay bg-card p-4">
		<div className="flex flex-wrap items-center justify-between gap-3">
			<h2 className="type-dense-strong">Deployment Preview</h2>
			<Button variant="secondary" disabled={busy} onClick={() => void run()}>{busy ? "Rendering…" : result ? "Check revision and refresh" : "Generate preview"}</Button>
		</div>
		<p className="type-caption text-tertiary">Saved drafts only. Hypothetical inbound rules compared with controller desired state, not installed firewall rules. Saved flow proposals are not rendered yet. No deployment or enforcement action is available.</p>
		{error ? <p role="alert" className="text-status-critical-fg">Preview failed: {error}. Any previous result is not verified.</p> : null}
		{result ? <>
			{result.diff.stale ? <p role="status" className="text-status-warn-fg">Previous preview is stale. State changed; the results below have been recomputed from the latest snapshot.</p> : null}
			<p className="break-all type-caption text-tertiary">Snapshot revision: {result.diff.state_version}</p>
			<h3 className="type-dense-strong">Impact Preview</h3>
			<div className="grid gap-2 sm:grid-cols-4">
				{[
					["Affected workloads", result.diff.workloads.length],
					["Added rules", result.diff.workloads.reduce((n, w) => n + w.added.length, 0)],
					["Changed rules", result.diff.workloads.reduce((n, w) => n + w.changed.length, 0)],
					["Removed rules", result.diff.workloads.reduce((n, w) => n + w.removed.length, 0)],
				].map(([label, count]) => <div key={label} className="rounded-control border border-overlay p-3"><p className="type-caption text-secondary">{label}</p><p className="text-xl">{count}</p></div>)}
			</div>
			{result.diff.workloads.length === 0 ? <p className="text-secondary">No desired policy changes.</p> : null}
			{result.diff.workloads.map(w => <article key={w.workload.id} className="rounded-control border border-overlay p-3">
				<Link className="link" to={`/workloads/${encodeURIComponent(w.workload.id)}`}>{w.workload.hostname || w.workload.id}</Link>
				<p className="type-caption text-tertiary">Desired revision {w.version}</p>
				{w.mode ? <p>Mode: {w.mode.from} → {w.mode.to}</p> : null}
				<ul className="flex flex-col gap-2 type-dense">
					{w.added.map(r => <li key={`added-${r.id}`}><strong>Added: </strong><RuleDetails rule={r} /></li>)}
					{w.changed.map(r => <li key={`changed-${r.after.id}`}><strong>Changed</strong><div>Before: <RuleDetails rule={r.before} /></div><div>After: <RuleDetails rule={r.after} /></div></li>)}
					{w.removed.map(r => <li key={`removed-${r.id}`}><strong>Removed: </strong><RuleDetails rule={r} /></li>)}
				</ul>
			</article>)}
			<h3 className="type-dense-strong">Rule overlaps</h3>
			<p className="type-caption text-tertiary">Intersecting inbound allow rules involving added or changed rules. These may be redundant; they are not allow/deny conflicts.</p>
			{result.overlaps.length === 0 ? <p className="text-secondary">No matching overlaps found.</p> : <ul className="flex flex-col gap-2 type-dense">
				{result.overlaps.map(o => <li key={`${o.workload_id}/${o.rule_id}/${o.other_rule_id}`} className="break-all rounded-control border border-overlay p-2"><strong>{hostName(o.workload_id)}</strong>: <span title={o.rule_id}>{ruleName(o.rule_id)}</span> overlaps <span title={o.other_rule_id}>{ruleName(o.other_rule_id)}</span></li>)}
			</ul>}
			{result.warnings.length > 0 ? <><h3 className="type-dense-strong">Warnings</h3><ul className="list-disc pl-5 text-status-warn-fg">{[...new Set(result.warnings)].map(w => <li key={w}>{w}</li>)}</ul></> : null}
			<h3 className="type-dense-strong">Future Policy</h3>
			<p className="type-caption text-tertiary">Combined live and draft inbound rules for active assigned workloads. Template references do not replace live scope.</p>
			{result.future.length === 0 ? <p className="text-secondary">No active draft assignments.</p> : null}
			{result.future.map(w => <details key={w.workload.id} className="rounded-control border border-overlay p-3">
				<summary className="cursor-pointer">{w.workload.hostname || w.workload.id} · {w.rules.length} rules · {w.mode}</summary>
				<ul className="mt-2 flex flex-col gap-2 type-dense">
					{w.rules.map(r => <li key={r.id}>
						<RuleDetails rule={r} />
						<p className="break-all type-caption text-secondary">{w.sources.filter(s => s.rule_id === r.id).map(s => `${templateName(s.template_id)} (ruleset ${rulesetName(s.ruleset_id)})`).join(", ") || "Live ruleset scope"}</p>
					</li>)}
				</ul>
			</details>)}
		</> : null}
	</section>;
}
