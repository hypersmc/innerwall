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
