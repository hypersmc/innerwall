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
	expect(screen.getByText(/overlaps other\/tcp/)).toBeInTheDocument();
	await userEvent.click(screen.getByRole("button", { name: "Check revision and refresh" }));
	expect(await screen.findByText(/Previous preview is stale/)).toBeInTheDocument();
	expect(calls.some(c => c.path === path + "/preview?state_version=r1")).toBe(true);
	expect(calls.every(c => c.method === "GET")).toBe(true);
});
