# Repository instructions

## Documentation and code conventions

- When the documentation and existing code disagree, follow the code's conventions and list every inconsistency you found in your final reply.

## UI styling rules

- Do not apply a colored single-side border (such as `border-left` / `border-inline-start`) to a card with rounded corners, especially a tinted or colored card. If a card uses a left accent border, do not give it `border-radius`; if a card uses rounded corners, do not add a single-side accent border.
- Do not add outer borders/strokes or internal divider lines to cards that have a filled or tinted background color—especially gray dividers on light or subtle tinted surfaces, which look muddy. Use background contrast and spacing instead.

## Temporary files and directories

- Never write to `/tmp` or its descendants, including through tools that default to the system temporary directory.
- Store temporary files and directories in `.tmp/` at the workspace root. Create it as needed and set `TMPDIR` to its absolute path for tools that use it. Set `TMP` or `TEMP` to the same path for tools that use those variables.
- Before each use of `.tmp/`, remove files and directories inside it that have been inactive for more than two hours. Use the latest access or modification time and preserve entries still in use. Keep directories containing active entries. Restrict cleanup to `.tmp/` and avoid following symlinks outside it.

## Commits

- Commit functional changes separately in English according to [Conventional Commits 1.0.0](docs/conventional-commits.md). Descriptions must be imperative and at most 72 characters. See [Commit rules](docs/commit-rules.md).

## Redundancy and refactoring

- Use repository-wide source line counts only to observe trends. Keep them out of acceptance criteria and optimization targets.
- Give each cleanup a structural goal. Remove verified dead code or obsolete compatibility, consolidate mechanisms with the same behavior, or remove pass-through layers that add no value. Verify callers, supported platforms, and migration requirements before deleting code.
- Preserve readable names, useful comments and spacing, error handling, input validation, type and redaction boundaries, concurrency safeguards, timeouts, and test assertions. Avoid packing statements onto one line or replacing clear control flow to improve a metric.
- Apply the Rule of Three before introducing shared abstractions for similar code. Look for at least three cases with the same responsibility that need to change together. Avoid using boolean mode flags or reflection to combine different behaviors.
- For dedicated redundancy refactors, keep behavior equivalent and explain the redundancy removed in each change. Run the tests, Go race checks, and lint checks in [Contributing](CONTRIBUTING.md). Have an independent review agent compare the diff for swallowed errors, weakened checks, reduced readability, and abstractions that increase coupling.

## Sandboxes and concurrency

- A project is one machine. In Shinona that machine is a sandbox: an E2B sandbox, or a Docker container that the SSH provider creates on a Linux host. It is one workspace with one filesystem and one process table.
- The default project is also a project. It keeps its sessions the same way a named project does.
- Many sessions and many agents can use one project at the same time. Do not serialize sessions that share a project.
- Concurrency belongs to the tasks, not to the sandbox. When a sandbox can serve several tasks at the same time, let it do so.
- Turns hold a shared project lease while using the workspace, through cleanup. Resumable turns acquire it for each step. Use the exclusive side of that lease for sandbox lifecycle changes and `WithWorkspace` operations such as Git commits. Terminal workspace operations use a separate shared lease that also excludes sandbox lifecycle changes. Keep provisioning locks scoped to the operation they protect.

## Bug fix workflow

Follow these steps in order for a bug fix. Do not change code in the first step.

1. Write the documentation and the test cases first. The documentation states the intended behavior. The test cases state that behavior and fail on the current code.
2. Commit the documentation and test changes together, push the branch, and open a pull request.
3. Ask the user to review the pull request. Do not start the code change before the user approves it.
4. If the user rejects the review, fold every later documentation and test change into one commit with `git commit --amend`. Keep one commit for the documentation and tests.
5. After the user approves, implement the code in a new commit.
6. Do not change the documentation and test commit after the approval. Put code changes and any follow-up work in new commits.

A test change that is necessary because an existing test asserts the old behavior belongs to the code commit, and you must state that change when you ask for review.
