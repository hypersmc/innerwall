import { type ReactNode, useState } from "react";
import {
	type ExternalUser, type ExternalSession, type ExternalAuditEvent,
	listExternalUsers, listExternalSessions, listExternalAudit,
	setExternalUserStatus, revokeExternalSession,
} from "@/api/externalOperators";
import { useMe } from "@/auth/SessionProvider";
import { LoadingRow, ProblemNotice } from "@/components/Problem";
import { Button } from "@/components/ui/button";
import { Dialog, DialogBody, DialogContent, DialogFooter, DialogHeader } from "@/components/ui/dialog";
import { exact } from "@/lib/format";
import { asProblem, useResource, useWrite } from "@/lib/resource";

type Page<T> = { items: T[]; has_more: boolean };
type Action = { kind: "user"; user: ExternalUser } | { kind: "session"; session: ExternalSession };
const pageSize = 100;
const cell = "border-b border-hairline px-3 py-2 text-left align-top";

function roleName(role: string) {
	return role === "administrator" ? "Administrator" : role === "policy_operator" ? "Policy Operator" : "Viewer";
}

function PagedTable<T>({ title, load, columns, row, empty, generation = 0 }: {
	title: string;
	load: (offset: number) => Promise<Page<T>>;
	columns: string[];
	row: (item: T) => ReactNode;
	empty: string;
	generation?: number;
}) {
	const [offset, setOffset] = useState(0);
	const { resource, reload } = useResource(() => load(offset), [offset, generation, load]);
	return (
		<section className="space-y-3 rounded-panel border border-overlay bg-card p-4">
			<div className="flex items-center justify-between gap-2">
				<h3 className="type-dense-strong">{title}</h3>
				<Button variant="secondary" size="sm" onClick={reload}>Refresh</Button>
			</div>
			{resource.status === "loading" ? <LoadingRow what={title} /> : null}
			{resource.status === "error" ? <ProblemNotice what={title} error={resource.error} onRetry={reload} /> : null}
			{resource.status === "ready" ? (
				<>
					{resource.data.items.length === 0 ? <p className="text-secondary">{empty}</p> : (
						<div className="overflow-x-auto">
							<table aria-label={title} className="w-full border-separate border-spacing-0">
								<thead className="type-meta-label text-tertiary"><tr>{columns.map((col) => <th scope="col" className={cell} key={col}>{col}</th>)}</tr></thead>
								<tbody>{resource.data.items.map(row)}</tbody>
							</table>
						</div>
					)}
					<div className="flex items-center gap-2 type-caption text-secondary">
						Page {offset / pageSize + 1}
						<Button variant="secondary" size="sm" disabled={offset === 0} onClick={() => setOffset((n) => Math.max(0, n-pageSize))}>Previous</Button>
						<Button variant="secondary" size="sm" disabled={!resource.data.has_more} onClick={() => setOffset((n) => n+pageSize)}>Next</Button>
					</div>
				</>
			) : null}
		</section>
	);
}

export function ExternalOperators() {
	const me = useMe();
	const [generation, setGeneration] = useState(0);
	const [action, setAction] = useState<Action | null>(null);
	return (
		<>
			<p className="text-secondary">Users appear after their first successful SSO login. Entra ID remains authoritative for roles. A local disable blocks future logins and revokes existing SSO sessions; legacy API tokens are not revoked by this action.</p>
			<PagedTable<ExternalUser> title="External users" load={listExternalUsers} generation={generation}
				columns={["User", "Role", "Status", "Last login", "Sessions", "Actions"]}
				empty="No external users have signed in yet."
				row={(u) => {
					const self = u.issuer === me.issuer && u.subject === me.subject;
					return <tr key={u.id}>
						<td className={cell}><div>{u.display_name}</div><div className="type-mono-xs text-tertiary break-all">{u.subject}</div></td>
						<td className={cell}>{roleName(u.role)}</td>
						<td className={cell}>{u.disabled ? "Disabled" : "Enabled"}{self ? " · You" : ""}</td>
						<td className={cell}>{exact(u.last_login_at)}</td>
						<td className={cell}>{u.active_sessions}</td>
						<td className={cell}><Button size="sm" variant="secondary" disabled={self && !u.disabled} onClick={() => setAction({ kind: "user", user: u })}>{u.disabled ? "Enable" : "Disable"}</Button></td>
					</tr>;
				}} />
			<PagedTable<ExternalSession> title="Active SSO sessions" load={listExternalSessions} generation={generation}
				columns={["User", "Role", "Created", "Expires", "Actions"]}
				empty="No active SSO sessions."
				row={(s) => <tr key={s.id}>
					<td className={cell}><div>{s.display_name}</div><div className="type-mono-xs text-tertiary">{s.id}</div></td>
					<td className={cell}>{roleName(s.role)}</td><td className={cell}>{exact(s.created_at)}</td><td className={cell}>{exact(s.expires_at)}</td>
					<td className={cell}><Button size="sm" variant="secondary" onClick={() => setAction({ kind: "session", session: s })}>Revoke</Button></td>
				</tr>} />
			{action ? <Confirm action={action} onClose={() => setAction(null)} onDone={() => {setAction(null);setGeneration((n) => n+1);}} /> : null}
		</>
	);
}

function Confirm({ action, onClose, onDone }: { action: Action; onClose: () => void; onDone: () => void }) {
	const write = useWrite();
	const [busy, setBusy] = useState(false);
	const [error, setError] = useState<string | null>(null);
	const verb = action.kind === "session" ? "Revoke session" : action.user.disabled ? "Enable user" : "Disable user";
	async function confirm() {
		if (busy) return;
		setBusy(true);
		setError(null);
		try {
			await write(() => action.kind === "session" ? revokeExternalSession(action.session.id) : setExternalUserStatus(action.user.id, !action.user.disabled));
			onDone();
		} catch (err) {
			setError(asProblem(err).message);
		} finally { setBusy(false); }
	}
	return <Dialog open onOpenChange={(open) => {if (!open && !busy) onClose();}}>
		<DialogContent width={480}>
			<DialogHeader title={verb} />
			<DialogBody>
				<p>{action.kind === "session" ? "This session will no longer authorize requests. The user may sign in again if still permitted." : action.user.disabled ? "Allow this user to sign in again if Entra ID still assigns an admitted role." : "Block this user's future SSO logins and revoke all their existing SSO sessions."}</p>
				<p className="type-dense-strong">{action.kind === "session" ? action.session.display_name : action.user.display_name}</p>
				{error ? <p role="alert" className="text-status-critical-fg">{error}</p> : null}
			</DialogBody>
			<DialogFooter><Button variant="secondary" disabled={busy} onClick={onClose}>Cancel</Button><Button disabled={busy} onClick={confirm}>{busy ? "Applying…" : verb}</Button></DialogFooter>
		</DialogContent>
	</Dialog>;
}

export function ExternalAudit() {
	return <>
		<p className="text-secondary">External identity events only: successful SSO logins, session sign-outs, account status changes and administrative session revocations. Policy changes and legacy token operations are not captured here yet.</p>
		<PagedTable<ExternalAuditEvent> title="Identity audit history" load={listExternalAudit}
			columns={["Time", "Action", "Actor", "Role", "Target"]}
			empty="No identity events recorded yet."
			row={(a) => <tr key={a.id}>
				<td className={cell}>{exact(a.occurred_at)}</td><td className={cell}>{a.action.replaceAll("_", " ")}</td>
				<td className={cell}><div className="type-mono-xs break-all">{a.actor_subject || "Local operator / automation"}</div><div className="type-mono-xs text-tertiary break-all">{a.actor_issuer}</div></td>
				<td className={cell}>{roleName(a.actor_role)}</td><td className={cell}><span className="type-mono-xs break-all">{a.target_id}</span></td>
			</tr>} />
	</>;
}
