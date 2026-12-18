import { request, withQuery } from "./client";
import type { components } from "./generated";

export type DraftFlowRule = components["schemas"]["DraftFlowRule"];
export type PolicyTemplate = components["schemas"]["PolicyTemplate"];
export type TemplateInput = components["schemas"]["PolicyTemplateInput"];

export const listTemplates = () => request<PolicyTemplate[]>("GET", "/policy-templates");
export const createTemplate = (input: TemplateInput) =>
	request<PolicyTemplate>("POST", "/policy-templates", input);
export const updateTemplate = (template: PolicyTemplate, input: TemplateInput) =>
	request<PolicyTemplate>("PUT", `/policy-templates/${encodeURIComponent(template.id)}`, input, {
		"If-Match": `"${template.version}"`,
	});
export const deleteTemplate = (template: PolicyTemplate) =>
	request<void>("DELETE", `/policy-templates/${encodeURIComponent(template.id)}`, undefined, {
		"If-Match": `"${template.version}"`,
	});

export type TemplatePreview = components["schemas"]["TemplatePreview"];
export const previewTemplates = (stateVersion?: string) =>
	request<TemplatePreview>("GET", withQuery("/policy-templates/preview", { state_version: stateVersion }));

export type DraftSimulation = components["schemas"]["DraftSimulation"];
export const simulateDrafts = (query: { workload: string; direction: "inbound" | "outbound"; from: string; to: string; service?: string; remote_address?: string; inbound_default?: "allow" | "block"; outbound_default?: "allow" | "block" }) =>
	request<DraftSimulation>("GET", withQuery("/policy-templates/simulation", query));
