import { type ReactNode, useId } from "react";
import { Navigate, NavLink, useParams } from "react-router";
import { useMe } from "@/auth/SessionProvider";
import { permissionsFor } from "@/auth/permissions";
import { ExternalOperators, ExternalAudit } from "@/routes/settings/ExternalOperators";
import { OIDCProvider } from "@/routes/settings/OIDCProvider";
import { OperatorTokens } from "@/routes/settings/OperatorTokens";
import { settingsGroups, settingsLabel, settingsPath } from "@/routes/settings/sections";
import { type Theme, useTheme } from "@/theme/ThemeProvider";

const descriptions: Record<string, string> = {
	general: "Installation and operator information.",
	appearance: "Preferences stored in this browser.",
	authentication: "Sign-in methods and current authentication capabilities.",
	users: "Operator accounts and access permissions.",
	"api-tokens": "Manage credentials for API automation.",
	certificates: "Control-plane and agent certificate configuration.",
	retention: "Retention of collected data.",
	notifications: "Operational alerts and external integrations.",
	audit: "Review administrative activity.",
	system: "Control-plane identity and version information.",
};

const unavailable: Record<string, string> = {
	certificates: "Certificate management is not exposed by this console. Configure certificates on the control-plane host.",
	retention: "Retention settings are not editable in this console.",
	notifications: "Notification configuration has not been implemented in this console.",
};

export function Settings() {
	const { section = "general" } = useParams();
	const title = settingsLabel(section);
	const me = useMe();
	const admin = permissionsFor(me).administrator;
	if (!title) return <Navigate to="/settings" replace />;
	return (
		<div className="flex min-h-full flex-1 flex-col gap-5 px-4 py-5 sm:px-8">
			<div className="space-y-1">
				<h1 className="type-page-title text-primary">Settings</h1>
				<p className="text-secondary">Administration and console preferences.</p>
			</div>
			<div className="flex flex-col items-start gap-6 lg:flex-row">
				<nav aria-label="Settings sections" className="w-full shrink-0 space-y-4 rounded-panel border border-overlay bg-card p-3 lg:w-[224px]">
					{settingsGroups.map((group) => (
						<div key={group.label} className="space-y-1">
							<h2 className="px-2 type-meta-label text-tertiary">{group.label}</h2>
							<div className="grid grid-cols-2 gap-1 sm:grid-cols-3 lg:grid-cols-1">
								{group.items.filter((item) => admin || !["authentication", "api-tokens", "certificates", "retention", "notifications", "audit"].includes(item.id)).map((item) => (
									<NavLink
										key={item.id}
										to={settingsPath(item.id)}
										end
										className={() => `rounded-control px-2 py-1.5 type-dense hover:bg-wash-hover focus-visible:focus-ring ${section === item.id ? "bg-wash-selected text-primary" : "text-secondary"}`}
									>
										{item.label}
									</NavLink>
								))}
							</div>
						</div>
					))}
				</nav>
				<div className="w-full min-w-0 max-w-[1280px] flex-1 space-y-4">
					<header className="space-y-1">
						<h2 className="type-page-title text-primary">{title}</h2>
						<p className="text-secondary">{descriptions[section]}</p>
					</header>
					{!admin && ["authentication", "api-tokens", "certificates", "retention", "notifications", "audit"].includes(section) ? (
						<Section title="Administrator access required" description="Your current role cannot manage this section."><p className="p-4 text-secondary">Contact your administrator to request access.</p></Section>
					) : <SettingsContent key={section} section={section} />}
				</div>
			</div>
		</div>
	);
}

function SettingsContent({ section }: { section: string }) {
	switch (section) {
		case "general":
			return <General />;
		case "appearance":
			return <Appearance />;
		case "authentication":
			return <Authentication />;
		case "users":
			return <UsersAndRoles />;
		case "api-tokens":
			return <OperatorTokens />;
		case "audit":
			return <ExternalAudit />;
		case "system":
			return <SystemInformation />;
		default:
			return (
				<Section title="Not available in the console" description="No changes can be made from this section yet.">
					<p className="px-4 py-4 text-secondary">{unavailable[section]}</p>
				</Section>
			);
	}
}

function General() {
	const me = useMe();
	return (
		<>
			<Section title="Installation" description="Information returned by the control plane.">
				<Row label="Site">{me.site || "Not specified"}</Row>
				<Row label="Control plane version">
					<span className="type-mono-sm">{me.version || "Not reported"}</span>
				</Row>
			</Section>
			<Section title="Operator" description="The current authenticated operator.">
				<Row label="Display name">{me.display_name ?? "Operator"}</Row>
				<Row label="Authorization">{roleLabel(me.role, Boolean(me.issuer))}</Row>
				{me.issuer ? <Row label="Identity issuer">{me.issuer}</Row> : null}
				{me.subject ? <Row label="Identity subject"><span className="type-mono-sm">{me.subject}</span></Row> : null}
			</Section>
		</>
	);
}

function Appearance() {
	const { theme, setTheme } = useTheme();
	const themeId = useId();
	return (
		<Section title="Theme" description="The preference applies to this browser only.">
			<Row label={<label htmlFor={themeId}>Theme</label>}>
				<select
					id={themeId}
					value={theme}
					onChange={(event) => setTheme(event.target.value as Theme)}
					className="h-control min-w-[112px] rounded-control border border-strong bg-control-raised px-2 text-primary focus-visible:focus-ring"
				>
					<option value="light">Light</option>
					<option value="dark">Dark</option>
				</select>
			</Row>
		</Section>
	);
}

function Authentication() {
	return (
		<>
		<Section title="Sign-in" description="Local emergency sign-in remains available. SSO is an opt-in lab feature.">
			<Row label="Sign-in method">Local operator password</Row>
			<Row label="Authorization">Assigned application role</Row>
			<Row label="Role-based access">Enabled (lab)</Row>
			<div className="space-y-2 px-4 py-3 text-secondary">
				<p>To change the operator password, run this command on the control-plane host with the required database access:</p>
				<code className="block overflow-x-auto rounded-control border border-hairline bg-field-sunk p-2 type-mono-sm text-primary">
					nolateral operator set-password
				</code>
			</div>
		</Section>
		<OIDCProvider />
		</>
	);
}

function roleLabel(role: string | undefined, external: boolean) {
	if (role === "administrator" || (!role && !external)) return "Administrator";
	if (role === "policy_operator") return "Policy Operator";
	if (role === "viewer") return "Viewer";
	return "Unknown";
}

function UsersAndRoles() {
	const me = useMe();
	return (
		<>
			<Section title="Current identity" description="Effective role enforced by the control plane.">
				<Row label="Display name">{me.display_name ?? "Operator"}</Row>
				<Row label="Role">{roleLabel(me.role, Boolean(me.issuer))}</Row>
				<Row label="Identity source">{me.issuer ? "OpenID Connect" : "Local operator"}</Row>
			</Section>
			<Section title="Application roles" description="Assign roles in your identity provider. The highest recognized assigned role wins.">
				{[
					["Administrator", "Innerwall.Admin", "Full operator access, including authentication and token management."],
					["Policy Operator", "Innerwall.PolicyOperator", "Read access, policy and workload changes. No credential management."],
					["Viewer", "Innerwall.Viewer", "Read access, selector previews and policy dry runs. No configuration changes."],
				].map(([label, value, detail]) => (
					<div key={value} className="space-y-1 px-4 py-3">
						<div className="flex flex-wrap justify-between gap-2"><span className="type-dense-strong">{label}</span><code className="type-mono-sm text-secondary">{value}</code></div>
						<p className="text-secondary">{detail}</p>
					</div>
				))}
			</Section>
			{permissionsFor(me).administrator ? <ExternalOperators /> : <Section title="User management" description="Assignments remain managed by the identity provider."><p className="p-4 text-secondary">Only administrators can manage external users and sessions.</p></Section>}
		</>
	);
}

function SystemInformation() {
	const me = useMe();
	return (
		<Section title="Control plane" description="Metadata from the authenticated identity endpoint.">
			<Row label="Site">{me.site || "Not specified"}</Row>
			<Row label="Version"><span className="type-mono-sm">{me.version || "Not reported"}</span></Row>
			<Row label="Operator API"><span className="type-mono-sm">/api/v1</span></Row>
		</Section>
	);
}

function Section({
	title,
	description,
	children,
}: {
	title: string;
	description: string;
	children: ReactNode;
}) {
	return (
		<section className="overflow-hidden rounded-panel border border-overlay bg-card">
			<div className="space-y-1 border-b border-hairline px-4 py-3">
				<h3 className="type-dense-strong text-primary">{title}</h3>
				<p className="type-caption text-secondary">{description}</p>
			</div>
			<div className="divide-y divide-hairline">{children}</div>
		</section>
	);
}

function Row({ label, children }: { label: ReactNode; children: ReactNode }) {
	return (
		<div className="flex min-h-row-pitch flex-wrap items-center justify-between gap-2 px-4 py-2">
			<span className="text-secondary">{label}</span>
			<div className="min-w-0 break-words text-primary">{children}</div>
		</div>
	);
}
