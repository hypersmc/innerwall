import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it } from "vitest";
import { freshInstall, mockSurface, operator, renderApp } from "@/test/harness";

it("shows conflicting saved proposals and historical verdicts separately for a viewer", async () => {
	const workload = { id: "host", hostname: "web-1", labels: {} };
	const { calls } = mockSurface([
		{ method: "GET", path: "/api/v1/me", reply: { status: 200, json: { ...operator, role: "viewer" } } },
		{ method: "GET", path: "/api/v1/workloads", reply: { status: 200, json: { workloads: [workload], next_cursor: null } } },
		{ method: "GET", path: "/api/v1/policy-templates", reply: { status: 200, json: [] } },
		{ method: "GET", path: "/api/v1/policy-templates/simulation", reply: (_body, query) => {
			expect(query.get("workload")).toBe("host");
			expect(query.get("direction")).toBe("outbound");
			expect(query.get("service")).toBe("udp/443");
			return { status: 200, json: {
				page: { workload, from: query.get("from"), to: query.get("to"), next_cursor: "older", flows: [
					{ id: 1, direction: "outbound", dst_address: "192.0.2.1", service: { protocol: "udp", port: 443 }, connection_count: 7, verdict: "observed" },
					{ id: 2, direction: "outbound", dst_address: "192.0.2.2", service: { protocol: "udp", port: 443 }, connection_count: 3, verdict: "observed" },
				] },
				results: [{ flow_id: 1, outcome: "conflict" }, { flow_id: 2, outcome: "no_proposal" }],
				groups: [{ direction: "outbound", remote_cidr: "192.0.2.1/32", protocol: "udp", port: 443, outcome: "conflict", matches: [
					{ template_id: "a", template_name: "Baseline", template_version: "1", rule_id: "r1", action: "allow" },
					{ template_id: "b", template_name: "Additional", template_version: "2", rule_id: "r2", action: "block" },
				] }],
			} };
		} },
		...freshInstall,
	]);
	renderApp("/policy/templates");
	await userEvent.selectOptions(await screen.findByLabelText("Direction"), "outbound");
	await userEvent.type(screen.getByLabelText("Service (optional)"), "udp/443");
	await userEvent.click(screen.getByRole("button", { name: "Run simulation" }));
	expect(await screen.findByText(/1 conflicting proposal group/)).toBeInTheDocument();
	expect(screen.getByText(/Partial sample/)).toBeInTheDocument();
	const groups = screen.getByRole("table", { name: "Saved proposal groups" });
	expect(within(groups).getByText("Baseline · v1 · allow")).toBeInTheDocument();
	expect(within(groups).getByText("Additional · v2 · block")).toBeInTheDocument();
	const traffic = screen.getByRole("table", { name: "Simulated traffic" });
	expect(within(traffic).getAllByText("observed")).toHaveLength(2);
	expect(within(traffic).getByText("Conflict")).toBeInTheDocument();
	expect(within(traffic).getByText("No proposal")).toBeInTheDocument();
	await userEvent.click(screen.getByRole("button", { name: /Conflict 1 flow windows/ }));
	expect(within(traffic).queryByText("192.0.2.2")).not.toBeInTheDocument();
	expect(calls.every(c => c.method === "GET")).toBe(true);
});

it("tests a precise remote using independent scenario defaults even with no observed traffic", async () => {
	const workload = { id: "host", hostname: "web-1", labels: {} };
	const { calls } = mockSurface([
		{ method: "GET", path: "/api/v1/workloads", reply: { status: 200, json: { workloads: [workload], next_cursor: null } } },
		{ method: "GET", path: "/api/v1/policy-templates", reply: { status: 200, json: [] } },
		{ method: "GET", path: "/api/v1/policy-templates/simulation", reply: (_body, query) => {
			expect(query.get("remote_address")).toBe("192.0.2.10");
			expect(query.get("service")).toBe("tcp/443");
			expect(query.get("inbound_default")).toBe("block");
			expect(query.get("outbound_default")).toBe("block");
			return { status: 200, json: {
				page: { workload, from: query.get("from"), to: query.get("to"), next_cursor: null, flows: [] },
				results: [], groups: [], state_version: "test",
				probe: { current: "unknown", current_mode: "visibility", future: "block", reason: "outbound scenario default", legacy_rule_ids: [] },
			} };
		} },
		...freshInstall,
	]);
	renderApp("/policy/templates");
	await userEvent.selectOptions(await screen.findByLabelText("Direction"), "outbound");
	await userEvent.type(screen.getByLabelText("Service (optional)"), "tcp/443");
	await userEvent.type(screen.getByLabelText("Remote destination IP"), "192.0.2.10");
	await userEvent.selectOptions(screen.getByLabelText("Outbound default"), "block");
	await userEvent.click(screen.getByRole("button", { name: "Run simulation" }));
	expect(await screen.findByText("Direct connection test")).toBeInTheDocument();
	expect(screen.getByText("outbound scenario default")).toBeInTheDocument();
	expect(screen.getByText(/Works even without recorded traffic/)).toBeInTheDocument();
	expect(calls.every(c => c.method === "GET")).toBe(true);
});
