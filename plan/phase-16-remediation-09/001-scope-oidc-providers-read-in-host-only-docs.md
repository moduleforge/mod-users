# Scope The oidc_providers Read In The Host-Only Party Write Docs

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

This task addresses finding XBbL, a finding recorded in this plan's plan/findings.yaml. The work targets the plan branch `plan/managed-login-auth-host` and lands through the ordinary per-task loop.

## Requirements

1. In the SECURITY DEFINER bullet of docs/architecture.md, name only two readers of mod_users.oidc_providers: the party authentication-policy write when it names a required OIDC provider, and the check of whether the party controls a credential, which credential confinement and unconfinement run. Do not say that credential authorization or deauthorization reads oidc_providers.
2. State that the party-policy routes are mounted on a client app as well, and that host-only rests only on the client role's grants: no write on mod_users tables and no SELECT on mod_users.oidc_providers. Say that the database refuses the write and the request fails as an unmapped server error, not as a 403 refusal. Confirm the HTTP outcome against the error mapping before writing it, and if it cannot be confirmed, describe only the database permission refusal.
3. Bring the matching sentences in docs/architecture/sessions-and-tokens.md (the 'Why the entry points are SECURITY DEFINER' paragraph) and docs/consumer-upgrade-notes.md (Database grants) into agreement with requirement 2's description of the outcome. Edit only those sentences.
4. Describe the current model only: no history phrasing, and no plan, phase, task or finding ids. Make no change to code, grants, schema or route mounting, and add no scripts or Makefile targets.

## Validation

1. Reading docs/architecture.md shows the oidc_providers read attributed only to the provider-bound policy write and to the confine/unconfine control check, and the claim matches party_policy.go (GetOIDCProvider in PutAuthnPolicy; partyControlled in ConfineCredential/UnconfineCredential).
2. The three passages agree with each other on routes staying mounted, enforcement through grants, and how the refusal surfaces.
3. Running grep -nE 'deviat|exception|previously|used to|no longer|replaces|instead of the old|formerly' on the edited lines finds no new matches.
4. git diff touches only the three doc files.

## References

- Finding XBbL, a finding recorded in this plan's plan/findings.yaml.
