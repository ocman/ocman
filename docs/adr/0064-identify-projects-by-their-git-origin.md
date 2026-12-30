# Identify projects by their Git origin

The same project can be checked out several times, on one machine or on several. The path cannot show that, because it differs per machine, and the same path can hold something else on another one.

## Decision

Ocman identifies a project by the address of its Git `origin`.

- **Different forms of the address are equal.** SSH and HTTPS addresses of the same repository give the same project.
- **Without an origin, the directory name is used.**
- **A repository is one project,** including all its worktrees and subdirectories.
- **Remotes send their project list to the hub,** which keeps it. Starting a session then does not have to ask every machine.
- **Users can merge projects that ocman does not recognize as the same.** A merge changes only how this hub displays them. Sessions keep their directory and machine, and a merge survives a change of the Git remote.
- **The backend works out the final list.** The frontend receives only the resulting projects and their totals.

## Consequences

Two unrelated repositories without an origin but with the same directory name can be taken for one project. Parts of a monorepo cannot be separate projects. A newly connected machine's projects appear only after its first list arrives. The design is in [spec/multi-remote-support](../../spec/multi-remote-support/architecture.md).
