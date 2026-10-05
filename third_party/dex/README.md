# Dex Patches

## microsoft-groupmember-scope.patch

Dex's Microsoft/Entra ID connector hardcodes `directory.read.all` as the OAuth
scope for resolving group memberships (`scopeGroups` constant in
`connector/microsoft/microsoft.go`). This grants read access to the entire Entra
ID directory, which violates least-privilege.

The patch replaces it with `GroupMember.Read.All`, which is sufficient for
listing a user's group memberships and resolving group IDs to names.

This should be pusehd upstream.
