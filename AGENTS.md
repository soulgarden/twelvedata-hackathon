# AGENTS.md — Twelve Data alert engine

## Scope and priorities

- Work in this repository. Leave the organizer's checkout at
  `../../twelvedata/hackathon-backend` and its fixtures unchanged. Read the
  [official brief](https://github.com/twelvedata/hackathon-backend/blob/2e3823144cdefe625be24935c35fd06313dd95b6/README.md)
  and [public checks](https://github.com/twelvedata/hackathon-backend/tree/2e3823144cdefe625be24935c35fd06313dd95b6/evals).
  Follow the written contract and organizer clarifications even where the runner
  accepts more. Hidden checks use different inputs.
- Prioritize a working public service early. Pass at least L1 or L2. Each level
  scores only in full. Ties favor code quality, then latency.
- Discuss new scope with the user first. When a specification is needed, draft
  it and agree on it before implementation. Proceed directly with approved work.
- Read [Submission](docs/verification.md#submission) before starting. Preserve
  every task session, including delegated work. Export before closing tools
  that discard history.

## Project references

Start with the [guide](README.md). Follow the [API contract](api/openapi.yaml),
[rule behavior](docs/engine-semantics.md), [architecture](docs/architecture.md)
and [approved decisions](docs/engine-decisions.md). Use the
[test matrix](docs/engine-test-matrix.md) for scenarios, organizer answers
and the basis for each expectation. Keep open questions and proposed tests
separate from agreed requirements. Consult the [indicator research](docs/indicator-research.md)
when checking provider behavior.

Follow [Verification](docs/verification.md) and its
[acceptance checklist](docs/verification.md#acceptance-checklist) for evidence.
See [Run locally with Docker](docs/deployment.md) for container startup.
Design targets alone do not establish support.

## Coordination and review

- The lead sets scope and acceptance criteria, delegates edits and verifies
  integrated results. Run disjoint work in parallel with clear ownership of
  files and interfaces.
- Choose the model and reasoning effort for each assignment by complexity
  and available provider limits. Prefer Astra, Opus or Sol for implementation.
  Gemini and Grok can also handle reviews and small tasks.
- Verify every affected invariant and keep previous levels green. Run validators
  through the [Makefile](Makefile) from the repository root. Have an independent
  reviewer check the actual diff, tests or running build at each stage. Resolve
  findings and recheck before advancing.
- Update [Verification status](README.md#verification-status) by level as
  implementation progresses. Record the build, checks, environment and missing
  evidence. Distinguish local tests, live feeds, public access and assumptions.
- After independent verification, commit significant approved changes in
  focused commits limited to the approved files. Preserve unrelated work and
  leave pending drafts unstaged. Obtain separate authorization to push.

## Implementation

- Prefer the Go standard library. Use `app/<domain>/{controller,service,repository,worker}`
  as needed, a thin `main.go`, Cobra run modes, `gin.New()` with explicit
  middleware and `log/slog`. Use `testing` without testify or mock generators.
  Keep named string constants near their use in production code.
- Change OpenAPI 3.0.3 first. Track [the schema](api/openapi.yaml),
  [generator configuration](api/oapi-codegen.yaml), [go.mod](go.mod) and
  [go.sum](go.sum). Regenerate strict Gin handlers and types with `oapi-codegen`.
  Keep `app/engine/controller/api/api.gen.go` ignored. Never edit it by hand.
- Keep transport in controllers. Validate request envelopes against the
  embedded schema with `kin-openapi`. Scope every user operation to the path's
  `user_id`. Keep domain logic in services. Use `go-playground/validator/v10`
  for domain parameters and custom checks for rule semantics. Report the
  offending field path or tick index.
- Keep persistence in repositories. Store SQL in separate `.sql` files in the
  repository package and embed them with `//go:embed`. Run one active Go engine
  per PostgreSQL database using `pgxpool`.
- Share the evaluator across both tick sources and daily replay. Keep operands,
  operators and data sources independently extensible. Introduce abstractions
  only for behavior used today. Preserve the architecture's transaction,
  recovery and credit limits. Document upstream replay limitations.
  For L4/L5, follow the [disk history and checkpoint requirements](docs/architecture.md#l4-and-l5-targets).

## Safety

- Use runtime secrets and synthetic test values. Keep credentials out of code,
  logs, error URLs, test artifacts and Git. Never commit transcripts or local
  evaluation state. Keep the provider key server-side.
- Obtain authorization before live provider use, external checks or a manual
  restart. Target only the approved test engine. Clean up only rules from your
  own runs. Publishing an image, installing a release and enabling public
  traffic each need separate approval.
