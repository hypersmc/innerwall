// Generated from api/openapi.yaml by scripts/generate-api.mjs. Do not edit.

export interface paths {
    "/address-groups": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** Every address group. */
        get: operations["listAddressGroups"];
        put?: never;
        /**
         * Create an address group.
         * @description CIDRs are persisted in canonical masked form, without duplicates.
         */
        post: operations["createAddressGroup"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/address-groups/{id}": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description The object's id. */
                id: components["parameters"]["id"];
            };
            cookie?: never;
        };
        /** One address group. */
        get: operations["getAddressGroup"];
        /** Replace an address group's name and members. */
        put: operations["putAddressGroup"];
        post?: never;
        /** Delete an address group no rule references. */
        delete: operations["deleteAddressGroup"];
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/external-audit": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * List external identity administration events.
         * @description Administrator only. Pages contain up to 100 items.
         */
        get: operations["listExternalAudit"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/external-sessions": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * List active external sessions for the configured provider.
         * @description Administrator only. Pages contain up to 100 items.
         */
        get: operations["listExternalSessions"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/external-sessions/{id}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        /**
         * Revoke an external session.
         * @description Administrator only. Disabling an account also revokes its sessions.
         */
        delete: operations["revokeExternalSession"];
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/external-users": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * List known external operators.
         * @description Administrator only. Pages contain up to 100 items.
         */
        get: operations["listExternalUsers"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/external-users/{id}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        /**
         * Enable or disable an external operator.
         * @description Administrator only. Disabling an account also revokes its sessions.
         */
        put: operations["setExternalUserStatus"];
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/flows": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * One page of a workload's stored flow windows.
         * @description There is no unbounded form; `workload` is required.
         */
        get: operations["getFlows"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/flows/gaps": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * The evidence gaps of a workload set intersecting a range.
         * @description Intervals in which a workload's flow evidence is known to be
         *     incomplete: the kernel dropped events because a source fell behind,
         *     a source was down, the agent's buffer dropped windows while the
         *     control plane was unreachable, the connection table held more
         *     entries at subscribe than the agent processes, or the agent itself
         *     was silent for longer than the telemetry-liveness allowance and the
         *     silence was never covered by late-delivered windows (the one kind
         *     the control plane derives itself). What was lost cannot
         *     be recovered; the interval bounds it. A gap `[from, to)` is returned
         *     when it intersects the range, an instantaneous one when its instant
         *     lies in it. Newest first, at most `limit`, with `truncated` set when
         *     more exist. A range whose evidence has a gap in it is not complete
         *     evidence for any verdict drawn from it.
         */
        get: operations["getFlowGaps"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/flows/rollup": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * A grouped rollup of stored flow windows.
         * @description One of a closed set of named groupings over the windows in a range,
         *     aggregated in the store and bounded: at most `limit` groups in the
         *     requested order, with the totals of the whole and `truncated` set when
         *     more groups exist. `effective_from` and `effective_to` are the bounds
         *     of the windows actually covered, null when none were. Peers are what
         *     ingestion resolved and stored; only the current display name of a
         *     stored identity is added.
         */
        get: operations["getFlowsRollup"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/me": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** The authenticated operator, the site label, the advertised agent gateway address, and the control plane's version. */
        get: operations["getMe"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/mode-changes": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Change the enforcement mode of a set of workloads.
         * @description Exactly one of `selector` or `workload_ids` selects the set;
         *     `expected_match_count` is required and must equal what the selection
         *     resolves to on the control plane, otherwise the change is refused as
         *     `409 match-count-mismatch` with both numbers (preview the selector
         *     first). In one transaction the control plane resolves the selection
         *     through the renderer's own scope match, records the intent as the set
         *     it resolved to, flips the desired mode of exactly that set by id, and
         *     renders, so a label change committed meanwhile cannot move the set.
         *     The response acknowledges the recorded intent and says nothing about
         *     convergence, which is observed on the workload reads as applied
         *     version against latest.
         *
         *     A change to enforced is not checked against any evidence and asks
         *     for no acknowledgment: the simulation review in the console is where
         *     the evidence is weighed, and this operation applies the mode as
         *     asked.
         */
        post: operations["createModeChange"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/oidc/callback": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** Complete a browser-bound OIDC authorization flow. */
        get: operations["completeOIDCLogin"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/oidc/config": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** Read host-provisioned OIDC discovery settings. */
        get: operations["getOIDCConfig"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/oidc/discovery": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Check discovery metadata at the host-configured issuer.
         * @description Does not authenticate an external user, issue a session or verify application credentials.
         */
        post: operations["testOIDCDiscovery"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/oidc/start": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** Begin a browser-bound OIDC authorization flow. */
        get: operations["startOIDCLogin"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/oidc/status": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** Check whether lab OIDC sign-in is configured. */
        get: operations["getOIDCLoginStatus"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator-tokens": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** Every operator token, prefix and metadata only. */
        get: operations["listOperatorTokens"];
        put?: never;
        /**
         * Mint an operator token for automation.
         * @description The secret is in this response and nowhere else, ever. It is presented as a bearer credential and resolves to the same principal a session does.
         */
        post: operations["mintOperatorToken"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/operator-tokens/{id}": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description The object's id. */
                id: components["parameters"]["id"];
            };
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        /**
         * Revoke an operator token.
         * @description Revocation, not deletion; the token stays listed as revoked and no longer authenticates.
         */
        delete: operations["revokeOperatorToken"];
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/policies/render-dryrun": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Render a hypothetical policy set and report what would change, persisting nothing.
         * @description The request carries the complete set of rulesets as they would be
         *     authored (services and address groups are the persisted ones,
         *     referenced by id or name) and, optionally, the `state_version` the
         *     author read before editing. The control plane admits the set exactly
         *     as a write would, renders it against persisted state read as one
         *     consistent snapshot, diffs every workload's result against its
         *     persisted rendered policy through the same delta implementation the
         *     sync stream uses, and discards everything. No lock is held and no
         *     version moves. A ruleset or rule without an id is given a fresh one,
         *     as a create would, so the result is what saving the set would render;
         *     such ids are new on every call and name nothing persisted. `stale` is
         *     set when the request named a state version other than the one
         *     computed against.
         */
        post: operations["renderDryRun"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/policy-templates": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * List policy template drafts.
         * @description Lists controller-side drafts without publishing policy.
         */
        get: operations["listTemplates"];
        put?: never;
        /**
         * Create a policy template draft.
         * @description Stores draft intent without rendering policy.
         */
        post: operations["createTemplate"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/policy-templates/{id}": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description The object's id. */
                id: components["parameters"]["id"];
            };
            cookie?: never;
        };
        /** Read a policy template draft. */
        get: operations["getTemplate"];
        /**
         * Replace a policy template draft.
         * @description Replaces draft membership without publishing policy.
         */
        put: operations["putTemplate"];
        post?: never;
        /** Delete an unassigned policy template draft. */
        delete: operations["deleteTemplate"];
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/policy-templates/preview": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * Preview saved policy template drafts.
         * @description Hypothetical inbound policy and changes to desired state; never publishes or changes enforcement.
         */
        get: operations["previewTemplates"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/policy-templates/simulation": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * Evaluate saved flow proposals against recorded traffic.
         * @description Read-only sample of up to 500 flow windows and scoped proposal groups; not a firewall verdict.
         */
        get: operations["simulateDrafts"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/provisioning-tokens": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * Every provisioning token, prefix and metadata only.
         * @description A secret is never listed; its digest and a listing prefix are stored. A token minted before the prefix was kept lists a null prefix.
         */
        get: operations["listProvisioningTokens"];
        put?: never;
        /**
         * Mint a provisioning token.
         * @description The secret is in this response and nowhere else, ever. A token assigns its labels to every workload it enrolls and may enroll any number while valid.
         */
        post: operations["mintProvisioningToken"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/provisioning-tokens/{id}": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description The object's id. */
                id: components["parameters"]["id"];
            };
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        /**
         * Revoke a provisioning token.
         * @description Revocation, not deletion; the token stays listed as revoked. Future enrollments with it are refused; workloads it already enrolled are untouched.
         */
        delete: operations["revokeProvisioningToken"];
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/rulesets": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * Every ruleset, and the version of the state a policy editor authors against.
         * @description `state_version` is a digest of everything a render reads: each
         *     workload's labels, addresses, and mode, and each authored object's
         *     last write. The rulesets and `state_version` are read from one
         *     consistent snapshot, so the version describes exactly the rulesets
         *     returned. A dry run reports the version it computed against, so an
         *     editor that started from this value can tell when the state moved.
         */
        get: operations["listRulesets"];
        put?: never;
        /**
         * Create a ruleset with its rules.
         * @description The whole ruleset is admitted before anything is persisted, and every workload is rendered after.
         */
        post: operations["createRuleset"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/rulesets/{id}": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description The object's id. */
                id: components["parameters"]["id"];
            };
            cookie?: never;
        };
        /** One ruleset with its rules. */
        get: operations["getRuleset"];
        /**
         * Replace a ruleset and all of its rules.
         * @description A rule that keeps its id keeps its `created_at`, and its `updated_at` and version move only when the rule itself changed; a rule without an id is new.
         */
        put: operations["putRuleset"];
        post?: never;
        /** Delete a ruleset and its rules. */
        delete: operations["deleteRuleset"];
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/rulesets/{id}/rules": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description The object's id. */
                id: components["parameters"]["id"];
            };
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Add one rule to a ruleset.
         * @description The ruleset is written as a unit, conditioned on the version it was read at inside the control plane, so a concurrent edit is refused rather than overwritten. Findings are relative to the rule.
         */
        post: operations["createRule"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/rulesets/{id}/rules/{rule_id}": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description The object's id. */
                id: components["parameters"]["id"];
                /** @description The rule's id. */
                rule_id: string;
            };
            cookie?: never;
        };
        /** One rule. */
        get: operations["getRule"];
        /** Replace one rule, conditioned on the rule's own version. */
        put: operations["putRule"];
        post?: never;
        /** Remove one rule, conditioned on the rule's own version. */
        delete: operations["deleteRule"];
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/selectors/preview": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * What a selector resolves to now.
         * @description Read-only in effect; a POST because the selector is a structured body. The resolution is the same one a mode change uses, so a preview and the change it precedes cannot differ.
         */
        post: operations["previewSelector"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/services": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** Every named service. */
        get: operations["listServices"];
        put?: never;
        /** Create a named service. */
        post: operations["createService"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/services/{id}": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description The object's id. */
                id: components["parameters"]["id"];
            };
            cookie?: never;
        };
        /** One service. */
        get: operations["getService"];
        /** Replace a service's name and entries. */
        put: operations["putService"];
        post?: never;
        /** Delete a service no rule references. */
        delete: operations["deleteService"];
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/session": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Log in with the operator password.
         * @description The one endpoint reachable without a credential. On success a session
         *     cookie is set (unreadable by scripts, TLS only, not sent cross-site)
         *     with a fixed seven-day lifetime, and the operator is returned. A
         *     control plane with no password refuses with `403 no-password` and
         *     never offers to set one. Attempts are throttled per source address;
         *     beyond the limit the answer is `429 too-many-attempts` with
         *     `Retry-After`.
         */
        post: operations["createSession"];
        /**
         * Log out.
         * @description Revokes the session the request authenticated with, if it was a session, and clears the cookie either way.
         */
        delete: operations["deleteSession"];
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/workloads": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * One page of the fleet in fleet order.
         * @description Fleet order is the order the fleet screen shows: the workloads needing
         *     attention first (degraded or enforcement removed, offline, pending,
         *     synced), most recently seen first within a rank. A workload whose
         *     `health.owned_table.state` is `absent` ranks with the degraded ones
         *     whatever its `sync.state`, so every such workload precedes the first
         *     row that is neither degraded nor absent. Retired workloads are outside
         *     that ordering and outside the default list; `lifecycle=retired` lists
         *     them instead, most recently retired first.
         */
        get: operations["listWorkloads"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/workloads/{id}": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description The workload's id. */
                id: components["parameters"]["workloadID"];
            };
            cookie?: never;
        };
        /** One workload, in the shape the list uses. */
        get: operations["getWorkload"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/workloads/{id}/labels": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description The workload's id. */
                id: components["parameters"]["workloadID"];
            };
            cookie?: never;
        };
        /** A workload's labels, as the resource a label edit is conditioned on. */
        get: operations["getWorkloadLabels"];
        /**
         * Replace a workload's labels.
         * @description A label change moves the workload in and out of selectors, so the change renders; affected workloads' versions advance.
         */
        put: operations["putWorkloadLabels"];
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/workloads/{id}/rendered-policy": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description The workload's id. */
                id: components["parameters"]["workloadID"];
            };
            cookie?: never;
        };
        /**
         * The persisted rendered policy of one workload.
         * @description Configuration only, no counts; the console pairs it with a rollup. A workload with no persisted policy yet is reported at version zero with no rules.
         */
        get: operations["getRenderedPolicy"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/workloads/{id}/resend-snapshot": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description The workload's id. */
                id: components["parameters"]["workloadID"];
            };
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Direct a workload's agent to reconnect and receive a fresh snapshot.
         * @description Fires a reconnect directive toward the replica holding the workload's
         *     sync stream; the agent reconnects and its new stream begins with a
         *     snapshot. Delivery is best-effort by design and nothing waits for it:
         *     the response carries `last_snapshot_sent_at` as it stood when the
         *     directive was fired (null when no snapshot has been recorded), and
         *     the outcome is observed on a later read of the workload as
         *     `sync.last_snapshot_sent_at` advancing. The control plane writes that
         *     instant whenever it sends a snapshot, whatever the cause; this
         *     endpoint never writes it. A workload whose agent is offline, as the
         *     control plane last recorded it, is refused as `409 agent-offline`
         *     with the instant it was last seen. That judgment approximates
         *     whether a stream exists; it is not a presence check.
         */
        post: operations["resendSnapshot"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/workloads/{id}/retire": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description The workload's id. */
                id: components["parameters"]["workloadID"];
            };
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * Retire a workload, one way.
         * @description In one transaction the workload is stamped retired, its agent's open
         *     silence (no flow report for longer than two flow windows, with no
         *     heartbeat showing one agent process running through it) is stored as
         *     an `agent_silent` evidence gap ending at the retirement instant, and
         *     the policy is rendered: the workload's addresses leave every peer
         *     set, and only workloads whose rendered output changed advance a
         *     version. Its credential is refused from then on at renewal and at
         *     every agent call, and its live sync stream is ended, with nothing
         *     said to the agent about why. The workload stays readable by its id,
         *     and its flows and gaps stay readable. There is no un-retire: the
         *     host returns by enrolling again, which yields a new workload with no
         *     history. Retiring does not revoke the provisioning token that
         *     enrolled it. The same domain function serves
         *     `nolateral workload retire`.
         */
        post: operations["retireWorkload"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/workloads/counts": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /**
         * How many workloads the active fleet holds, in total, in each sync state, and with enforcement removed, and how many are retired.
         * @description Counted in one statement over the fleet as it stands, so the totals
         *     agree with each other; no client pages through the fleet to count
         *     it. A workload whose `health.owned_table.state` is `absent` counts
         *     in `removed` and in no sync state. Every sync state is present,
         *     zero included, and `total` is their sum plus `removed`. A retired
         *     workload counts in `retired` alone: in no sync state, not in
         *     `removed`, and not in `total`.
         */
        get: operations["countWorkloads"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
}
export type webhooks = Record<string, never>;
export interface components {
    schemas: {
        /**
         * @description Where a direction's desired revision stands against the revision its kernel enforces, as the agent read it back. committed — the kernel holds the desired revision the agent holds; not-activated — the agent holds a desired revision the kernel does not, and `reason` says why (a set or segment not yet held, a set below its floor, a kernel failure), while the revision installed before it keeps enforcing; unknown — the agent cannot say what its kernel holds, and `reason` says why.
         * @enum {string}
         */
        Activation: "committed" | "not-activated" | "unknown";
        /** @description A named set of CIDRs for peers that are not managed workloads. */
        AddressGroup: {
            cidrs: string[];
            created_at: components["schemas"]["Timestamp"];
            /** Format: uuid */
            id: string;
            name: string;
            updated_at: components["schemas"]["Timestamp"];
            version: components["schemas"]["Version"];
        };
        ConnectionDecision: {
            /** @enum {string} */
            current: "allow" | "block" | "unknown";
            current_mode: string;
            /** @enum {string} */
            future: "allow" | "block" | "conflict" | "unknown";
            legacy_rule_ids: string[];
            reason: string;
        };
        /** @description Summed counts of a group or of a whole rollup. */
        Counters: {
            byte_count: number;
            connection_count: number;
            /** @description Stored records. */
            flow_count: number;
        };
        /** @description One direction's desired state against the effective state the agent last reported for it, and the reconciliation pass reported with that effective state. The reconciliation pass is a field of its own: the sync state never reads it, so a workload whose effective state equals its desired state is synced while its pass is pending, running, incomplete or unknown. */
        DirectionSync: {
            /** @description The direction's desired state as rendered; null when none has been rendered. Its revision advances when the direction's rules, its mode or the floor of a set it references changes, and at no other time; a change of a set's members alone advances that set's generation. */
            desired: {
                mode: components["schemas"]["Mode"];
                rendered_at: components["schemas"]["Timestamp"];
                revision: number;
            } | null;
            /** @description The effective state the agent last reported for the direction, read back from its kernel; null when none has been reported. It is the latest report and outlives the stream that sent it, so an offline workload's is what its kernel held when it was last heard from (`reported_at`). */
            effective: {
                /**
                 * Format: date-time
                 * @description When the enforced revision was activated, read back from the kernel; null when none is.
                 */
                activated_at: string | null;
                activation: components["schemas"]["Activation"];
                /** @description The desired revision the agent holds, persisted on the host and not necessarily installed; 0 when it holds none. Behind `desired.revision`, something sent is not yet reported effective. */
                held_revision: number;
                /** @description The segments the held revision names that the agent does not hold. */
                missing_segment_ids: string[];
                /**
                 * @description The mode installed with that revision; null when the kernel holds none.
                 * @enum {string|null}
                 */
                mode: "visibility" | "simulation" | "enforced" | null;
                /** @description Why the held revision is not committed; set with not-activated and unknown, empty otherwise. */
                reason: string;
                reported_at: components["schemas"]["Timestamp"];
                /** @description The revision the kernel enforces; 0 when it holds none of this contract. */
                revision: number;
                /** @description The sets the held revision references that the agent does not hold at or above the floor the revision requires. While one is listed, the direction waits and the revision installed before keeps enforcing. */
                sets_behind_floor: {
                    /** @description The generation the held revision requires. */
                    floor: number;
                    /** @description The generation the agent holds; 0 when it holds none. */
                    held_generation: number;
                    /** @description What the set holds; null when the set is no longer persisted. */
                    peers: components["schemas"]["SetPeers"] | null;
                    set_id: string;
                }[];
            } | null;
            /** @description While the direction is simulated, the agent's estimate of the live connections promotion to enforced would interrupt, reported with its effective state; null when its last report carried none (the direction is not simulated, or no count has completed since its agent started or the direction entered simulation). */
            promotion_estimate: components["schemas"]["PromotionEstimate"] | null;
            /** @description The reconciliation pass over tracked connections that follows a restrictive change (a set member removed, a rule removed or narrowed, a move to enforced) while the direction is enforced, as the agent last reported it; null when the agent has run no pass and has none pending since it started. Rules applied (`effective.activation`) and reconciliation complete are reported apart. A pass is best effort: it says that restrictive rules are installed and that matching connections were targeted, subject to the completeness of its scan; it never says that every affected session has ended. Sessions end by timeout, not reset, and between the rule change and the pass existing sessions continue. */
            reconciliation: {
                /** @description The pass's counts as the agent reported them, in a fixed order: examined (tracked connections read and judged; every one is counted in exactly one of the others, so examined is their sum), retained (left as they are), skipped_system (carrying the management and system mark value), skipped_ambiguous (direction or peer not established, loopback and connections with no local endpoint on the target included), revoked (carrying the revoked mark value when the pass ended), revocations_failed (revoked-mark writes that failed, almost always because the connection had ended), deletions_attempted, deletions_succeeded and deletions_failed (deletions by connection id of revoked connections policy admits again, or of every revoked connection once the direction leaves enforced mode). Zero while the pass is pending or running. Read counts by name: a count the agent stops reporting is left out. */
                counts: {
                    name: string;
                    value: number;
                }[];
                /** @description How long the pass ran, `finished_at` less `started_at`, in whole milliseconds; null until it has finished. */
                duration_ms: number | null;
                /**
                 * Format: date-time
                 * @description When the pass ended; null while it is pending or running.
                 */
                finished_at: string | null;
                /** @description Why the pass is incomplete, in the agent's words; empty otherwise. */
                reason: string;
                /** @description The installed revision the pass judged connections against, or, while pending, the one it will judge against. A change of membership alone does not advance it, so two passes may name the same revision; `started_at` tells them apart. */
                revision: number;
                /**
                 * Format: date-time
                 * @description When the pass started; null while it is pending.
                 */
                started_at: string | null;
                state: components["schemas"]["ReconciliationState"];
            } | null;
        };
        DraftFlowRule: {
            /** @enum {string} */
            action: "allow" | "block";
            /** @enum {string} */
            direction: "inbound" | "outbound";
            /** Format: uuid */
            id?: string;
            port: number;
            protocol: components["schemas"]["Protocol"];
            remote_cidr: string;
            /** Format: uuid */
            workload_id: string;
        };
        DraftSimulation: {
            groups: {
                /** @enum {string} */
                direction: "inbound" | "outbound";
                matches: {
                    /** @enum {string} */
                    action: "allow" | "block";
                    /** Format: uuid */
                    rule_id: string;
                    /** Format: uuid */
                    template_id: string;
                    template_name: string;
                    template_version: string;
                }[];
                /** @enum {string} */
                outcome: "allow" | "block" | "conflict";
                port: number;
                protocol: components["schemas"]["Protocol"];
                remote_cidr: string;
            }[];
            page: components["schemas"]["FlowsPage"];
            probe?: components["schemas"]["ConnectionDecision"];
            results: {
                decision?: components["schemas"]["ConnectionDecision"];
                flow_id: number;
                /** @enum {string} */
                outcome: "allow" | "block" | "conflict" | "no_proposal";
            }[];
            state_version?: components["schemas"]["StateVersion"];
        };
        /** @description What rendering the hypothetical set would change, per workload. */
        DryRunResult: {
            stale: boolean;
            state_version: components["schemas"]["StateVersion"];
            /** @description Only workloads whose rendered policy would differ. */
            workloads: {
                added: components["schemas"]["RenderedRuleDelta"][];
                changed: {
                    after: components["schemas"]["RenderedRuleDelta"];
                    before: components["schemas"]["RenderedRuleDelta"];
                }[];
                mode: {
                    from: components["schemas"]["Mode"];
                    to: components["schemas"]["Mode"];
                } | null;
                removed: components["schemas"]["RenderedRuleDelta"][];
                /** @description The persisted version the diff is against; zero when none is rendered yet. */
                version: number;
                workload: components["schemas"]["WorkloadRef"];
            }[];
        };
        /** @description One protocol with the ports it permits. No ports means every port; a protocol without ports (icmp) lists none. */
        Entry: {
            ports?: string[];
            protocol: components["schemas"]["Protocol"];
        };
        /** @description One interval `[from, to)` in which a workload's flow evidence is known to be incomplete. */
        EvidenceGap: {
            /** @description Records, table entries, or observations lost, where known (a buffer overflow, a truncated dump, a window overflow, a rejected window); null for a kernel-side loss. */
            count: number | null;
            from: components["schemas"]["Timestamp"];
            /**
             * @description source_overrun — the kernel dropped events because a source's socket buffer was full.
             *     source_restart — a source was down between a failure and its next subscribe.
             *     buffer_overflow — the agent dropped closed windows while the control plane was unreachable.
             *     dump_truncated — the connection table held more entries at subscribe than the agent processes.
             *     window_overflow — the agent's open aggregation window held as many distinct keys as it may, and observations for new keys were dropped until it closed.
             *     window_rejected — the control plane refused a closed window as malformed, and the agent dropped it rather than retry it.
             *     table_removed — the agent's owned firewall table was gone from the kernel (the local kill switch), so nothing was observed or classified; reported in pieces, one with each window, while it lasts.
             *     agent_silent — the control plane received no flow report from the workload's agent for longer than the telemetry-liveness allowance, no window delivered afterwards covered the interval, and no heartbeat showed one agent process running through it: the agent process was down, or it lost what it would have reported. The one kind the control plane derives itself, from the receipt instants of consecutive reports and the agent process start its heartbeats imply.
             * @enum {string}
             */
            kind: "source_overrun" | "source_restart" | "buffer_overflow" | "dump_truncated" | "window_overflow" | "window_rejected" | "table_removed" | "agent_silent";
            /**
             * @description The flow source that lost the evidence; null for a loss that is not one source's (a buffer or window overflow, a rejected window, a removed table, or a silent agent).
             * @enum {string|null}
             */
            source: "conntrack" | "nflog" | null;
            to: components["schemas"]["Timestamp"];
            workload: components["schemas"]["WorkloadRef"];
        };
        /** @description The evidence gaps of a workload set intersecting a range, newest first. */
        EvidenceGaps: {
            from: components["schemas"]["Timestamp"];
            gaps: components["schemas"]["EvidenceGap"][];
            to: components["schemas"]["Timestamp"];
            /** @description More gaps intersect the range than were returned. */
            truncated: boolean;
        };
        ExternalAuditEvent: {
            action: string;
            actor_issuer: string;
            /** @enum {string} */
            actor_role: "administrator" | "policy_operator" | "viewer";
            actor_subject: string;
            id: number;
            /** Format: date-time */
            occurred_at: string;
            /** Format: uuid */
            target_id: string;
        };
        ExternalSession: {
            /** Format: date-time */
            created_at: string;
            display_name: string;
            /** Format: date-time */
            expires_at: string;
            /** Format: uuid */
            id: string;
            /** @enum {string} */
            role: "administrator" | "policy_operator" | "viewer";
            /** Format: uuid */
            user_id: string;
        };
        ExternalUser: {
            active_sessions: number;
            /** Format: date-time */
            created_at: string;
            disabled: boolean;
            display_name: string;
            /** Format: uuid */
            id: string;
            issuer: string;
            /** Format: date-time */
            last_login_at: string;
            /** @enum {string} */
            role: "administrator" | "policy_operator" | "viewer";
            subject: string;
        };
        /** @description One admission failure of a refused write. */
        Finding: {
            message: string;
            /** @description Where in the request body, e.g. `rules[1].peers[0].cidr`. */
            path: string;
            /** @description The stable name of the admission rule broken, e.g. `cidr`, `selector-empty`, `direction-outbound`. */
            rule: string;
        };
        /** @description One stored flow record of one reporting window, as ingestion resolved it. */
        Flow: {
            byte_count: number;
            connection_count: number;
            /** @enum {string} */
            direction: "inbound" | "outbound";
            dst_address: string;
            first_seen: components["schemas"]["Timestamp"];
            id: number;
            last_seen: components["schemas"]["Timestamp"];
            peer: components["schemas"]["PeerRef"];
            process_name?: string;
            rule: components["schemas"]["RuleRef"];
            service: components["schemas"]["ServiceKey"];
            src_address: string;
            verdict: components["schemas"]["Verdict"];
            window_end: components["schemas"]["Timestamp"];
            window_start: components["schemas"]["Timestamp"];
        };
        /** @description One page of a workload's stored windows, newest first. */
        FlowsPage: {
            flows: components["schemas"]["Flow"][];
            from: components["schemas"]["Timestamp"];
            next_cursor: string | null;
            to: components["schemas"]["Timestamp"];
            workload: components["schemas"]["WorkloadRef"];
        };
        /** @description Labels as a key to value object. A key is 1 to 63 ASCII letters, digits, `.`, `_`, `-`, or `/`, and a value 1 to 63 letters, digits, `.`, `_`, or `-`; each begins and ends with a letter or digit (the label grammar, ADR-0022). A write outside the grammar is refused with `label-key`, `label-value`, or `label-key-required` findings; a label stored before the grammar was admitted is returned as stored until a label edit replaces it. */
        LabelMap: {
            [key: string]: string;
        };
        /** @description A workload's labels with the version a label edit is conditioned on. */
        Labels: {
            labels: components["schemas"]["LabelMap"];
            version: components["schemas"]["Version"];
        };
        /**
         * @description Where a workload stands in its life. Retired is a state of its own, distinct from every sync state; offline is something to fix, retired something the operator decided.
         * @enum {string}
         */
        Lifecycle: "active" | "retired";
        /** @description The operator as the console shows it, the site label configured on the control plane, and the build of the control plane answering. */
        Me: {
            display_name: string | null;
            /** @description The host:port agents reach the agent gateway at, as the operator configured it for the enroll command; null when none is configured. It is never derived from the bind address or the host's interfaces. */
            gateway_address: string | null;
            /** @description Verified external identity issuer; absent for legacy credentials. */
            issuer?: string;
            /**
             * @description Effective operator role, including legacy local and automation administrators.
             * @enum {string}
             */
            role?: "administrator" | "policy_operator" | "viewer";
            site: string;
            /** @description Verified external identity subject; absent for legacy credentials. */
            subject?: string;
            /** @description The version of the control plane answering, the same string its version subcommand and startup log line report (e.g. `v0.1.0+6007581f652b`, or `dev+f347cd966f58` for an untagged build). It is returned only to an authenticated caller. */
            version: string;
        };
        /**
         * @description An enforcement mode: observe only, evaluate without dropping, or enforce.
         * @enum {string}
         */
        Mode: "visibility" | "simulation" | "enforced";
        /** @description An acknowledgment of the recorded intent; never a statement of progress. */
        ModeChangeAck: {
            /** @description How many of them were not already in the target mode. */
            desired_updated: number;
            /** @description The size of the resolved set. */
            matched: number;
            /** Format: uuid */
            mode_change_id: string;
        };
        /** @description A bulk enforcement-mode change as the operator submits it. */
        ModeChangeRequest: {
            expected_match_count: number;
            selector?: components["schemas"]["Selector"];
            target_mode: components["schemas"]["Mode"];
            workload_ids?: components["schemas"]["WorkloadID"][];
        };
        /** @description An operator token as listed: its prefix and metadata; the secret is never stored. */
        OperatorToken: {
            created_at: components["schemas"]["Timestamp"];
            /** Format: date-time */
            expires_at: string | null;
            /** Format: uuid */
            id: string;
            /** Format: date-time */
            last_used_at: string | null;
            name: string;
            /** @description The prefix and a few leading characters, enough to tell tokens apart in a list. */
            prefix: string;
            /** Format: date-time */
            revoked_at: string | null;
            state: components["schemas"]["TokenState"];
        };
        /** @description The remote end of a rule; exactly one property is set. An address group may be given by id or, on the way in, by name; the control plane writes ids. */
        Peer: {
            address_group?: string;
            cidr?: string;
            workloads?: components["schemas"]["Selector"];
        };
        /** @description A resolved peer as ingestion stored it, with the current display name of the identity. */
        PeerRef: {
            address?: string;
            /** Format: uuid */
            address_group_id?: string;
            /**
             * @description What the source address resolved to at ingest. `workload` sets `workload_id`; `group` (an address group) sets `address_group_id`; `address` (neither) sets `address` to the source address itself. `unknown` is a stored kind this control plane does not recognize, with the stored key in `address`.
             * @enum {string}
             */
            kind: "workload" | "group" | "address" | "unknown";
            labels: components["schemas"]["LabelMap"];
            name?: string;
            workload_id?: components["schemas"]["WorkloadID"];
        };
        PolicyTemplate: {
            /** Format: date-time */
            created_at: string;
            description: string;
            draft_rules: components["schemas"]["DraftFlowRule"][];
            /** Format: uuid */
            id: string;
            name: string;
            ruleset_ids: string[];
            /** Format: date-time */
            updated_at: string;
            version: string;
            workload_ids: string[];
        };
        PolicyTemplateInput: {
            description?: string;
            draft_rules?: components["schemas"]["DraftFlowRule"][];
            name: string;
            ruleset_ids?: string[];
            workload_ids?: string[];
        };
        /** @description An inclusive port range; a single port has start equal to end. */
        PortRange: {
            end: number;
            start: number;
        };
        /** @description An error document (RFC 9457 shape) with a stable type and, for some conditions, an extension a client acts on. */
        Problem: {
            /** @description On a `precondition-failed` problem, the version the resource holds now. */
            current_version?: string;
            detail?: string;
            /** @description On a `validation` problem, one finding per field to fix. */
            errors?: components["schemas"]["Finding"][];
            /** @description On a `match-count-mismatch` problem, what the caller expected. */
            expected?: number;
            /**
             * Format: date-time
             * @description On an `agent-offline` problem, always present; when the agent was last heard from, null when it never was.
             */
            last_seen_at?: string | null;
            /** @description On a `match-count-mismatch` problem, what the selection resolved to. */
            matched?: number;
            /**
             * Format: date-time
             * @description On a `workload-retired` problem, when the workload was retired.
             */
            retired_at?: string;
            status: number;
            title: string;
            /**
             * @description The stable identifier of the condition.
             * @enum {string}
             */
            type: "urn:nolateral:problem:unauthenticated" | "urn:nolateral:problem:forbidden" | "urn:nolateral:problem:invalid-credentials" | "urn:nolateral:problem:no-password" | "urn:nolateral:problem:cross-origin" | "urn:nolateral:problem:too-many-attempts" | "urn:nolateral:problem:invalid-request" | "urn:nolateral:problem:invalid-parameter" | "urn:nolateral:problem:validation" | "urn:nolateral:problem:precondition-required" | "urn:nolateral:problem:precondition-failed" | "urn:nolateral:problem:match-count-mismatch" | "urn:nolateral:problem:duplicate-name" | "urn:nolateral:problem:in-use" | "urn:nolateral:problem:already-revoked" | "urn:nolateral:problem:agent-offline" | "urn:nolateral:problem:workload-retired" | "urn:nolateral:problem:not-found" | "urn:nolateral:problem:method-not-allowed" | "urn:nolateral:problem:internal";
        };
        /** @description How many live connections enforcement would revoke on a simulated direction, as its agent counted them by running the reconciliation pass with writes off against the installed rules, judged as if enforced. The agent counts after each activation of the direction and at the inventory interval; nothing asks it to. It estimates sessions already open that promotion would interrupt, with no grace period. It is not a guarantee: connections the pass skips (loopback, connections the target opened, connections the kernel rewrites or another connection expected, the management and system mark) are not in it, and neither is a session opened after `counted_at`. It is not the count of new connections enforcement would refuse, which the simulation's would-block evidence describes. */
        PromotionEstimate: {
            counted_at: components["schemas"]["Timestamp"];
            /** @description The scan was cut short by its limit; `revocations` counts only the connections it judged. */
            incomplete: boolean;
            /** @description The installed revision the count judged connections against. */
            revision: number;
            /** @description Live connections a peer opened that the installed rules, if enforced, would not admit. */
            revocations: number;
        };
        /**
         * @description A transport protocol.
         * @enum {string}
         */
        Protocol: "tcp" | "udp" | "icmp";
        /** @description A provisioning token as listed: its prefix and metadata; the secret is never stored. */
        ProvisioningToken: {
            created_at: components["schemas"]["Timestamp"];
            expires_at: components["schemas"]["Timestamp"];
            /** Format: uuid */
            id: string;
            labels: components["schemas"]["LabelMap"];
            /** Format: date-time */
            last_used_at: string | null;
            name: string;
            /** @description The prefix and a few leading characters, enough to tell tokens apart in a list. Null for a token minted before the control plane kept this hint; none can be recovered from the stored digest. */
            prefix: string | null;
            /** Format: date-time */
            revoked_at: string | null;
            state: components["schemas"]["TokenState"];
            use_count: number;
        };
        /**
         * @description Where a direction's reconciliation pass over tracked connections stands, as the agent last reported it. pending — a restrictive change was applied on an enforced direction and its pass has not started; running — a pass is reviewing tracked connections; complete — the last pass reviewed every tracked connection it was handed; incomplete — the last pass ended before it had, and `reason` says why (the scan was cut short at its limit, a newer installed state superseded it and a pass against that one follows, or the connections could not be read); unknown — the report names no state this release knows.
         * @enum {string}
         */
        ReconciliationState: "pending" | "running" | "complete" | "incomplete" | "unknown";
        /** @description A workload's persisted desired state read as configuration: its segments' rules with each set resolved to its members when read. `version` is the desired revision. */
        RenderedPolicy: {
            mode: components["schemas"]["Mode"];
            /** Format: date-time */
            rendered_at: string | null;
            rules: {
                authored_rule_id?: string;
                /**
                 * Format: date-time
                 * @description The authored rule's own instant; null when the authored rule no longer exists.
                 */
                created_at: string | null;
                description: string;
                id: string;
                /** @description The members of the rule's sets, resolved when read. */
                peer_cidrs: string[];
                /** @description Empty when the rule permits every port of the protocol. */
                ports: components["schemas"]["PortRange"][];
                protocol: components["schemas"]["Protocol"];
                /** @description The authored ruleset the rule came from; null when the authored rule no longer exists. */
                ruleset: {
                    /** Format: uuid */
                    id: string;
                    name: string;
                } | null;
                /** @description The sets the rule's peers are held in, each at its generation, in the order the rule names them. */
                sets: components["schemas"]["RuleSet"][];
                /**
                 * Format: date-time
                 * @description When the authored rule itself last changed; null when it no longer exists.
                 */
                updated_at: string | null;
                verdict: components["schemas"]["Verdict"];
            }[];
            /** @description What traffic no rule admits receives under the mode. */
            terminal_verdict: components["schemas"]["Verdict"];
            version: number;
            workload: components["schemas"]["WorkloadRef"];
        };
        /** @description One resolved rule as a dry run reports it, with the sets its peers are held in. */
        RenderedRuleDelta: {
            /** @description The resolved rule id, `<authored rule id>/<protocol>`. */
            id: string;
            peer_cidrs: string[];
            ports: components["schemas"]["PortRange"][];
            protocol: components["schemas"]["Protocol"];
            sets: components["schemas"]["RuleSet"][];
        };
        /** @description An acknowledgment that the reconnect directive was fired; never a statement that it arrived. */
        ResendSnapshotAck: {
            /**
             * Format: date-time
             * @description The workload's snapshot instant as it stood when the directive was fired; null when none has been recorded.
             */
            last_snapshot_sent_at: string | null;
        };
        /** @description An acknowledgment of a committed retirement. */
        RetirementAck: {
            /**
             * Format: date-time
             * @description The retirement instant, as stored and as every later refusal names it.
             */
            retired_at: string;
            /** @description The agent's open silence the retirement stored as an `agent_silent` evidence gap; null when none was open. */
            silence_closed: {
                /**
                 * Format: date-time
                 * @description The last flow report's receipt.
                 */
                from: string;
                /**
                 * Format: date-time
                 * @description The retirement instant.
                 */
                to: string;
            } | null;
            /** @description How many workloads' rendered policy changed, and so advanced a version, when the retired workload's addresses left their peer sets. */
            versions_advanced: number;
            workload_id: components["schemas"]["WorkloadID"];
        };
        /** @description A grouped, bounded rollup of stored windows over a range. */
        Rollup: {
            /** Format: date-time */
            effective_from: string | null;
            /** Format: date-time */
            effective_to: string | null;
            from: components["schemas"]["Timestamp"];
            /** @description The dimensions of the grouping, in order. */
            group_by: ("rule" | "peer" | "src" | "dst" | "service" | "reporter")[];
            /** @description How many groups exist in the range, whether or not they were returned. */
            group_count: number;
            groups: (components["schemas"]["Counters"] & {
                first_seen: components["schemas"]["Timestamp"];
                /** @description One property per dimension of the grouping. */
                keys: {
                    dst?: components["schemas"]["WorkloadRef"];
                    peer?: components["schemas"]["PeerRef"];
                    reporter?: components["schemas"]["WorkloadRef"];
                    rule?: components["schemas"]["RuleRef"];
                    service?: components["schemas"]["ServiceKey"];
                    src?: components["schemas"]["PeerRef"];
                };
                last_seen: components["schemas"]["Timestamp"];
                /** @description On a `rule` or `peer,service` group only, the number of distinct workloads in scope that saw it; absent from every other grouping (`src,dst` and `dst,service` name their one workload in their keys; `rule,peer` is not counted). */
                workload_count?: number;
            })[];
            to: components["schemas"]["Timestamp"];
            totals: components["schemas"]["Counters"];
            truncated: boolean;
        };
        /** @description A rule as persisted, with its own version and instants. */
        Rule: components["schemas"]["RuleInput"] & {
            created_at: components["schemas"]["Timestamp"];
            updated_at: components["schemas"]["Timestamp"];
            version: components["schemas"]["Version"];
        };
        /** @description A rule as authored. Services may be given by id or, on the way in, by name; at least one of `services` or `entries` is required. Version and timestamps are ignored on the way in. */
        RuleInput: {
            description?: string;
            /**
             * @description Only inbound is admitted in this version (ADR-0010).
             * @enum {string}
             */
            direction: "inbound";
            /** @default true */
            enabled: boolean;
            entries?: components["schemas"]["Entry"][];
            /**
             * Format: uuid
             * @description Kept across an edit of the ruleset; a rule without one is new.
             */
            id?: string;
            peers: components["schemas"]["Peer"][];
            services?: string[];
        };
        /** @description A resolved rule as flow records name it; null for the group of records no rule admitted. */
        RuleRef: {
            authored_rule_id?: string;
            id: string;
            protocol?: components["schemas"]["Protocol"];
        } | null;
        /** @description A ruleset as persisted, with its version and instants and those of each rule. */
        Ruleset: components["schemas"]["RulesetInput"] & {
            created_at: components["schemas"]["Timestamp"];
            rules?: components["schemas"]["Rule"][];
            updated_at: components["schemas"]["Timestamp"];
            version: components["schemas"]["Version"];
        };
        /** @description One set a rendered rule's peers are held in, with its generation. The rule's `peer_cidrs` are the members of its sets, resolved when read. */
        RuleSet: {
            /** @description The set's generation; null only in a dry run's rule as it would be, for a set the change would create. */
            generation: number | null;
            id: string;
            peers: components["schemas"]["SetPeers"];
        };
        /** @description A ruleset as authored; the ruleset is admitted and written as a unit with its rules. */
        RulesetInput: {
            description?: string;
            /** @default true */
            enabled: boolean;
            /**
             * Format: uuid
             * @description Ignored on create; the path names the ruleset on update.
             */
            id?: string;
            name: string;
            rules: components["schemas"]["RuleInput"][];
            scope: components["schemas"]["Selector"];
        };
        /** @description Label requirements ANDed across keys; a key's values are ORed. An empty selector matches nothing and is refused, and so is a key or value outside the label grammar (see LabelMap). */
        Selector: {
            [key: string]: string[];
        };
        /** @description A named, reusable set of protocol and port entries that rules reference. */
        Service: {
            created_at: components["schemas"]["Timestamp"];
            entries: components["schemas"]["Entry"][];
            /** Format: uuid */
            id: string;
            name: string;
            updated_at: components["schemas"]["Timestamp"];
            version: components["schemas"]["Version"];
        };
        /** @description A destination protocol and port; port is zero for a protocol without ports. */
        ServiceKey: {
            port: number;
            protocol: components["schemas"]["Protocol"];
        };
        /** @description What a set holds, by its identity: the workloads a selector matches (selector), an address group's prefixes (address-group), or literal prefixes (prefixes). Only the field its kind names is filled. */
        SetPeers: {
            /** @description The address group, for an address-group set; null otherwise. The name is empty when the group no longer exists. */
            address_group: {
                /** Format: uuid */
                id: string;
                name: string;
            } | null;
            /** @enum {string} */
            kind: "selector" | "address-group" | "prefixes";
            /** @description The prefixes, for a prefixes set; empty otherwise. */
            prefixes: string[];
            /** @description The selector, for a selector set (label requirements ANDed across keys, a key's values ORed); null otherwise. */
            selector: {
                [key: string]: string[];
            } | null;
        };
        /** @description The version of the state a render reads, derived and never stored. */
        StateVersion: string;
        /**
         * @description A workload's convergence with its desired state, derived by the control plane from the effective state its agent reports. synced — the kernel enforces the desired revision, committed, with every set the revision references at or above its floor; pending — something sent is not yet reported effective, or the direction waits for a set or segment it references (the sets are named in `sync.inbound.effective.sets_behind_floor`); degraded — not activated with a reason (an activation that failed), an unknown effective state, or a refusal; offline — no sync stream is recorded open. A workload is synced or pending whatever else its agent reports beside its effective state.
         * @enum {string}
         */
        SyncState: "synced" | "pending" | "degraded" | "offline";
        /** @description Proposed inbound policy for active assigned workloads and its impact. */
        TemplatePreview: {
            diff: components["schemas"]["DryRunResult"];
            future: {
                mode: components["schemas"]["Mode"];
                rules: components["schemas"]["RenderedRuleDelta"][];
                sources: {
                    rule_id: string;
                    ruleset_id: string;
                    template_id: string;
                }[];
                workload: components["schemas"]["WorkloadRef"];
            }[];
            overlaps: {
                other_rule_id: string;
                rule_id: string;
                workload_id: string;
            }[];
            warnings: string[];
        };
        /**
         * Format: date-time
         * @description RFC 3339, UTC.
         */
        Timestamp: string;
        /**
         * @description A token's state now: valid, expired, revoked, or otherwise unusable.
         * @enum {string}
         */
        TokenState: "valid" | "expired" | "revoked" | "invalid";
        /**
         * @description The decision a flow received: observed (visibility), allowed, would_block (simulation), or blocked (enforced).
         * @enum {string}
         */
        Verdict: "observed" | "allowed" | "would_block" | "blocked";
        /** @description An opaque resource version, compared byte-exact; also the entity tag. */
        Version: string;
        /** @description A workload as the fleet list and the detail read share it. */
        Workload: {
            addresses: string[];
            agent: {
                capabilities: string[];
                version: string;
            };
            enrolled_at: components["schemas"]["Timestamp"];
            health: {
                /** @description The latest flow report whose agent clock differed from the control plane's by more than twice the flow window; null when none has been received. Each report carries the agent's clock at send, compared with the instant it was received; a report from an agent that predates that stamp is judged by its window's end, and only for a clock running ahead, since a buffered window is delivered late by design. A skewed agent stamps its flow windows with its own clock, so their times are shifted by about the offset. Skew is recorded, never refused. */
                clock_skew: {
                    /** @description Whether the latest report received was skewed. False once a report within tolerance has followed; `observed_at` then says when the last misdated windows arrived. */
                    current: boolean;
                    observed_at: components["schemas"]["Timestamp"];
                    /** @description The agent's clock minus the control plane's, in seconds; negative when the agent is behind. */
                    offset_seconds: number;
                } | null;
                credential: {
                    expires_at: components["schemas"]["Timestamp"];
                    last_error: string;
                    /** @description The latest renewal made with a credential that had already expired, within the renewal grace; null when the workload has never renewed late. A later renewal on time leaves it. */
                    last_late_renewal: {
                        /**
                         * Format: date-time
                         * @description When the credential that renewal replaced had expired; `renewed_at` minus this is how late the renewal was.
                         */
                        expired_at: string;
                        renewed_at: components["schemas"]["Timestamp"];
                    } | null;
                    /** @description The credential the workload's most recent sync stream opened on, as the control plane verified it; null when no stream has opened since the control plane began recording it. A stream keeps the credential it opened on until that credential's end, so after a renewal the live stream still presents the one the renewal replaced, and this differs from `serial` and `expires_at`. It is the credential in use only while `sync.state` is not `offline`; a stream ending leaves it, as what was presented last. */
                    last_presented: {
                        /**
                         * Format: date-time
                         * @description When the presented certificate expires.
                         */
                        expires_at: string;
                        /** @description The presented certificate's serial number, in lowercase hexadecimal, as `serial` names the issued one. */
                        serial: string;
                    } | null;
                    /** Format: date-time */
                    last_renewed_at: string | null;
                    /**
                     * @description What the control plane will still accept from the credential, judged on `expires_at` by the rule that admits a presented credential and the renewal grace this control plane is configured with. valid — not yet expired; in-grace — expired, and may still renew until `renewable_until`; the agent keeps retrying, and the workload recovers by itself, with the same identity, once a renewal succeeds; past-grace — expired beyond the grace; nothing accepts it, the agent keeps enforcing its last policy and retrying, and the workload returns only by enrolling again with a new provisioning token, as a new identity. A retired workload's credential is refused whatever this says (`lifecycle` of the workload).
                     * @enum {string}
                     */
                    lifecycle: "valid" | "in-grace" | "past-grace";
                    /**
                     * Format: date-time
                     * @description The end of the renewal grace after `expires_at`, by this control plane's configuration; past it the credential is `past-grace`.
                     */
                    renewable_until: string;
                    /** @description The serial number, in lowercase hexadecimal, of the credential the control plane last issued the workload, at enrollment or its latest renewal. `expires_at`, `state`, and `lifecycle` describe this credential; the one a live stream uses can differ (`last_presented`). */
                    serial: string;
                    /**
                     * @description renews — valid, and the last renewal that was due succeeded; renewal-failed — valid, but the agent's last renewal attempt failed (`last_error`); expired — past `expires_at`. An expired credential may still renew, and do nothing else, within the control plane's renewal grace (72 hours unless the operator sets otherwise); the agent keeps retrying, and beyond the grace the workload must re-enroll. `lifecycle` says which side of the grace it is on.
                     * @enum {string}
                     */
                    state: "renews" | "renewal-failed" | "expired";
                };
                dropped_flow_records: number;
                /**
                 * Format: date-time
                 * @description When the control plane last received a flow report from the agent, whatever the window or its fate at validation; null when none has been received. Flow reports and the sync stream travel on separate connections with separate backoff, so this can advance while `sync.state` is offline.
                 */
                last_flow_report_at: string | null;
                /**
                 * Format: date-time
                 * @description The control channel's last contact with the agent; the latest message on its sync stream, or the instant the control plane recorded that stream ending. Flow reports travel on a connection of their own and do not move it (`last_flow_report_at`). Null when the agent has never connected.
                 */
                last_seen_at: string | null;
                /** @description Whether the agent's owned firewall table is in the host's kernel, as its heartbeats last said. Everything the agent enforces and observes lives in that table, and the local kill switch removes it without the control plane, so `sync` (the version the agent acknowledged) cannot say whether anything is still installed; this does. While it is `absent` the host enforces and observes nothing, and the agent reports the interval as a `table_removed` evidence gap. */
                owned_table: {
                    /**
                     * Format: date-time
                     * @description When the control plane first received a heartbeat saying the table was absent; null unless `state` is absent. The table may have gone up to one heartbeat interval earlier; the evidence gap carries the agent's own bound.
                     */
                    absent_since: string | null;
                    /**
                     * @description present — the table is in the kernel; absent — the agent installed a policy and the table is gone; unknown — no heartbeat that knows has arrived (an agent that predates the report, or one that has installed nothing yet). A heartbeat whose read failed leaves the last known state.
                     * @enum {string}
                     */
                    state: "present" | "absent" | "unknown";
                };
                /** @description Moments the kernel dropped events because one of the agent's flow sources fell behind, since the agent started, as its heartbeat reports them. Each is also an evidence gap with its interval (`GET /flows/gaps`). */
                source_overruns: number;
                /** @description Whether a flow report arrived within two flow aggregation windows of this read, so the agent is running and reaching the control plane. With `sync.state` offline it tells a control channel that is reconnecting from a host the control plane has no contact with at all. */
                telemetry_live: boolean;
            };
            hostname: string;
            id: components["schemas"]["WorkloadID"];
            labels: components["schemas"]["LabelMap"];
            lifecycle: components["schemas"]["Lifecycle"];
            listening_services: {
                port: number;
                process_name: string;
                process_path: string;
                protocol: components["schemas"]["Protocol"];
            }[];
            mode: components["schemas"]["Mode"];
            os: {
                architecture?: string;
                family?: string;
                kernel_version?: string;
                name?: string;
                version?: string;
            } | null;
            /**
             * Format: date-time
             * @description When the workload was retired; null while it is active.
             */
            retired_at: string | null;
            /** @description Convergence with the desired state, per direction: what the control plane wants the direction to enforce against the effective state the agent read back from its kernel, reported side by side and never folded into one number. Only the inbound direction has rules in this release, so it is the one direction reported. There is no per-workload policy version: drift is the desired revision against the effective one, with the sets the agent waits for named. */
            sync: {
                /** @description Why the inbound direction is not activated, or why desired state was refused; empty when nothing stands. */
                error: string;
                inbound: components["schemas"]["DirectionSync"];
                /**
                 * Format: date-time
                 * @description When the agent last reported effective state, which is its acknowledgement; null when none has been recorded.
                 */
                last_acked_at: string | null;
                /**
                 * Format: date-time
                 * @description When the agent last reported an activation that failed on the kernel; null when none has been recorded. It remains after a later activation commits; `state` says whether the failure still stands.
                 */
                last_apply_failed_at: string | null;
                /**
                 * Format: date-time
                 * @description When the control plane last sent the workload a snapshot, whatever the cause; null when none has been recorded.
                 */
                last_snapshot_sent_at: string | null;
                /** @description The refusal that stands between the workload and its policy; null when none does. Both are permanent until one end changes, so the control plane does not answer either by sending again, and each is recorded with `state` degraded and a detail in `error`. contract-version — the agent announced a wire contract version other than the control plane's (0 is an agent that announces none), and its stream was refused before any policy was sent; the agent keeps enforcing what it holds and keeps redialing, and the refusal is resolved when a stream opens at a matching version. incompatible-policy — the agent refused a policy update because it names required features the agent does not know, and changed nothing; it is not a failed apply and does not move `last_apply_failed_at`; nothing more is sent on that stream, the next stream is sent its snapshot once, and an applied acknowledgement resolves it. */
                refusal: {
                    /** @description The contract version the agent announced, for a contract-version refusal; null otherwise. */
                    agent_contract_version: number | null;
                    at: components["schemas"]["Timestamp"];
                    /** @description The contract version the control plane speaks, for a contract-version refusal; null otherwise. */
                    control_plane_contract_version: number | null;
                    /** @description The required features the agent does not know, for an incompatible-policy refusal; empty otherwise. */
                    features: string[];
                    /** @enum {string} */
                    kind: "contract-version" | "incompatible-policy";
                } | null;
                state: components["schemas"]["SyncState"];
            };
        };
        /** @description The active fleet's size, in total, by sync state, and with enforcement removed, and the retired workloads beside it. */
        WorkloadCounts: {
            /** @description How many workloads are in each sync state, not counting those in `removed`; every state is present. */
            by_sync_state: {
                degraded: number;
                offline: number;
                pending: number;
                synced: number;
            };
            /** @description How many workloads have their owned firewall table recorded absent (`health.owned_table.state` is `absent`). Removed is not a sync state; the stored sync state still records the version the agent acknowledged, but the host enforces and observes none of it. A removed workload is counted here and in no `by_sync_state` bucket. */
            removed: number;
            /** @description How many workloads are retired. A retired workload is outside the attention ordering and is counted here alone, in no other count. */
            retired: number;
            /** @description How many active workloads the fleet holds; retired workloads are not counted. */
            total: number;
        };
        /**
         * Format: uuid
         * @description A workload identity, the UUID the control plane assigned at enrollment.
         */
        WorkloadID: string;
        /** @description A workload named by id, with its current hostname and labels. */
        WorkloadRef: {
            hostname: string;
            id: components["schemas"]["WorkloadID"];
            labels: components["schemas"]["LabelMap"];
        };
    };
    responses: {
        /** @description The token is already revoked (`already-revoked`). */
        AlreadyRevoked: {
            headers: {
                [name: string]: unknown;
            };
            content: {
                "application/problem+json": components["schemas"]["Problem"];
            };
        };
        /** @description A browser marked the request as coming from another origin (`cross-origin`), or the operator lacks the required role (`forbidden`). */
        CrossOrigin: {
            headers: {
                [name: string]: unknown;
            };
            content: {
                "application/problem+json": components["schemas"]["Problem"];
            };
        };
        /** @description Another object of the kind already has that name, or a rule with that id already exists (`duplicate-name`). */
        DuplicateName: {
            headers: {
                [name: string]: unknown;
            };
            content: {
                "application/problem+json": components["schemas"]["Problem"];
            };
        };
        /** @description The authenticated operator lacks the required role (`forbidden`). */
        Forbidden: {
            headers: {
                [name: string]: unknown;
            };
            content: {
                "application/problem+json": components["schemas"]["Problem"];
            };
        };
        /** @description A rule references the object, so it cannot be deleted (`in-use`). */
        InUse: {
            headers: {
                [name: string]: unknown;
            };
            content: {
                "application/problem+json": components["schemas"]["Problem"];
            };
        };
        /** @description A query or path parameter cannot be read (`invalid-parameter`); `detail` names it. */
        InvalidParameter: {
            headers: {
                [name: string]: unknown;
            };
            content: {
                "application/problem+json": components["schemas"]["Problem"];
            };
        };
        /** @description The body is not a JSON document of the expected shape (`invalid-request`). */
        InvalidRequest: {
            headers: {
                [name: string]: unknown;
            };
            content: {
                "application/problem+json": components["schemas"]["Problem"];
            };
        };
        /** @description No such resource (`not-found`). A malformed id is not found, since nothing has it. */
        NotFound: {
            headers: {
                [name: string]: unknown;
            };
            content: {
                "application/problem+json": components["schemas"]["Problem"];
            };
        };
        /** @description The resource no longer holds the version `If-Match` named (`precondition-failed`); `current_version` is what it holds now. */
        PreconditionFailed: {
            headers: {
                [name: string]: unknown;
            };
            content: {
                /**
                 * @example {
                 *       "type": "urn:nolateral:problem:precondition-failed",
                 *       "title": "Precondition failed",
                 *       "status": 412,
                 *       "current_version": "1789300800007000000"
                 *     }
                 */
                "application/problem+json": components["schemas"]["Problem"];
            };
        };
        /** @description The write carries no `If-Match` (`precondition-required`). */
        PreconditionRequired: {
            headers: {
                [name: string]: unknown;
            };
            content: {
                "application/problem+json": components["schemas"]["Problem"];
            };
        };
        /** @description No valid credential was presented (`unauthenticated`). */
        Unauthenticated: {
            headers: {
                "WWW-Authenticate"?: string;
                [name: string]: unknown;
            };
            content: {
                "application/problem+json": components["schemas"]["Problem"];
            };
        };
        /** @description The body was read and refused by admission (`validation`); `errors` lists every finding. */
        Validation: {
            headers: {
                [name: string]: unknown;
            };
            content: {
                /**
                 * @example {
                 *       "type": "urn:nolateral:problem:validation",
                 *       "title": "Validation failed",
                 *       "status": 400,
                 *       "detail": "the request was refused by admission; see errors",
                 *       "errors": [
                 *         {
                 *           "path": "rules[0].peers[1].cidr",
                 *           "rule": "cidr",
                 *           "message": "address is not a valid CIDR (nope)"
                 *         }
                 *       ]
                 *     }
                 */
                "application/problem+json": components["schemas"]["Problem"];
            };
        };
    };
    parameters: {
        /** @description The `next_cursor` of the previous page. */
        cursor: string;
        /** @description Restrict to records in this direction. Grouped rollups default to inbound; use reporter,peer or peer,service to group outbound endpoints. */
        direction: "inbound" | "outbound";
        /** @description Start of the range (RFC 3339). Defaults to a day before `to`. */
        from: string;
        /** @description The object's id. */
        id: string;
        /** @description The version the caller last read, as the resource's entity tag. Required on every update and delete. */
        ifMatch: string;
        /** @description A `key=value` requirement; repeat to AND keys, repeat a key to OR its values. Restricts to the workloads the selector currently matches. A key or value outside the label grammar (see LabelMap) can match no label and is refused as an invalid parameter. */
        label: string[];
        /** @description A destination service, `<protocol>/<port>` such as `tcp/5432`, or `icmp`. */
        service: string;
        /** @description End of the range (RFC 3339), exclusive. Defaults to now. */
        to: string;
        /** @description Restrict to records with this verdict. */
        verdict: components["schemas"]["Verdict"];
        /** @description The workload's id. */
        workloadID: components["schemas"]["WorkloadID"];
    };
    requestBodies: {
        /** @description An address group's name and member CIDRs. */
        AddressGroup: {
            content: {
                "application/json": {
                    cidrs: string[];
                    name: string;
                };
            };
        };
        PolicyTemplate: {
            content: {
                "application/json": components["schemas"]["PolicyTemplateInput"];
            };
        };
        /** @description One rule, in the document form the command line reads. */
        Rule: {
            content: {
                "application/json": components["schemas"]["RuleInput"];
            };
        };
        /** @description A ruleset with its rules, in the document form the command line reads. */
        Ruleset: {
            content: {
                "application/json": components["schemas"]["RulesetInput"];
            };
        };
        /** @description A service's name and entries. */
        Service: {
            content: {
                "application/json": {
                    entries: components["schemas"]["Entry"][];
                    name: string;
                };
            };
        };
    };
    headers: {
        /** @description The resource's version, quoted. Pass it back as `If-Match` on a write. */
        ETag: string;
        /** @description Where the created resource is. */
        Location: string;
    };
    pathItems: never;
}
export type $defs = Record<string, never>;
export interface operations {
    listAddressGroups: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The address groups. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        address_groups: components["schemas"]["AddressGroup"][];
                    };
                };
            };
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["Forbidden"];
        };
    };
    createAddressGroup: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: components["requestBodies"]["AddressGroup"];
        responses: {
            /** @description The address group as persisted. */
            201: {
                headers: {
                    ETag: components["headers"]["ETag"];
                    Location: components["headers"]["Location"];
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["AddressGroup"];
                };
            };
            400: components["responses"]["Validation"];
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["CrossOrigin"];
            409: components["responses"]["DuplicateName"];
        };
    };
    getAddressGroup: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description The object's id. */
                id: components["parameters"]["id"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The address group. */
            200: {
                headers: {
                    ETag: components["headers"]["ETag"];
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["AddressGroup"];
                };
            };
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["Forbidden"];
            404: components["responses"]["NotFound"];
        };
    };
    putAddressGroup: {
        parameters: {
            query?: never;
            header: {
                /** @description The version the caller last read, as the resource's entity tag. Required on every update and delete. */
                "If-Match": components["parameters"]["ifMatch"];
            };
            path: {
                /** @description The object's id. */
                id: components["parameters"]["id"];
            };
            cookie?: never;
        };
        requestBody: components["requestBodies"]["AddressGroup"];
        responses: {
            /** @description The address group as persisted. */
            200: {
                headers: {
                    ETag: components["headers"]["ETag"];
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["AddressGroup"];
                };
            };
            400: components["responses"]["Validation"];
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["CrossOrigin"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["DuplicateName"];
            412: components["responses"]["PreconditionFailed"];
            428: components["responses"]["PreconditionRequired"];
        };
    };
    deleteAddressGroup: {
        parameters: {
            query?: never;
            header: {
                /** @description The version the caller last read, as the resource's entity tag. Required on every update and delete. */
                "If-Match": components["parameters"]["ifMatch"];
            };
            path: {
                /** @description The object's id. */
                id: components["parameters"]["id"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Deleted. */
            204: {
                headers: {
                    [name: string]: unknown;
                };
                content?: never;
            };
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["CrossOrigin"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["InUse"];
            412: components["responses"]["PreconditionFailed"];
            428: components["responses"]["PreconditionRequired"];
        };
    };
    listExternalAudit: {
        parameters: {
            query?: {
                offset?: number;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description A page of results. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        has_more: boolean;
                        items: components["schemas"]["ExternalAuditEvent"][];
                    };
                };
            };
            400: components["responses"]["InvalidParameter"];
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["Forbidden"];
        };
    };
    listExternalSessions: {
        parameters: {
            query?: {
                offset?: number;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description A page of results. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        has_more: boolean;
                        items: components["schemas"]["ExternalSession"][];
                    };
                };
            };
            400: components["responses"]["InvalidParameter"];
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["Forbidden"];
        };
    };
    revokeExternalSession: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                id: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Action completed. */
            204: {
                headers: {
                    [name: string]: unknown;
                };
                content?: never;
            };
            400: components["responses"]["InvalidRequest"];
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["CrossOrigin"];
            404: components["responses"]["NotFound"];
        };
    };
    listExternalUsers: {
        parameters: {
            query?: {
                offset?: number;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description A page of results. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        has_more: boolean;
                        items: components["schemas"]["ExternalUser"][];
                    };
                };
            };
            400: components["responses"]["InvalidParameter"];
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["Forbidden"];
        };
    };
    setExternalUserStatus: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                id: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": {
                    disabled: boolean;
                };
            };
        };
        responses: {
            /** @description Action completed. */
            204: {
                headers: {
                    [name: string]: unknown;
                };
                content?: never;
            };
            400: components["responses"]["InvalidRequest"];
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["CrossOrigin"];
            404: components["responses"]["NotFound"];
        };
    };
    getFlows: {
        parameters: {
            query: {
                /** @description The `next_cursor` of the previous page. */
                cursor?: components["parameters"]["cursor"];
                /** @description Restrict to records in this direction. Grouped rollups default to inbound; use reporter,peer or peer,service to group outbound endpoints. */
                direction?: components["parameters"]["direction"];
                /** @description Start of the range (RFC 3339). Defaults to a day before `to`. */
                from?: components["parameters"]["from"];
                /** @description Page size; the store's default and maximum apply. */
                limit?: number;
                /** @description Restrict to one stored peer key (a workload id, an address group id, or a bare address). */
                peer?: string;
                /** @description A destination service, `<protocol>/<port>` such as `tcp/5432`, or `icmp`. */
                service?: components["parameters"]["service"];
                /** @description End of the range (RFC 3339), exclusive. Defaults to now. */
                to?: components["parameters"]["to"];
                /** @description Restrict to records with this verdict. */
                verdict?: components["parameters"]["verdict"];
                /** @description The workload whose windows are listed. */
                workload: components["schemas"]["WorkloadID"];
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description One page, newest window first. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["FlowsPage"];
                };
            };
            400: components["responses"]["InvalidParameter"];
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["Forbidden"];
            404: components["responses"]["NotFound"];
        };
    };
    getFlowGaps: {
        parameters: {
            query?: {
                /** @description Start of the range (RFC 3339). Defaults to a day before `to`. */
                from?: components["parameters"]["from"];
                /** @description A `key=value` requirement; repeat to AND keys, repeat a key to OR its values. Restricts to the workloads the selector currently matches. A key or value outside the label grammar (see LabelMap) can match no label and is refused as an invalid parameter. */
                label?: components["parameters"]["label"];
                /** @description Maximum gaps returned. */
                limit?: number;
                /** @description End of the range (RFC 3339), exclusive. Defaults to now. */
                to?: components["parameters"]["to"];
                /** @description Restrict to one workload. */
                workload?: components["schemas"]["WorkloadID"];
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The gaps. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["EvidenceGaps"];
                };
            };
            400: components["responses"]["InvalidParameter"];
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["Forbidden"];
            404: components["responses"]["NotFound"];
        };
    };
    getFlowsRollup: {
        parameters: {
            query: {
                /** @description Restrict to records in this direction. Grouped rollups default to inbound; use reporter,peer or peer,service to group outbound endpoints. */
                direction?: components["parameters"]["direction"];
                /**
                 * @description Which end of a stored record `workload` and `label` select. `dst`
                 *     selects the records the workloads in scope reported: the traffic
                 *     that reached them. `either` also selects the records whose source
                 *     resolved at ingest to a workload in scope, so a workload that only
                 *     sends traffic is seen by its outbound records; a record with both
                 *     ends in scope is counted once. Without `workload` or `label` there
                 *     is no scope and it has no effect.
                 */
                endpoint?: "dst" | "either";
                /** @description Start of the range (RFC 3339). Defaults to a day before `to`. */
                from?: components["parameters"]["from"];
                /** @description The grouping. The set is closed; nothing else is accepted. */
                group_by: "rule" | "rule,peer" | "src,dst" | "dst,service" | "peer,service" | "reporter,peer";
                /** @description A `key=value` requirement; repeat to AND keys, repeat a key to OR its values. Restricts to the workloads the selector currently matches. A key or value outside the label grammar (see LabelMap) can match no label and is refused as an invalid parameter. */
                label?: components["parameters"]["label"];
                /** @description Maximum groups returned; the store's default and maximum apply. */
                limit?: number;
                /** @description The order groups are ranked in before the limit applies. */
                order?: "connections" | "recent";
                /** @description A destination service, `<protocol>/<port>` such as `tcp/5432`, or `icmp`. */
                service?: components["parameters"]["service"];
                /** @description End of the range (RFC 3339), exclusive. Defaults to now. */
                to?: components["parameters"]["to"];
                /** @description Restrict to records with this verdict. */
                verdict?: components["parameters"]["verdict"];
                /** @description Restrict to one workload. */
                workload?: components["schemas"]["WorkloadID"];
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The rollup. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Rollup"];
                };
            };
            400: components["responses"]["InvalidParameter"];
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["Forbidden"];
            404: components["responses"]["NotFound"];
        };
    };
    getMe: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The operator. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Me"];
                };
            };
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["Forbidden"];
        };
    };
    createModeChange: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** @description The selection, the mode to reach, and the expected size of the selection. */
        requestBody: {
            content: {
                "application/json": components["schemas"]["ModeChangeRequest"];
            };
        };
        responses: {
            /** @description The recorded intent. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ModeChangeAck"];
                };
            };
            400: components["responses"]["Validation"];
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["CrossOrigin"];
            /** @description The selection resolved to a different number of workloads than expected (`match-count-mismatch`). */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    /**
                     * @example {
                     *       "type": "urn:nolateral:problem:match-count-mismatch",
                     *       "title": "Match count mismatch",
                     *       "status": 409,
                     *       "expected": 2,
                     *       "matched": 3
                     *     }
                     */
                    "application/problem+json": components["schemas"]["Problem"];
                };
            };
        };
    };
    completeOIDCLogin: {
        parameters: {
            query?: {
                code?: string;
                error?: string;
                state?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Redirect to the console on success, or to local login on failure. */
            303: {
                headers: {
                    Location: components["headers"]["Location"];
                    [name: string]: unknown;
                };
                content?: never;
            };
        };
    };
    getOIDCConfig: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Host-provisioned configuration and lab login status. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        client_id: string;
                        configuration_error: string;
                        configured: boolean;
                        issuer: string;
                        login_enabled: boolean;
                    };
                };
            };
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["Forbidden"];
        };
    };
    testOIDCDiscovery: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Discovery result. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        error?: string;
                        metadata?: {
                            authorization_endpoint: string;
                            issuer: string;
                            jwks_uri: string;
                            pkce_s256_advertised: boolean;
                            token_endpoint: string;
                        };
                        ok: boolean;
                    };
                };
            };
            400: components["responses"]["InvalidRequest"];
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["CrossOrigin"];
        };
    };
    simulateDrafts: {
        parameters: {
            query: {
                /** @description Restrict to records in this direction. Grouped rollups default to inbound; use reporter,peer or peer,service to group outbound endpoints. */
                direction?: components["parameters"]["direction"];
                /** @description Start of the range (RFC 3339). Defaults to a day before `to`. */
                from?: components["parameters"]["from"];
                /** @enum {string} */
                inbound_default?: "allow" | "block";
                /** @enum {string} */
                outbound_default?: "allow" | "block";
                /** @description Exact remote IP filter and direct connection test (requires direction and service). */
                remote_address?: string;
                /** @description A destination service, `<protocol>/<port>` such as `tcp/5432`, or `icmp`. */
                service?: components["parameters"]["service"];
                /** @description End of the range (RFC 3339), exclusive. Defaults to now. */
                to?: components["parameters"]["to"];
                /** @description The reporting workload. */
                workload: components["schemas"]["WorkloadID"];
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Sample and proposed outcomes. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["DraftSimulation"];
                };
            };
            400: components["responses"]["InvalidParameter"];
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["Forbidden"];
            404: components["responses"]["NotFound"];
        };
    };
    startOIDCLogin: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Redirect to the configured provider, or to local login on failure. */
            303: {
                headers: {
                    Location: components["headers"]["Location"];
                    [name: string]: unknown;
                };
                content?: never;
            };
        };
    };
    getOIDCLoginStatus: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Login availability only. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        enabled: boolean;
                    };
                };
            };
        };
    };
    listOperatorTokens: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The tokens, newest first. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        tokens: components["schemas"]["OperatorToken"][];
                    };
                };
            };
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["Forbidden"];
        };
    };
    mintOperatorToken: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** @description The token's name and its lifetime. */
        requestBody: {
            content: {
                "application/json": {
                    name?: string;
                    /** @description Lifetime; the token does not expire when zero or absent. */
                    ttl_seconds?: number;
                };
            };
        };
        responses: {
            /** @description The token, with its secret. */
            201: {
                headers: {
                    Location: components["headers"]["Location"];
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["OperatorToken"] & {
                        /** @description The secret, prefixed `nlo_`. Shown once. */
                        token: string;
                    };
                };
            };
            400: components["responses"]["InvalidRequest"];
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["CrossOrigin"];
        };
    };
    revokeOperatorToken: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description The object's id. */
                id: components["parameters"]["id"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Revoked. */
            204: {
                headers: {
                    [name: string]: unknown;
                };
                content?: never;
            };
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["CrossOrigin"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["AlreadyRevoked"];
        };
    };
    renderDryRun: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** @description The complete hypothetical set of rulesets, and the state version the author read. */
        requestBody: {
            content: {
                "application/json": {
                    rulesets: components["schemas"]["RulesetInput"][];
                    state_version?: components["schemas"]["StateVersion"];
                };
            };
        };
        responses: {
            /** @description The per-workload deltas. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["DryRunResult"];
                };
            };
            400: components["responses"]["Validation"];
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["CrossOrigin"];
        };
    };
    listTemplates: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The policy-templates. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["PolicyTemplate"][];
                };
            };
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["Forbidden"];
        };
    };
    createTemplate: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: components["requestBodies"]["PolicyTemplate"];
        responses: {
            /** @description The template as persisted. */
            201: {
                headers: {
                    ETag: components["headers"]["ETag"];
                    Location: components["headers"]["Location"];
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["PolicyTemplate"];
                };
            };
            400: components["responses"]["Validation"];
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["CrossOrigin"];
            409: components["responses"]["DuplicateName"];
        };
    };
    getTemplate: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description The object's id. */
                id: components["parameters"]["id"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The template. */
            200: {
                headers: {
                    ETag: components["headers"]["ETag"];
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["PolicyTemplate"];
                };
            };
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["Forbidden"];
            404: components["responses"]["NotFound"];
        };
    };
    putTemplate: {
        parameters: {
            query?: never;
            header: {
                /** @description The version the caller last read, as the resource's entity tag. Required on every update and delete. */
                "If-Match": components["parameters"]["ifMatch"];
            };
            path: {
                /** @description The object's id. */
                id: components["parameters"]["id"];
            };
            cookie?: never;
        };
        requestBody: components["requestBodies"]["PolicyTemplate"];
        responses: {
            /** @description The template as persisted. */
            200: {
                headers: {
                    ETag: components["headers"]["ETag"];
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["PolicyTemplate"];
                };
            };
            400: components["responses"]["Validation"];
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["CrossOrigin"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["DuplicateName"];
            412: components["responses"]["PreconditionFailed"];
            428: components["responses"]["PreconditionRequired"];
        };
    };
    deleteTemplate: {
        parameters: {
            query?: never;
            header: {
                /** @description The version the caller last read, as the resource's entity tag. Required on every update and delete. */
                "If-Match": components["parameters"]["ifMatch"];
            };
            path: {
                /** @description The object's id. */
                id: components["parameters"]["id"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Deleted. */
            204: {
                headers: {
                    [name: string]: unknown;
                };
                content?: never;
            };
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["CrossOrigin"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["InUse"];
            412: components["responses"]["PreconditionFailed"];
            428: components["responses"]["PreconditionRequired"];
        };
    };
    previewTemplates: {
        parameters: {
            query?: {
                /** @description The previous preview revision to check. */
                state_version?: components["schemas"]["StateVersion"];
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Future policy and impact from one read-only snapshot. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["TemplatePreview"];
                };
            };
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["Forbidden"];
        };
    };
    listProvisioningTokens: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The tokens, newest first. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        tokens: components["schemas"]["ProvisioningToken"][];
                    };
                };
            };
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["Forbidden"];
        };
    };
    mintProvisioningToken: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** @description The token's name, the labels it assigns, and its lifetime. */
        requestBody: {
            content: {
                "application/json": {
                    labels?: components["schemas"]["LabelMap"];
                    name?: string;
                    /** @description Lifetime; the default (30 days) when zero or absent. */
                    ttl_seconds?: number;
                };
            };
        };
        responses: {
            /** @description The token, with its secret. */
            201: {
                headers: {
                    Location: components["headers"]["Location"];
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ProvisioningToken"] & {
                        /** @description The secret, prefixed `nl_`. Shown once. */
                        token: string;
                    };
                };
            };
            400: components["responses"]["Validation"];
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["CrossOrigin"];
        };
    };
    revokeProvisioningToken: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description The object's id. */
                id: components["parameters"]["id"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Revoked. */
            204: {
                headers: {
                    [name: string]: unknown;
                };
                content?: never;
            };
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["CrossOrigin"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["AlreadyRevoked"];
        };
    };
    listRulesets: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The rulesets. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        rulesets: components["schemas"]["Ruleset"][];
                        state_version: components["schemas"]["StateVersion"];
                    };
                };
            };
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["Forbidden"];
        };
    };
    createRuleset: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: components["requestBodies"]["Ruleset"];
        responses: {
            /** @description The ruleset as persisted. */
            201: {
                headers: {
                    ETag: components["headers"]["ETag"];
                    Location: components["headers"]["Location"];
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Ruleset"];
                };
            };
            400: components["responses"]["Validation"];
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["CrossOrigin"];
            409: components["responses"]["DuplicateName"];
        };
    };
    getRuleset: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description The object's id. */
                id: components["parameters"]["id"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The ruleset. */
            200: {
                headers: {
                    ETag: components["headers"]["ETag"];
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Ruleset"];
                };
            };
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["Forbidden"];
            404: components["responses"]["NotFound"];
        };
    };
    putRuleset: {
        parameters: {
            query?: never;
            header: {
                /** @description The version the caller last read, as the resource's entity tag. Required on every update and delete. */
                "If-Match": components["parameters"]["ifMatch"];
            };
            path: {
                /** @description The object's id. */
                id: components["parameters"]["id"];
            };
            cookie?: never;
        };
        requestBody: components["requestBodies"]["Ruleset"];
        responses: {
            /** @description The ruleset as persisted. */
            200: {
                headers: {
                    ETag: components["headers"]["ETag"];
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Ruleset"];
                };
            };
            400: components["responses"]["Validation"];
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["CrossOrigin"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["DuplicateName"];
            412: components["responses"]["PreconditionFailed"];
            428: components["responses"]["PreconditionRequired"];
        };
    };
    deleteRuleset: {
        parameters: {
            query?: never;
            header: {
                /** @description The version the caller last read, as the resource's entity tag. Required on every update and delete. */
                "If-Match": components["parameters"]["ifMatch"];
            };
            path: {
                /** @description The object's id. */
                id: components["parameters"]["id"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Deleted. */
            204: {
                headers: {
                    [name: string]: unknown;
                };
                content?: never;
            };
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["CrossOrigin"];
            404: components["responses"]["NotFound"];
            412: components["responses"]["PreconditionFailed"];
            428: components["responses"]["PreconditionRequired"];
        };
    };
    createRule: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description The object's id. */
                id: components["parameters"]["id"];
            };
            cookie?: never;
        };
        requestBody: components["requestBodies"]["Rule"];
        responses: {
            /** @description The rule as persisted. */
            201: {
                headers: {
                    ETag: components["headers"]["ETag"];
                    Location: components["headers"]["Location"];
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Rule"];
                };
            };
            400: components["responses"]["Validation"];
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["CrossOrigin"];
            404: components["responses"]["NotFound"];
            412: components["responses"]["PreconditionFailed"];
        };
    };
    getRule: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description The object's id. */
                id: components["parameters"]["id"];
                /** @description The rule's id. */
                rule_id: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The rule. */
            200: {
                headers: {
                    ETag: components["headers"]["ETag"];
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Rule"];
                };
            };
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["Forbidden"];
            404: components["responses"]["NotFound"];
        };
    };
    putRule: {
        parameters: {
            query?: never;
            header: {
                /** @description The version the caller last read, as the resource's entity tag. Required on every update and delete. */
                "If-Match": components["parameters"]["ifMatch"];
            };
            path: {
                /** @description The object's id. */
                id: components["parameters"]["id"];
                /** @description The rule's id. */
                rule_id: string;
            };
            cookie?: never;
        };
        requestBody: components["requestBodies"]["Rule"];
        responses: {
            /** @description The rule as persisted. */
            200: {
                headers: {
                    ETag: components["headers"]["ETag"];
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Rule"];
                };
            };
            400: components["responses"]["Validation"];
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["CrossOrigin"];
            404: components["responses"]["NotFound"];
            412: components["responses"]["PreconditionFailed"];
            428: components["responses"]["PreconditionRequired"];
        };
    };
    deleteRule: {
        parameters: {
            query?: never;
            header: {
                /** @description The version the caller last read, as the resource's entity tag. Required on every update and delete. */
                "If-Match": components["parameters"]["ifMatch"];
            };
            path: {
                /** @description The object's id. */
                id: components["parameters"]["id"];
                /** @description The rule's id. */
                rule_id: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Deleted. */
            204: {
                headers: {
                    [name: string]: unknown;
                };
                content?: never;
            };
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["CrossOrigin"];
            404: components["responses"]["NotFound"];
            412: components["responses"]["PreconditionFailed"];
            428: components["responses"]["PreconditionRequired"];
        };
    };
    previewSelector: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** @description The selector to resolve. */
        requestBody: {
            content: {
                "application/json": {
                    selector: components["schemas"]["Selector"];
                };
            };
        };
        responses: {
            /** @description The matched workloads. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        count: number;
                        matched: components["schemas"]["WorkloadRef"][];
                    };
                };
            };
            400: components["responses"]["Validation"];
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["CrossOrigin"];
        };
    };
    listServices: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The services. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        services: components["schemas"]["Service"][];
                    };
                };
            };
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["Forbidden"];
        };
    };
    createService: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: components["requestBodies"]["Service"];
        responses: {
            /** @description The service as persisted. */
            201: {
                headers: {
                    ETag: components["headers"]["ETag"];
                    Location: components["headers"]["Location"];
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Service"];
                };
            };
            400: components["responses"]["Validation"];
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["CrossOrigin"];
            409: components["responses"]["DuplicateName"];
        };
    };
    getService: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description The object's id. */
                id: components["parameters"]["id"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The service. */
            200: {
                headers: {
                    ETag: components["headers"]["ETag"];
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Service"];
                };
            };
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["Forbidden"];
            404: components["responses"]["NotFound"];
        };
    };
    putService: {
        parameters: {
            query?: never;
            header: {
                /** @description The version the caller last read, as the resource's entity tag. Required on every update and delete. */
                "If-Match": components["parameters"]["ifMatch"];
            };
            path: {
                /** @description The object's id. */
                id: components["parameters"]["id"];
            };
            cookie?: never;
        };
        requestBody: components["requestBodies"]["Service"];
        responses: {
            /** @description The service as persisted. */
            200: {
                headers: {
                    ETag: components["headers"]["ETag"];
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Service"];
                };
            };
            400: components["responses"]["Validation"];
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["CrossOrigin"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["DuplicateName"];
            412: components["responses"]["PreconditionFailed"];
            428: components["responses"]["PreconditionRequired"];
        };
    };
    deleteService: {
        parameters: {
            query?: never;
            header: {
                /** @description The version the caller last read, as the resource's entity tag. Required on every update and delete. */
                "If-Match": components["parameters"]["ifMatch"];
            };
            path: {
                /** @description The object's id. */
                id: components["parameters"]["id"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Deleted. */
            204: {
                headers: {
                    [name: string]: unknown;
                };
                content?: never;
            };
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["CrossOrigin"];
            404: components["responses"]["NotFound"];
            409: components["responses"]["InUse"];
            412: components["responses"]["PreconditionFailed"];
            428: components["responses"]["PreconditionRequired"];
        };
    };
    createSession: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** @description The operator password. */
        requestBody: {
            content: {
                "application/json": {
                    password: string;
                };
            };
        };
        responses: {
            /** @description Logged in; the cookie is set. */
            200: {
                headers: {
                    "Set-Cookie"?: string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Me"];
                };
            };
            400: components["responses"]["InvalidRequest"];
            /** @description The password is not correct (`invalid-credentials`). */
            401: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/problem+json": components["schemas"]["Problem"];
                };
            };
            /** @description No password has been set (`no-password`), or the request was cross-origin (`cross-origin`). */
            403: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/problem+json": components["schemas"]["Problem"];
                };
            };
            /** @description Too many attempts from this source in the window (`too-many-attempts`). */
            429: {
                headers: {
                    "Retry-After"?: number;
                    [name: string]: unknown;
                };
                content: {
                    "application/problem+json": components["schemas"]["Problem"];
                };
            };
        };
    };
    deleteSession: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Logged out. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": Record<string, never>;
                };
            };
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["CrossOrigin"];
        };
    };
    listWorkloads: {
        parameters: {
            query?: {
                /** @description The `next_cursor` of the previous page. */
                cursor?: components["parameters"]["cursor"];
                /** @description A `key=value` requirement; repeat to AND keys, repeat a key to OR its values. Restricts to the workloads the selector currently matches. A key or value outside the label grammar (see LabelMap) can match no label and is refused as an invalid parameter. */
                label?: components["parameters"]["label"];
                /**
                 * @description Which workloads to list: the active fleet (the default), or the
                 *     retired workloads. Never both: a retired workload is outside the
                 *     attention ordering the active fleet is listed in. A cursor
                 *     continues the list it was issued for.
                 */
                lifecycle?: components["schemas"]["Lifecycle"];
                /** @description Page size; the read model's default and maximum apply. */
                limit?: number;
                /** @description Restrict to workloads in this enforcement mode. */
                mode?: components["schemas"]["Mode"];
                /**
                 * @description Restrict to workloads in this stored sync state. It does not
                 *     exclude workloads whose `health.owned_table.state` is `absent`
                 *     (enforcement removed on the host): such a workload keeps the sync
                 *     state its agent last recorded and is matched by it, while
                 *     `GET /workloads/counts` counts it in `removed` and in no sync
                 *     state. A page filtered by a sync state can therefore hold more
                 *     workloads than that state's count, by exactly the removed
                 *     workloads in it.
                 */
                sync_state?: components["schemas"]["SyncState"];
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description One page of workloads. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        next_cursor: string | null;
                        workloads: components["schemas"]["Workload"][];
                    };
                };
            };
            400: components["responses"]["InvalidParameter"];
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["Forbidden"];
        };
    };
    getWorkload: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description The workload's id. */
                id: components["parameters"]["workloadID"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The workload. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Workload"];
                };
            };
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["Forbidden"];
            404: components["responses"]["NotFound"];
        };
    };
    getWorkloadLabels: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description The workload's id. */
                id: components["parameters"]["workloadID"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The labels and their version. */
            200: {
                headers: {
                    ETag: components["headers"]["ETag"];
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Labels"];
                };
            };
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["Forbidden"];
            404: components["responses"]["NotFound"];
        };
    };
    putWorkloadLabels: {
        parameters: {
            query?: never;
            header: {
                /** @description The version the caller last read, as the resource's entity tag. Required on every update and delete. */
                "If-Match": components["parameters"]["ifMatch"];
            };
            path: {
                /** @description The workload's id. */
                id: components["parameters"]["workloadID"];
            };
            cookie?: never;
        };
        /** @description The complete label set that replaces the current one. */
        requestBody: {
            content: {
                "application/json": {
                    labels: components["schemas"]["LabelMap"];
                };
            };
        };
        responses: {
            /** @description The labels as persisted, with their new version. */
            200: {
                headers: {
                    ETag: components["headers"]["ETag"];
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Labels"];
                };
            };
            400: components["responses"]["Validation"];
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["CrossOrigin"];
            404: components["responses"]["NotFound"];
            412: components["responses"]["PreconditionFailed"];
            428: components["responses"]["PreconditionRequired"];
        };
    };
    getRenderedPolicy: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description The workload's id. */
                id: components["parameters"]["workloadID"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The rendered policy. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["RenderedPolicy"];
                };
            };
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["Forbidden"];
            404: components["responses"]["NotFound"];
        };
    };
    resendSnapshot: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description The workload's id. */
                id: components["parameters"]["workloadID"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The directive was fired; the snapshot instant as it stood when it was. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ResendSnapshotAck"];
                };
            };
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["CrossOrigin"];
            404: components["responses"]["NotFound"];
            /** @description The workload's agent is offline as last recorded (`agent-offline`); nothing was sent. `last_seen_at` is when it was last heard from, null when never. */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    /**
                     * @example {
                     *       "type": "urn:nolateral:problem:agent-offline",
                     *       "title": "Agent offline",
                     *       "status": 409,
                     *       "last_seen_at": "2026-09-24T18:02:11Z"
                     *     }
                     */
                    "application/problem+json": components["schemas"]["Problem"];
                };
            };
        };
    };
    retireWorkload: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                /** @description The workload's id. */
                id: components["parameters"]["workloadID"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The workload is retired. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["RetirementAck"];
                };
            };
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["CrossOrigin"];
            404: components["responses"]["NotFound"];
            /** @description The workload is already retired (`workload-retired`); `retired_at` is when. */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    /**
                     * @example {
                     *       "type": "urn:nolateral:problem:workload-retired",
                     *       "title": "Workload retired",
                     *       "status": 409,
                     *       "retired_at": "2026-10-20T18:02:11Z"
                     *     }
                     */
                    "application/problem+json": components["schemas"]["Problem"];
                };
            };
        };
    };
    countWorkloads: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description The fleet's counts. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["WorkloadCounts"];
                };
            };
            401: components["responses"]["Unauthenticated"];
            403: components["responses"]["Forbidden"];
        };
    };
}
