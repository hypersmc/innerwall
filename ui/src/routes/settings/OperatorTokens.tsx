import { useId, useState } from "react";
import {
	listOperatorTokens,
	type MintedOperatorToken,
	mintOperatorToken,
	type OperatorToken,
	revokeOperatorToken,
} from "@/api/operatorTokens";
import { ProblemType } from "@/api/schema";
import { LoadingRow, ProblemNotice } from "@/components/Problem";
import { Button } from "@/components/ui/button";
import {
	Dialog,
	DialogBody,
	DialogContent,
	DialogFooter,
	DialogHeader,
} from "@/components/ui/dialog";
import { exact } from "@/lib/format";
import { asProblem, useResource, useWrite } from "@/lib/resource";

const fieldClass =
	"h-control rounded-control border border-strong bg-field-sunk px-2 text-primary focus-visible:focus-ring";
const day = 86400;
const cell = "whitespace-nowrap border-b border-hairline px-3 py-2 text-left";
const statusClass = {
	valid: "text-status-ok-fg",
	revoked: "text-status-critical-fg",
	expired: "text-secondary",
	invalid: "text-secondary",
};

export function OperatorTokens() {
	const { resource, reload } = useResource(listOperatorTokens, []);
	const [minting, setMinting] = useState(false);
	const [revoking, setRevoking] = useState<OperatorToken | null>(null);
	return (
		<div className="space-y-4">
			<div className="flex flex-wrap items-start justify-between gap-3">
				<p className="max-w-[680px] text-secondary">
					Operator tokens authenticate automation to the public API.
					They grant full operator access, including policy changes.
					They are not workload provisioning tokens.
				</p>
				<Button onClick={() => setMinting(true)}>Mint token</Button>
			</div>
			{resource.status === "loading" ? <LoadingRow what="API tokens" /> : null}
			{resource.status === "error" ? (
				<ProblemNotice what="API tokens" error={resource.error} onRetry={reload} />
			) : null}
			{resource.status === "ready" ? (
				<div className="overflow-x-auto rounded-panel border border-overlay bg-card">
					{resource.data.tokens.length === 0 ? (
						<p className="p-4 text-secondary">No operator tokens yet.</p>
					) : (
						<table className="w-full border-separate border-spacing-0">
							<thead className="type-meta-label text-tertiary">
								<tr>
									{["Name", "Status", "Created", "Last used", "Expires", "Actions"].map((label) => (
										<th key={label} scope="col" className={cell}>{label}</th>
									))}
								</tr>
							</thead>
							<tbody>
								{resource.data.tokens.map((token) => (
									<tr key={token.id} className="hover:bg-wash-hover">
										<td className={cell}>
											<div>{token.name || "Unnamed token"}</div>
											<div className="type-mono-xs text-tertiary">{token.prefix}…</div>
										</td>
										<td className={cell}>
											<span className={statusClass[token.state]}>
												{token.state === "valid" ? "active" : token.state}
											</span>
										</td>
										<td className={cell}>{exact(token.created_at)}</td>
										<td className={cell}>{token.last_used_at ? exact(token.last_used_at) : "Never"}</td>
										<td className={cell}>{token.expires_at ? exact(token.expires_at) : "Never"}</td>
										<td className={cell}>
											{token.state === "valid" ? (
												<Button variant="secondary" aria-label={`Revoke ${token.name || "unnamed token"}`} onClick={() => setRevoking(token)}>Revoke</Button>
											) : null}
										</td>
									</tr>
								))}
							</tbody>
						</table>
					)}
				</div>
			) : null}
			{minting ? <MintDialog onClose={() => setMinting(false)} onMinted={reload} /> : null}
			{revoking ? <RevokeDialog token={revoking} onClose={() => setRevoking(null)} onRevoked={() => { setRevoking(null); reload(); }} /> : null}
		</div>
	);
}

function MintDialog({ onClose, onMinted }: { onClose: () => void; onMinted: () => void }) {
	const write = useWrite();
	const nameId = useId();
	const ttlId = useId();
	const [name, setName] = useState("");
	const [ttl, setTtl] = useState(30 * day);
	const [busy, setBusy] = useState(false);
	const [error, setError] = useState<string | null>(null);
	const [minted, setMinted] = useState<MintedOperatorToken | null>(null);
	const [copied, setCopied] = useState(false);

	async function mint() {
		if (busy || !name.trim()) return;
		setBusy(true);
		setError(null);
		try {
			const result = await write(() => mintOperatorToken({ name: name.trim(), ttl_seconds: ttl }));
			setMinted(result);
			onMinted();
		} catch (err) {
			setError(asProblem(err).message);
		} finally {
			setBusy(false);
		}
	}

	async function copy() {
		if (!minted) return;
		try {
			await navigator.clipboard.writeText(minted.token);
			setCopied(true);
		} catch {
			setError("Clipboard unavailable. Select and copy the token manually.");
		}
	}

	return (
		<Dialog open onOpenChange={(open) => { if (!open && !busy && !minted) onClose(); }}>
			<DialogContent
				width={560}
				onInteractOutside={(event) => { if (busy || minted) event.preventDefault(); }}
				onEscapeKeyDown={(event) => { if (busy || minted) event.preventDefault(); }}
			>
				<DialogHeader title={minted ? "Token created" : "Mint an operator token"} />
				<DialogBody>
					{minted ? (
						<>
							<p className="text-secondary">Copy this secret now and store it securely. It cannot be retrieved again.</p>
							<textarea aria-label="Token secret" readOnly value={minted.token} rows={3} onFocus={(event) => event.target.select()} className="w-full resize-none rounded-control border border-strong bg-field-sunk p-2 type-mono-data" />
							<Button variant="secondary" className="self-start" onClick={copy}>{copied ? "Copied" : "Copy token"}</Button>
						</>
					) : (
						<>
							<p className="text-secondary">This credential has full operator permissions. Prefer a short lifetime and store the secret securely.</p>
							<label htmlFor={nameId} className="flex flex-col gap-1">
								Name
								<input id={nameId} className={fieldClass} value={name} onChange={(event) => setName(event.target.value)} disabled={busy} />
							</label>
							<label htmlFor={ttlId} className="flex flex-col gap-1">
								Lifetime
								<select id={ttlId} className={fieldClass} value={ttl} onChange={(event) => setTtl(Number(event.target.value))} disabled={busy}>
									<option value={day}>24 hours</option>
									<option value={7 * day}>7 days</option>
									<option value={30 * day}>30 days</option>
									<option value={90 * day}>90 days</option>
									<option value={0}>No expiration</option>
								</select>
							</label>
						</>
					)}
					{error ? <p role="alert" className="text-status-critical-fg">{error}</p> : null}
				</DialogBody>
				<DialogFooter>
					{minted ? <Button onClick={onClose}>Done</Button> : (
						<>
							<Button variant="secondary" disabled={busy} onClick={onClose}>Cancel</Button>
							<Button disabled={busy || !name.trim()} onClick={mint}>{busy ? "Minting…" : "Mint token"}</Button>
						</>
					)}
				</DialogFooter>
			</DialogContent>
		</Dialog>
	);
}

function RevokeDialog({ token, onClose, onRevoked }: { token: OperatorToken; onClose: () => void; onRevoked: () => void }) {
	const write = useWrite();
	const [busy, setBusy] = useState(false);
	const [error, setError] = useState<string | null>(null);

	async function revoke() {
		if (busy) return;
		setBusy(true);
		setError(null);
		try {
			await write(() => revokeOperatorToken(token.id));
			onRevoked();
		} catch (err) {
			const problem = asProblem(err);
			if (problem.type === ProblemType.alreadyRevoked) onRevoked();
			else setError(problem.message);
		} finally {
			setBusy(false);
		}
	}

	return (
		<Dialog open onOpenChange={(open) => { if (!open && !busy) onClose(); }}>
			<DialogContent width={480} onInteractOutside={(event) => { if (busy) event.preventDefault(); }} onEscapeKeyDown={(event) => { if (busy) event.preventDefault(); }}>
				<DialogHeader title="Revoke this operator token?" />
				<DialogBody>
					<p className="text-secondary">Revoking {token.name || "this token"} permanently blocks future API requests using this credential. Automation using it may stop working.</p>
					{error ? <p role="alert" className="text-status-critical-fg">{error}</p> : null}
				</DialogBody>
				<DialogFooter>
					<Button variant="secondary" disabled={busy} onClick={onClose}>Cancel</Button>
					<Button variant="destructive" disabled={busy} onClick={revoke}>{busy ? "Revoking…" : "Revoke token"}</Button>
				</DialogFooter>
			</DialogContent>
		</Dialog>
	);
}
