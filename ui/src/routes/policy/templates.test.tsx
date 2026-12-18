import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it } from "vitest";
import { freshInstall, mockSurface, operator, renderApp } from "@/test/harness";

const path = "/api/v1/policy-templates";
it("creates a draft without publishing policy", async () => {
	const { calls } = mockSurface([
		{ method: "GET", path, reply: { status: 200, json: [] } },
		{ method: "POST", path, reply: { status: 201, json: {} } },
		...freshInstall,
	]);
	renderApp("/policy/templates");
	await userEvent.click(await screen.findByRole("button", { name: "New template" }));
	await userEvent.type(screen.getByLabelText("Name"), "Baseline");
	await userEvent.click(screen.getByRole("button", { name: "Save draft" }));
	await waitFor(() => expect(calls.filter(c => c.method !== "GET")).toEqual([
		{ method: "POST", path, body: { name: "Baseline", description: "", ruleset_ids: [], workload_ids: [] } },
	]));
});

it("does not offer draft editing to viewers", async () => {
	mockSurface([
		{ method: "GET", path: "/api/v1/me", reply: { status: 200, json: { ...operator, role: "viewer" } } },
		{ method: "GET", path, reply: { status: 200, json: [{ id: "t1", name: "Baseline", description: "", version: "1", ruleset_ids: [], workload_ids: [] }] } },
		...freshInstall,
	]);
	renderApp("/policy/templates");
	expect(await screen.findByRole("heading", { name: "Baseline" })).toBeInTheDocument();
	expect(screen.queryByRole("button", { name: "New template" })).not.toBeInTheDocument();
	expect(screen.queryByRole("button", { name: "Edit Baseline" })).not.toBeInTheDocument();
});

it("shows read-only impact and checks a previous snapshot revision for viewers", async () => {
	const rule = { id: "rule/tcp", protocol: "tcp", ports: [{ start: 443, end: 443 }], peer_cidrs: ["10.0.0.0/24"], sets: [] };
	const workload = { id: "host", hostname: "web-1", labels: {} };
	const { calls } = mockSurface([
		{ method: "GET", path: "/api/v1/me", reply: { status: 200, json: { ...operator, role: "viewer" } } },
		{ method: "GET", path, reply: { status: 200, json: [] } },
		{ method: "GET", path: path + "/preview", reply: (_body, query) => ({ status: 200, json: {
			diff: { state_version: query.has("state_version") ? "r2" : "r1", stale: query.has("state_version"), workloads: [{ workload, version: 1, mode: null, added: [rule], removed: [], changed: [] }] },
			future: [{ workload, mode: "visibility", rules: [rule], sources: [] }],
			overlaps: [{ workload_id: "host", rule_id: "rule/tcp", other_rule_id: "other/tcp" }],
			warnings: [],
		} }) },
		...freshInstall,
	]);
	renderApp("/policy/templates");
	await userEvent.click(await screen.findByRole("button", { name: "Generate preview" }));
	expect(await screen.findByRole("heading", { name: "Impact Preview" })).toBeInTheDocument();
	expect(screen.getByText("Added:")).toBeInTheDocument();
	expect(screen.getByRole("heading", { name: "Future Policy" })).toBeInTheDocument();
	expect(screen.getByTitle("other/tcp")).toHaveTextContent("other/tcp");
	await userEvent.click(screen.getByRole("button", { name: "Check revision and refresh" }));
	expect(await screen.findByText(/Previous preview is stale/)).toBeInTheDocument();
	expect(calls.some(c => c.path === path + "/preview?state_version=r1")).toBe(true);
	expect(calls.every(c => c.method === "GET")).toBe(true);
});

it("refreshes template cards and uses authored rule descriptions for overlaps", async () => {
	let changed = false;
	const template = { id: "t1", name: "Baseline", description: "", version: "1", ruleset_ids: ["rs1", "rs2"], workload_ids: ["host"] };
	const workload = { id: "host", hostname: "web-1", labels: {} };
	const rule = { id: "r1/tcp", protocol: "tcp", ports: [{ start: 443, end: 443 }], peer_cidrs: ["192.0.2.0/24"], sets: [] };
	const other = { ...rule, id: "r2/tcp", peer_cidrs: ["192.0.2.128/25"] };
	const { calls } = mockSurface([
		{ method: "GET", path, reply: () => ({ status: 200, json: [changed ? { ...template, version: "2", ruleset_ids: ["rs1"] } : template] }) },
		{ method: "GET", path: "/api/v1/rulesets", reply: { status: 200, json: {
			rulesets: [
				{ id: "rs1", name: "HTTPS", rules: [{ id: "r1", description: "Allow HTTPS" }] },
				{ id: "rs2", name: "Overlap", rules: [{ id: "r2", description: "Narrow HTTPS" }] },
			], state_version: "0",
		} } },
		{ method: "GET", path: path + "/preview", reply: (_body, query) => ({ status: 200, json: {
			diff: { state_version: changed ? "r2" : "r1", stale: query.get("state_version") === "r1" && changed, workloads: [{ workload, version: 1, mode: null, added: changed ? [rule] : [rule, other], removed: [], changed: [] }] },
			future: [{ workload, mode: "visibility", rules: changed ? [rule] : [rule, other], sources: [{ rule_id: rule.id, template_id: "t1", ruleset_id: "rs1" }] }],
			overlaps: changed ? [] : [{ workload_id: "host", rule_id: rule.id, other_rule_id: other.id }],
			warnings: [],
		} }) },
		...freshInstall,
	]);
	renderApp("/policy/templates");
	await userEvent.click(await screen.findByRole("button", { name: "Generate preview" }));
	expect(await screen.findByTitle("r1/tcp")).toHaveTextContent("Allow HTTPS (HTTPS) · TCP");
	expect(screen.getByTitle("r2/tcp")).toHaveTextContent("Narrow HTTPS (Overlap) · TCP");
	expect(screen.getByText("Baseline (ruleset HTTPS)")).toBeInTheDocument();
	expect(screen.getByText(/Version 1 · 2 rulesets/)).toBeInTheDocument();
	changed = true;
	await userEvent.click(screen.getByRole("button", { name: "Check revision and refresh" }));
	expect(await screen.findByText(/Previous preview is stale/)).toBeInTheDocument();
	expect(await screen.findByText(/Version 2 · 1 rulesets/)).toBeInTheDocument();
	expect(screen.getByText("Rulesets: HTTPS")).toBeInTheDocument();
	expect(screen.getByText("No matching overlaps found.")).toBeInTheDocument();
	expect(screen.queryByTitle("r2/tcp")).not.toBeInTheDocument();
	expect(calls.every(c => c.method === "GET")).toBe(true);
});

it("edits and removes saved flow proposals with the template version", async () => {
	const a = { id: "p1", workload_id: "host", direction: "inbound", action: "allow", remote_cidr: "192.0.2.1/32", protocol: "tcp", port: 443 };
	const b = { ...a, id: "p2", direction: "outbound", action: "block" };
	const template = { id: "t1", name: "Baseline", description: "", version: "1", ruleset_ids: [], workload_ids: [], draft_rules: [a, b] };
	const { calls } = mockSurface([
		{ method: "GET", path, reply: { status: 200, json: [template] } },
		{ method: "PUT", path: path + "/t1", reply: { status: 200, json: { ...template, version: "2" } } },
		...freshInstall,
	]);
	renderApp("/policy/templates");
	expect(await screen.findByRole("table", { name: "Saved flow proposals" })).toHaveTextContent("192.0.2.1/32");
	await userEvent.click(screen.getByRole("button", { name: "Edit Baseline" }));
	await userEvent.selectOptions(screen.getByLabelText("Action 1"), "block");
	await userEvent.click(screen.getByRole("button", { name: "Remove proposal 2" }));
	await userEvent.click(screen.getByRole("button", { name: "Save draft" }));
	await waitFor(() => expect(calls.filter(c => c.method !== "GET")).toEqual([{ method: "PUT", path: path + "/t1", body: { name: "Baseline", description: "", ruleset_ids: [], workload_ids: [], draft_rules: [{ ...a, action: "block" }] } }]));
});
