# Coverage results

Completion time: **2026-12-11 11:43:48 EST**.

Latest local race and coverage run: **PASS**, with no reported races. This run uses Fedora Go `go1.26.11-X:nodwarf5` with the updated dependencies and includes the tests of both shipped sample policies.

```bash
go test -race -count=1 -coverpkg=./... \
  -coverprofile=/tmp/token-lifetime-release-coverage.out ./...
go tool cover -func=/tmp/token-lifetime-release-coverage.out
```

| Package | Covered statements | Total statements | Coverage |
|---|---:|---:|---:|
| `api/v1alpha1` | 50 | 50 | 100.0% |
| `cmd/webhook` | 42 | 42 | 100.0% |
| `pkg/duration` | 35 | 35 | 100.0% |
| `pkg/policy` | 56 | 56 | 100.0% |
| `pkg/policy/informer` | 34 | 34 | 100.0% |
| `pkg/webhook` | 93 | 95 | 97.9% |
| **Overall** | **310** | **312** | **99.4%** |

These are combined statement totals across the local suite, counting each source block once when exercised by any package's tests. The per-test-package percentages printed with `-coverpkg=./...` use all instrumented packages as their denominator and are not the source-package percentages above.

The only uncovered statements are the two in the unknown-decision-action fallback in `pkg/webhook/handler.go`. This branch deliberately denies requests if the evaluator ever returns an action the handler does not recognize. It remains fail-closed; no test-only injection point was added to force an otherwise impossible action.

The process tests now pass the parent's `-test.gocoverdir` to child test processes so successful child execution is included alongside early exits. Readiness, graceful shutdown completion, and the real ten-second shutdown timeout/forced-close path are included. A valid kubeconfig containing invalid API-server CA PEM exercises dynamic-client construction failure. Entrypoint coverage is 100.0%; overall coverage is 99.4%.

Other validation passed:

- `go vet -tags=integration ./...`
- Startup failure and TLS/SIGTERM process tests without coverage enabled.
- CRD regeneration contract check using controller-gen v0.16.5.
- Ten-second fuzz campaigns for duration parsing and admission decoding after the unreachable-code cleanup.

This report records the latest completed coverage measurement. The namespace-boundary regression covers 40 cases across both shipped policies and Deny/Mutate modes; see [reviews.md](reviews.md) for reviewer identities, review scope, and current validation state. The Go 1.26.12 container build, application race tests under its compiler, nonroot image smoke test, and extracted-binary vulnerability scan also completed; see the review report. Live-cluster tests were not repeated and the image was not published. Go statement coverage does not measure YAML or Makefile recipes; separate manifest, generation, and workflow checks exercise those artifacts.
