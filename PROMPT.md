# Ralph loop prompt — guv2parquet

You are working on `guv2parquet`, a Go CLI that converts a hierarchical GuV Excel sheet into a flat Parquet file for Dremio.

0a. Study `design/PLAN.md` (the specification) — especially §2 (data model), §2.3 (reference example + golden facts), §4 (parsing), §6 (validation).
0b. Study `fix_plan.md` (the task list) and `CLAUDE.md` (build commands, conventions, learnings).
0c. Reference input: `testdata/GuV_Beispiel.xlsx`. Do not modify it.

1. Pick the **single most important unchecked item** in `fix_plan.md` (respect order and dependencies). Do only that one item in this iteration.
2. Before writing code, search the codebase — do not assume something is not implemented yet.
3. Implement it completely. No placeholders, no TODO stubs, no skipped tests. Write table-driven unit tests for the new behaviour.
4. Run the full check: `go build ./... && go vet ./... && go test ./...`. Fix every failure — also failures that are not yours — before continuing.
5. Update `fix_plan.md`: check off the item, add any new tasks or bugs you discovered (as unchecked items, in the right place). Keep it short.
6. If you learned something about building/testing this project, add it in one line to the "Learnings" section of `CLAUDE.md`.
7. Commit: `git add -A && git commit -m "<item>: <short summary>"`.

Rules:
- The golden facts in design/PLAN.md §2.3 are the acceptance criteria. If code and spec disagree, the spec wins; if the spec is wrong or ambiguous, write the question into `fix_plan.md` under "Open questions" and pick another item.
- Stay in this repository. No network access except Go module downloads.
- When **every** item in `fix_plan.md` is checked and all checks pass, append a single line `RALPH_DONE` to the end of `fix_plan.md`, commit, and then output exactly `<promise>RALPH_DONE</promise>`. Never output that promise before this condition is really met.
