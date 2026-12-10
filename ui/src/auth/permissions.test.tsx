import { cleanup, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, describe, expect, it } from "vitest";
import type { Me } from "@/api/schema";
import { Rail } from "@/routes/policy/Rail";
import { permissionsFor, PermissionsProvider } from "./permissions";

afterEach(cleanup);

const base: Me = {
	display_name: "Test",
	site: "lab",
	gateway_address: null,
	version: "test",
};

describe("operator permissions", () => {
	it("retains the local administrator and fails closed for an external identity without a role", () => {
		expect(permissionsFor(base)).toEqual({ administrator: true, canEdit: true });
		expect(permissionsFor({ ...base, issuer: "https://issuer.example", subject: "subject" })).toEqual({ administrator: false, canEdit: false });
	});

	it("maps assigned roles to editing capabilities", () => {
		expect(permissionsFor({ role: "viewer" })).toEqual({ administrator: false, canEdit: false });
		expect(permissionsFor({ role: "policy_operator" })).toEqual({ administrator: false, canEdit: true });
		expect(permissionsFor({ role: "administrator" })).toEqual({ administrator: true, canEdit: true });
	});

	it("keeps policy navigation available without the new-ruleset action for viewers", () => {
		render(
			<PermissionsProvider me={{ ...base, role: "viewer", issuer: "https://issuer.example", subject: "subject" }}>
				<MemoryRouter>
					<Rail rulesets={[]} current={null} creating={false} services={0} groups={0} />
				</MemoryRouter>
			</PermissionsProvider>,
		);
		expect(screen.queryByRole("link", { name: "Start a new ruleset" })).toBeNull();
		expect(screen.getByText("Service definitions")).toBeTruthy();
		expect(screen.getByText("Address groups")).toBeTruthy();
	});

	it("keeps authoring available to policy operators", () => {
		render(
			<PermissionsProvider me={{ ...base, role: "policy_operator", issuer: "https://issuer.example", subject: "subject" }}>
				<MemoryRouter>
					<Rail rulesets={[]} current={null} creating={false} services={0} groups={0} />
				</MemoryRouter>
			</PermissionsProvider>,
		);
		expect(screen.getByRole("link", { name: "Start a new ruleset" })).toBeTruthy();
	});
});
