import { useState } from "react";
import {
	type DiscoveryResult,
	getOIDCConfig,
	testOIDCDiscovery,
} from "@/api/oidc";
import { LoadingRow, ProblemNotice } from "@/components/Problem";
import { Button } from "@/components/ui/button";
import { asProblem, useResource, useWrite } from "@/lib/resource";

export function OIDCProvider() {
	const { resource, reload } = useResource(getOIDCConfig, []);
	const write = useWrite();
	const [busy, setBusy] = useState(false);
	const [result, setResult] = useState<DiscoveryResult | null>(null);
	const [error, setError] = useState<string | null>(null);

	async function test() {
		if (busy) return;
		setBusy(true);
		setResult(null);
		setError(null);
		try {
			const discovery = await write(testOIDCDiscovery);
			setResult(discovery);
		} catch (err) {
			setError(asProblem(err).message);
		} finally {
			setBusy(false);
		}
	}

	return (
		<section className="overflow-hidden rounded-panel border border-overlay bg-card">
			<div className="space-y-1 border-b border-hairline px-4 py-3">
				<h3 className="type-dense-strong text-primary">OpenID Connect provider</h3>
				<p className="type-caption text-secondary">
					Provider discovery and opt-in lab sign-in. Admission requires an assigned Innerwall.Admin, Innerwall.PolicyOperator or Innerwall.Viewer app role.
				</p>
			</div>
			<div className="space-y-4 p-4">
				{resource.status === "loading" ? <LoadingRow what="OIDC configuration" /> : null}
				{resource.status === "error" ? (
					<ProblemNotice what="OIDC configuration" error={resource.error} onRetry={reload} />
				) : null}
				{resource.status === "ready" ? (
					<>
						<dl className="grid gap-3 sm:grid-cols-[160px_minmax(0,1fr)]">
							<dt className="text-secondary">Provider configuration</dt>
							<dd>{resource.data.configured ? resource.data.configuration_error ? "Invalid" : "Configured on host" : "Not configured"}</dd>
							<dt className="text-secondary">SSO login</dt>
							<dd>{resource.data.login_enabled ? "Enabled (lab)" : "Disabled"}</dd>
							<dt className="text-secondary">Issuer</dt>
							<dd className="break-all type-mono-sm">{resource.data.issuer || "Not set"}</dd>
							<dt className="text-secondary">Client ID</dt>
							<dd className="break-all type-mono-sm">{resource.data.client_id || "Not set"}</dd>
						</dl>
						{resource.data.configuration_error ? (
							<p className="text-secondary">{resource.data.configuration_error}</p>
						) : null}
						<p className="text-secondary">
							Configure issuer, client ID, HTTPS redirect URI, and client secret file on the control-plane host. Set INNERWALL_OIDC_ENABLED=true only after assigning the required app role. External sessions last at most 30 minutes and persist across restarts.
						</p>
						<code className="block overflow-x-auto rounded-control border border-hairline bg-field-sunk p-2 type-mono-sm">https://login.microsoftonline.com/TENANT-GUID/v2.0</code>
						<Button onClick={test} disabled={busy || !resource.data.configured || Boolean(resource.data.configuration_error)}>
							{busy ? "Testing…" : "Test provider discovery"}
						</Button>
					</>
				) : null}
				{error ? <p role="alert" className="text-status-critical-fg">{error}</p> : null}
				{result ? (
					<div role="status" className="space-y-3 rounded-control border border-hairline p-3">
						{result.ok && result.metadata ? (
							<>
								<p className="text-status-ok-fg">Provider discovery passed.</p>
								<dl className="grid gap-2 sm:grid-cols-[160px_minmax(0,1fr)]">
									<dt className="text-secondary">Issuer</dt>
									<dd className="break-all type-mono-sm">{result.metadata.issuer}</dd>
									<dt className="text-secondary">Authorization endpoint</dt>
									<dd className="break-all type-mono-sm">{result.metadata.authorization_endpoint}</dd>
									<dt className="text-secondary">Token endpoint</dt>
									<dd className="break-all type-mono-sm">{result.metadata.token_endpoint}</dd>
									<dt className="text-secondary">Signing key location</dt>
									<dd className="break-all type-mono-sm">{result.metadata.jwks_uri}</dd>
									<dt className="text-secondary">PKCE S256</dt>
									<dd>{result.metadata.pkce_s256_advertised ? "Advertised" : "Not advertised"}</dd>
								</dl>
								<p className="text-secondary">This verifies metadata only, not client credentials, signing keys or user access.</p>
							</>
						) : (
							<p className="text-status-critical-fg">{result.error || "Provider discovery failed."}</p>
						)}
					</div>
				) : null}
			</div>
		</section>
	);
}
