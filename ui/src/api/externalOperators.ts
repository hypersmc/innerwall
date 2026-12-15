import { request, withQuery } from "./client";
import type { components, operations } from "./generated";

export type ExternalUser = components["schemas"]["ExternalUser"];
export type ExternalSession = components["schemas"]["ExternalSession"];
export type ExternalAuditEvent = components["schemas"]["ExternalAuditEvent"];

export const listExternalUsers = (offset: number): Promise<operations["listExternalUsers"]["responses"][200]["content"]["application/json"]> =>
	request("GET", withQuery("/external-users", { offset }));
export const listExternalSessions = (offset: number): Promise<operations["listExternalSessions"]["responses"][200]["content"]["application/json"]> =>
	request("GET", withQuery("/external-sessions", { offset }));
export const listExternalAudit = (offset: number): Promise<operations["listExternalAudit"]["responses"][200]["content"]["application/json"]> =>
	request("GET", withQuery("/external-audit", { offset }));
export const setExternalUserStatus = (id: string, disabled: boolean): Promise<void> =>
	request("PUT", "/external-users/" + encodeURIComponent(id), { disabled });
export const revokeExternalSession = (id: string): Promise<void> =>
	request("DELETE", "/external-sessions/" + encodeURIComponent(id));
