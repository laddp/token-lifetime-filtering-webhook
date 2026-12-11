# Token Lifetime Filtering Webhook

This is the authoritative project plan and design document. Project decisions, implementation status, and operational notes belong here. The former `.cursor` plan has been consolidated into this document and the `.cursor/` directory removed; `.codex/` and `.agents/` contain no project files.

## AI development handoff

### Start here

Read root [AGENTS.md](../AGENTS.md), this plan, then [README.md](../README.md) for user workflows. Consult [coverage.md](coverage.md) for the latest test measurement and [reviews.md](reviews.md) for review scope, versions, and automated dependency scan results. The implementation, manifests, and Makefile are the evidence for current behavior; resolve documentation drift in the same task.

Inspect `git status --short` and the diff before editing. Version 1.0.0 includes the reviewed implementation, tests, and documentation in the release commit identified by the annotated `v1.0.0` Git tag. Inspect the index and preserve any subsequent working-tree changes. Commit-message requirements are collected below under **Commit message notes**.

### Next work, in priority order

1. **Publish and validate the version 1.0.0 image when ready.** The source release is identified by the annotated `v1.0.0` Git tag. The validated local image is tagged `quay.io/pladd/token-lifetime-webhook:1.0.0`. The dependency updates and local release-image validation are complete. Registry push and deployment remain separate steps. Before deployment, select an explicit disposable test target and repeat live lifecycle validation against the exact published image digest. Deployment defaults remain `:latest`; use the versioned image explicitly for the release.

### Dependency and release baseline

`go.mod` requires Go `1.26.0`; the release builder uses `docker.io/library/golang:1.26.12` with `GOTOOLCHAIN=local`, preventing implicit toolchain downloads inside the build. Local checks use the installed Fedora Go `1.26.11-X:nodwarf5` (`golang-1.26.11-2.fc44.x86_64`) as requested. Leave system Go unchanged; updating cached module dependencies is authorized.

Current selected modules: `golang.org/x/net v0.64.0`, `x/oauth2 v0.27.0`, `x/sys v0.50.0`, `x/term v0.48.0`, and `x/text v0.44.0`; Kubernetes libraries remain `v0.31.2`. Module sources come from the upstream Go cache, with no Fedora source replacements. `go mod tidy` classifies test-imported `sigs.k8s.io/yaml v1.4.0` as direct. The newer Go directive also selects Go 1.26 default compatibility behavior; local and container process/TLS/shutdown tests pass with it.

Source/test vulnerability scans report no findings. The actual release binary reports zero symbol/package findings and one module-only notice, GO-2026-7038: its affected JSON v2 package is absent, and legacy JSON is affected only starting in Go 1.27. See [reviews.md](reviews.md) for the assessment, exact versions, completion times, image/base digests, binary checksum, and reproduction commands.

The Linux/amd64 nonroot release image was built locally, its extracted Go 1.26.12 binary scanned, and its executable smoke-tested under a read-only filesystem with capabilities dropped. Application race tests also pass inside the builder with Go 1.26.12. The full Fedora-host race/coverage suite, integration-tag vet, workflow/deployment-order tests, and controller-gen v0.16.5 CRD regeneration contract pass. No image was pushed or deployed; the live-cluster lifecycle results below describe the earlier published image.

### Validation and reporting

| Change | Checks |
|---|---|
| Go implementation or tests | Format changed Go files; run `make test-race` and `go vet -tags=integration ./...`. Refresh coverage when implementation or test coverage changes, using the command in `coverage.md`. |
| API types or CRD | Also run `make generate`, `make manifests`, and `make test-generated`; inspect generated diffs for defaults, validation, and printer columns. |
| Manifests or Makefile workflows | Run `go test ./test/workflow`; build the image when validating image/build-context changes. |
| Dependencies, toolchain, or security-relevant behavior | Run the applicable source, test/tag, and built-binary govulncheck commands in `reviews.md`; assess findings and update that report. Request/run an appropriate code/security review for substantive changes, recording the actual reviewer capabilities and scope. |
| Documentation only | Check changed links and `git diff --check`; do not rerun tests or relabel historical completion times solely for prose changes. |

Update this plan alongside behavior, configuration, artifact, workflow, or test changes. Keep `coverage.md` and `reviews.md` as single current reports, with completion date, time, and timezone; capture the exact completion time as each run ends. Record actual commands, versions, findings, and limitations. Update a report when its underlying results change; do not claim an old review or deployed image validates newer changes. Keep commit-message instructions in this plan only. Report the final changes, checks, material limits, and plan status when finishing a task.

Live integration tests require an explicitly selected disposable OpenShift test cluster: they replace this project's installation and do not restore prior policy state. Follow the integration requirements below; ordinary local checks do not deploy or publish. Credentials and local research in ignored `stuff/` are outside the product.

### Portable setup

Use repository-declared Go/module requirements and `make help` as the setup baseline. Local tests require Go and Make; process tests open localhost listeners and exercise signals, and the shutdown-timeout test takes ten seconds. API generation uses controller-gen v0.16.5 by default, installed by the generation targets; `CONTROLLER_GEN` can select another executable path. Image work needs Podman, and cluster work needs `oc`, registry access, and the appropriate kubeconfig. Install govulncheck separately and record its real package/build version when its banner is incomplete.

Workstation paths, custom Go build suffixes, extension versions, reviewer skill locations, and `/tmp` binaries in `reviews.md` describe the recorded environment; they are not portable project prerequisites. Recreate temporary binaries before scanning and use an equivalent available review capability when local skills are absent, documenting the difference. Never assume credentials, a named cluster, or a published image from a prior session are available or current.

## Implementation status

The original implementation milestones are complete:

- [x] Scaffold the Go module, Makefile, Dockerfile, and ignore rules.
- [x] Define the singleton TokenLifetimePolicy API and generate CRD/deepcopy files.
- [x] Implement duration parsing, namespace exemptions, the singleton reader, and policy evaluation.
- [x] Implement admission handling, JSON patches, health/readiness endpoints, and metrics.
- [x] Provide OpenShift RBAC, Deployment, Service CA integration, webhook registration, and sample policies.
- [x] Add unit tests and README usage examples.

## Goal

A focused Go admission webhook that intercepts `CREATE` on `serviceaccounts/token` and enforces a **singleton** `TokenLifetimePolicy` named `cluster`, either **denying** over-limit requests or **mutating** `expirationSeconds` down to the configured max. Optional namespace glob exemptions skip enforcement for matching namespaces. OAuth tokens are out of scope (OpenShift webhook-restricted).

## Architecture

```mermaid
flowchart LR
  Client["oc create token / TokenRequest"] --> API["kube-apiserver"]
  API -->|"AdmissionReview"| WH["token-lifetime-webhook"]
  WH --> Cache["Policy informer cache"]
  Cache --> CRD["TokenLifetimePolicy/cluster"]
  WH -->|"allow / deny / patch"| API
```

**Decision flow:**
1. Read the singleton `TokenLifetimePolicy` named `cluster`
2. If it does not exist → allow unchanged
3. If request namespace matches `spec.exemptNamespaces` → allow unchanged (exempt)
4. Parse `spec.maxExpiration` to seconds (invalid duration → fail closed with a clear message)
5. If requested `expirationSeconds` is positive and ≤ max → allow
6. Treat omitted or nonpositive `expirationSeconds` as unbounded; enforce it just like an over-limit request. If over limit and `onExceed=Mutate` → allow with JSON patch setting `spec.expirationSeconds` to the parsed max
7. If over limit and `onExceed=Deny` → reject with a clear message
8. Ignore any `TokenLifetimePolicy` objects not named `cluster` (log a warning if seen)
9. Fail closed on decode/eval errors when the singleton exists and the namespace is not exempt (`failurePolicy: Fail`)

Use a single **mutating** webhook (can return patches or set `allowed: false`).

## CRD: `TokenLifetimePolicy`

`tokenfiltering.openshift.io/v1alpha1` — cluster-scoped **singleton**. Canonical name: `cluster` (OpenShift config convention).

```yaml
apiVersion: tokenfiltering.openshift.io/v1alpha1
kind: TokenLifetimePolicy
metadata:
  name: cluster
spec:
  maxExpiration: 1y          # human-readable; default 1y
  onExceed: Mutate           # Deny | Mutate  (default: Mutate)
  exemptNamespaces:          # optional globs; omit/empty = no exemptions
    - openshift
    - openshift-*
    - kube-*
```

**Duration field (`maxExpiration`):**
- Type: string
- Default when omitted / empty: `1y` (365 days = `31536000` seconds)
- Accepted units (Go-style, case-insensitive): `s`, `m`, `h`, `d`, `w`, `y`
  - Examples: `3600s`, `60m`, `24h`, `7d`, `1y`, composites `1h30m`, `2d12h`
- Parser and readable formatter live in `pkg/duration`; not `time.ParseDuration` alone (no `d`/`w`/`y`)
- Comparisons and JSON patches always use integer seconds against `TokenRequest.spec.expirationSeconds`
- Over-limit denial and mutation reasons show requested and maximum lifetimes using canonical `y`/`w`/`d`/`h`/`m`/`s` composites plus exact seconds (e.g. `2y (63072000s)`); years are 365 days. Values below a minute appear only as seconds. Nonpositive/omitted requests remain `unspecified`. Formatting uses int64 seconds directly, avoiding nanosecond duration overflow.
- Reject numeric, multiplication, or composite-sum overflow beyond signed 64-bit integer seconds with a clear error; never use a wrapped value.
- Components use unsigned integer counts; fractional values, signed values, unknown units, and numbers without units are rejected. Whitespace is ignored. Zero-valued durations such as `0s` currently parse successfully: Deny rejects positive/unbounded requests and Mutate patches to zero; downstream API validation still applies.

**Namespace exemptions (`exemptNamespaces`):**
- Type: `[]string` of shell-style globs (`path.Match` semantics: `*`, `?`, character classes)
- Omit or empty list → **no exemptions**; policy applies to all namespaces
- Non-empty → if the request namespace matches **any** entry, skip enforcement (allow)
- Trim whitespace from each entry and ignore empty entries. Patterns are evaluated in order: an invalid pattern encountered before a match returns an error; the first match stops evaluation.
- No match → enforce as usual
- No SA targeting
- Recommended OpenShift starting point (shipped in the primary sample, **not** as a CRD schema default so empty stays “no exemptions”):
  - `openshift` — the bare platform namespace
  - `openshift-*` — platform operands/operators
  - `kube-*` — `kube-system`, `kube-public`, `kube-node-lease`
- Keep `kube-*`: there is no standard bare `kube` namespace to include. The sample exemptions match bare `openshift` and hyphenated platform namespaces; names such as `openshiftcustom` remain subject to enforcement.
- Do **not** exempt `default` or normal user namespaces

Enforcement:
- Only `metadata.name: cluster` is honored
- CRD CEL: `self.metadata.name == 'cluster'` so non-singleton names are rejected by the API
- The schema validates field types and the Deny/Mutate enum, but duration syntax and exemption glob syntax are checked at request evaluation time. The API has short name `tlp`, printer columns `MaxExpiration` and `OnExceed`, and an empty status type with no status controller.

Samples in `config/samples/`:
- `tokenlifetimepolicy-cluster.yaml`: `1y` maximum, Mutate, and the recommended exemptions above.
- `tokenlifetimepolicy-mutate.yaml`: `30d12h` maximum, Mutate, and the same exemptions. Deny is demonstrated by patching the singleton in the README; there is no separate Deny sample file.

## Project layout

```
/
├── AGENTS.md             # agent entry point and project working agreements
├── api/v1alpha1/          # TokenLifetimePolicy types + deepcopy
├── cmd/webhook/main.go    # entrypoint
├── pkg/
│   ├── webhook/           # AdmissionReview handler, deny / JSON-patch
│   ├── duration/          # duration parser and readable formatter
│   └── policy/            # singleton store, informer, exempt ns globs, evaluator
├── config/
│   ├── crd/
│   ├── deploy/            # Namespace, SA, RBAC, Deployment, Service
│   ├── webhook/           # MWC, registered only after workload readiness
│   └── samples/           # default 1y and alternative 30d12h Mutate policies
├── test/
│   ├── workflow/          # local manifest and Makefile workflow tests
│   └── integration/       # opt-in live suite plus local cleanup/path tests
├── hack/boilerplate.go.txt # header for generated deepcopy code
├── docs/
│   ├── plan.md            # authoritative project plan and design
│   ├── coverage.md        # latest recorded coverage results
│   └── reviews.md         # review timestamps, reviewers, versions, current state
├── .containerignore      # allowlisted Podman build inputs
├── Dockerfile
├── Makefile
├── go.mod
└── README.md
```

Research artifacts already in the repo (kubeconfigs, logs, htpasswd) stay untracked via `.gitignore`; they are not part of the product.

## Implementation details

### Webhook handler (`pkg/webhook`)

- Decode `admissionv1.AdmissionReview`
- Only handle `CREATE` on `v1/serviceaccounts` subresource `token`
- Bound admission bodies to 1 MiB. Body read failures (including oversized requests), malformed outer AdmissionReviews, and missing requests return HTTP 400. Otherwise return a JSON `admission.k8s.io/v1` AdmissionReview with the request UID preserved; policy denials are admission responses rather than HTTP errors. Unrelated resources/operations allow unchanged without decoding the token or emitting a decision log.
- Read the policy and check namespace exemptions before decoding the token object; no-policy and exempt requests allow unchanged even if the token object cannot be decoded. The outer AdmissionReview must still be decodable.
- Unmarshal all token requests into `authenticationv1.TokenRequest`; for no-policy/exempt requests, decoding is best effort for logging only. Ignore decoding errors and partially decoded values on these bypass paths; enforced requests still deny on decode errors.
- Pass request namespace + `expirationSeconds` into evaluator
- Switch on result:
  - **Allow** — `allowed: true` (includes exempt namespace / under limit / no policy)
  - **Deny** — `allowed: false` + message (`requested 2y (63072000s) exceeds max 1y (31536000s)`)
  - **Mutate** — `allowed: true` + base64 JSON patch using RFC 6902 `add` at `/spec/expirationSeconds` (sets an absent field or replaces an existing value), preserving the other fields; the response status message contains the mutation reason. Patch construction formats the fixed JSON structure with a base-10 int64 value and returns bytes directly, preserving exact seconds without a fallible encoding path.
- Log ns/sa/requested/max/mode/exempt; report the requested lifetime for decodable bypassed requests; use `requested=unread` for malformed bypassed objects and `mode=none` when no policy exists.
- Allow and mutate decision logs include `expirationTimestamp`, estimated as admission time plus the accepted lifetime (patched maximum for mutations), formatted as UTC RFC3339. It is an estimate because the API server issues the token afterward and may shorten its lifetime. Bypassed requests use their requested lifetime for the estimate. Missing, nonpositive, or unreadable lifetimes log `unknown`; lifetimes exceeding RFC3339's year 9999 also log `unknown`. Calculate with integer Unix seconds rather than nanosecond durations to avoid overflow for long lifetimes. Denial logs have no expiration timestamp.

### Policy controller (`pkg/policy`)

- A client-go dynamic informer in `pkg/policy/informer` lists/watches TokenLifetimePolicy objects with a 10-minute resync period; the store honors only `TokenLifetimePolicy/cluster`. `Run` starts the controller and returns only its cache-sync callback; list/watch failures are asynchronous. Readiness requires the informer to sync.
- The store uses an RWMutex and deep copies on both reads and writes. Add/update events replace the singleton; deletion (including informer tombstones) clears it. Conversion errors are logged and leave the prior store value intact. Updates propagate asynchronously; after initial sync, readiness does not track watch freshness. The handler itself has no cache-sync gate, so normal traffic must respect readiness.
- Duration parsing/formatting is provided by `pkg/duration`; empty maximum defaults to `1y`
- Exempt matcher: `path.Match` over `spec.exemptNamespaces`; empty → enforce everywhere; any match → allow
- Missing-policy and exemption checks precede duration validation. Under-limit requests allow before the over-limit mode switch; the CRD enum normally prevents unsupported nonempty modes from reaching runtime.
- Pure `Evaluate(namespace, expirationSeconds, policy) Decision` — allow | deny | mutate(+value)

### Deployment (`config/deploy`)

- Namespace `token-lifetime-webhook`
- Separate workload manifests in `config/deploy` from webhook registration in `config/webhook`.
- OpenShift install defaults to `quay.io/pladd/token-lifetime-webhook:latest` from `https://quay.io/repository/pladd/token-lifetime-webhook`; users can install the published image directly or select their own registry/repository and tag. The README calls the policy section `Configuration` and places `Logs` immediately after `Usage`, followed by the optional `Building` section. Installation is concise: login prerequisite, ordered apply/wait commands, the Makefile install shortcut, and the default/custom image setting. A separate `Uninstall` section shows the ordered plain-YAML `oc delete --ignore-not-found` commands and `make undeploy` as a shortcut. Operational explanations, private registry credential setup, and a separate TLS explanation are omitted from the README install section; the workload manifests create the namespace. No integrated OpenShift registry or BuildConfig is required.
- Optional custom builds: authenticate to a registry the builder can push to and the cluster can pull from, then run `make image-build` followed by `make image-push` from the repository root with Make and Podman installed. These targets invoke `podman build -t "$(IMG)" .` and `podman push "$(IMG)"`, using the exported or command-line `IMG` value. The `.containerignore` allowlist includes only `Dockerfile`, `go.mod`, `go.sum`, `api/`, `cmd/`, and `pkg/`; research files, kubeconfigs, Git metadata, and build outputs are excluded. Update the allowlist when the Dockerfile requires additional inputs. Build for the cluster node architecture; base images and Go modules must be reachable. Use a repository you can write to when publishing your own build.
- Deployment image: `config/deploy/manifests.yaml` and Makefile `IMG` default to `quay.io/pladd/token-lifetime-webhook:latest`. Edit the Deployment container's `image` field for custom images. Deployment uses plain `oc apply -f config/deploy/manifests.yaml`; there is no Kustomize configuration. `IMG` controls image build/push and `deploy-local`; plain `make deploy` gets its image from YAML. `make deploy` uses `oc` to apply the configured YAML manifests and explicitly restart the Deployment before waiting for rollout, using the published or custom image; `make undeploy` also uses `oc` with plain YAML paths.
- Local development deployment (documented under Development → Local deployment in the README): run `make image-build` then `make deploy-local`. The latter pushes the existing local `IMG` with Podman's `--digestfile`, strips any tag from the destination repository (preserving registry ports), substitutes the pushed digest into a temporary copy of the single-image workload YAML, and invokes `make deploy DEPLOY_MANIFEST=<temporary file>`. The Deployment is pinned to that registry digest, preventing a mutable-tag race. No rebuild is implicit and checked-in YAML is unchanged. The registry must be writable by the developer and pullable by the cluster. Push failure aborts before any cluster commands; temporary files are removed on success or failure. Plain `make deploy` defaults `DEPLOY_MANIFEST` to `config/deploy/manifests.yaml` and continues to consume a published image without pushing.
- Updates: prefer a new image tag and update the Deployment's `image` field. Both `make deploy` and the README's plain-YAML sequence explicitly run `oc rollout restart` after applying the workload and wait for rollout, ensuring same-tag redeployments refresh running pods. The restart runs on every deployment, including first installation; it does not compare registry digests or build/push images. The registry is the source for deployment, so a newer local image must be pushed before redeploying; the README Building section states this explicitly. `imagePullPolicy: Always` refreshes the tag for new pods, but reapplying unchanged manifests does not restart existing pods. Keep webhook registration during normal rolling updates. Cluster-specific registry provisioning and build API recovery are outside the end-user install workflow.
- Install order: apply CRD → wait for Established → apply workload → restart Deployment → wait for Deployment rollout → apply sample policy → register MWC → wait for injected CA bundle. Do not register a fail-closed webhook before its own token mounts and readiness succeed.
- Uninstall order: remove MWC first, then policy, workload namespace, and CRD. Images pushed to the user registry remain there.
- Policy-side exemptions do not bypass webhook outages. If all replicas are unavailable and token mounts block recovery, an administrator must temporarily remove MWC registration, restore readiness, then re-register. Document that this recovery interval has no enforcement.
- CA injection after registration can briefly reject token requests; wait for injection before verification.
- Deployment (2 replicas) with preferred pod anti-affinity and a PodDisruptionBudget requiring one available replica; Service port 443 forwards to the single named `https` container port 8443. Admission, health/readiness, and metrics share this HTTPS listener; do not declare a duplicate `metrics` port for the same port/protocol
- Container resources: requests `10m` CPU / `32Mi` memory, limits `200m` / `128Mi`. The container runs as nonroot with a read-only root filesystem, privilege escalation disabled, and all capabilities dropped. The TLS Secret mounts read-only at `/tls`. HTTPS readiness probes start after 5 seconds and run every 5 seconds; liveness starts after 10 seconds and runs every 20 seconds.
- TLS via OpenShift service CA (Service secret injection + `service.beta.openshift.io/inject-cabundle: "true"` on the webhook config)
- RBAC: get/list/watch `tokenlifetimepolicies`
- `MutatingWebhookConfiguration` excludes the webhook's own `token-lifetime-webhook` namespace to permit startup and recovery. All other namespace exemptions are policy-side so globs stay dynamic without rewriting the MWC:

```yaml
rules:
  - apiGroups: [""]
    apiVersions: ["v1"]
    resources: ["serviceaccounts/token"]
    operations: ["CREATE"]
failurePolicy: Fail
sideEffects: None
admissionReviewVersions: ["v1"]
reinvocationPolicy: IfNeeded
```

The own-namespace exclusion uses `kubernetes.io/metadata.name` with `NotIn`. Those requests never reach this webhook and therefore have no webhook decision log or counter increment; the bypass expiration logs apply to requests received without a policy or matching policy exemptions.

### Ops surface

- Logs are written to the webhook container logs. The README's `Logs` section documents following both replicas with `oc logs -n token-lifetime-webhook -l app.kubernetes.io/name=token-lifetime-webhook -c webhook --prefix --tail=100 -f`, decision fields (including second-based lifetimes and bypass values), and the OpenShift console pod Logs view.
- Sample decision messages omit pod/klog prefixes and show under-limit allowance, capped mutation, denial, namespace exemption, no-policy allowance, and a malformed bypass. Timestamp examples use a stated admission time and the accepted lifetime; bypasses show `max=0`, no-policy uses `mode=none`, and unreadable lifetimes show `expirationTimestamp=unknown`.
- Flags: `--listen` (default `:8443`), `--tls-cert` (default `/tls/tls.crt`), `--tls-key` (default `/tls/tls.key`), and `--kubeconfig` (optional), plus klog flags. Kubernetes credentials use explicit `--kubeconfig`, then the `KUBECONFIG` environment value as a filename, then in-cluster config; an invalid selected file does not fall back to another source.
- HTTPS requires TLS 1.2 or newer. HTTP timeouts: read headers 10 seconds, read 15 seconds, write 10 seconds, idle 60 seconds. SIGINT/SIGTERM cancels the informer and drains HTTP requests for up to 10 seconds, then closes remaining connections. Certificates are loaded at server startup; there is no certificate-file reload watcher, so restart the workload to load renewed serving certificates.
- `/healthz` and `/readyz` (ready when policy informer synced)
- Metrics via stdlib `expvar` JSON at `/metrics`: `token_lifetime_webhook_decisions_allow`, `token_lifetime_webhook_decisions_deny`, and `token_lifetime_webhook_decisions_mutate`. There is no Prometheus label-based counter or latency histogram.
- Counters are process-local and reset on restart. Unrelated admission requests increment allow; malformed outer reviews/body failures have no admission decision counter. Normal policy decisions emit the documented decision line; early decode/glob failures do not, and evaluation errors emit a separate error log. At klog verbosity 4, admission requests also log handler elapsed time. Health/readiness/metrics use the same listener without separate application authentication or client-certificate validation.

### Tests

- Unit: duration parser — `s`/`m`/`h`/`d`/`w`/`y`, compounds, invalid input, empty → `1y`, int64 boundary and numeric/multiplication/sum overflow
- Unit: exempt namespace globs — empty/none, exact `openshift`, `openshift-*` (hyphenated namespaces), enforcement for non-hyphenated names such as `openshiftcustom`, match → allow, no match → enforce, invalid pattern error handling
- Unit: duration formatter — zero/negative, all units, composites, int64 maximum, positive format/parse round trips.
- Unit: evaluator — readable denial/mutation reasons, exact seconds, unspecified requests, second-only values, and int64 maximum; missing policy allows; Deny/Mutate over and under limit; exempt ns skips enforcement
- Unit: webhook — deny response; mutate JSON patch; allow path; malformed token objects with no policy / exempt namespace / enforced namespace; positive under/at/over-limit and omitted/nonpositive expiration in both modes
- Unit: decision logs — UTC expiration for under/at-limit allows, capped mutations and omitted requests; no timestamp for denials; requested-lifetime estimates for no-policy/exempt requests even above the policy maximum; bypasses remain allowed without patches for malformed, partially decoded, omitted, zero, and negative lifetimes, logging unknown expiration where needed; unknown for unrepresentable allow/mutate lifetimes; lifetimes beyond `time.Duration` range remain accurate.
- Unit: non-`cluster` policy objects are ignored by the reader
- Sample-policy regression: both checked-in policies are loaded from YAML; 40 namespace/mode cases preserve platform exemptions and enforce against non-hyphenated `openshift`/`kube` tenant names and ordinary user namespaces.
- Makefile: plain `make` defaults to `help`, which lists every public target and its description from inline `##` annotations. `make help` is equivalent. Targets: `help`, `all` (alias for `build`), `build`, `test`, `test-race`, `test-generated`, `test-integration`, `fmt`, `vet`, `generate`, `manifests`, `image-build`, `image-push`, `image-clean`, `deploy`, `deploy-local`, `undeploy`, and `clean`. The README Development section is ordered as Go/Make prerequisites and target discovery, local binary build/output/flags/endpoints, local-image deployment, local tests (unit/process/manifest/workflow, generation, and fuzzing), then opt-in integration tests with their cluster and image requirements.
- Cleanup: `make clean` removes only `bin/`. `make image-clean` invokes `podman image rm --ignore "$(IMG)"` to remove the selected local image/tag, succeeding if absent. It does not force removal of images in use or globally prune Podman storage. Retained intermediate images/build cache, shared Go caches, unrelated images/containers, and registry images remain. The README Development section documents both cleanup targets after integration tests.
- API generation: `make generate` regenerates deepcopy code; `make manifests` regenerates the CRD under `config/crd`. Both use `controller-gen` from `sigs.k8s.io/controller-tools` (default `v0.16.5`, override with `CONTROLLER_TOOLS_VERSION`), installed automatically if missing.
- CRD regeneration: `api/v1alpha1/doc.go` supplies package generation and group markers; `types.go` supplies `MaxExpiration`/`OnExceed` printer-column markers. These fix regeneration that previously produced an empty `_.yaml` or dropped printer columns. `test/workflow/generation_test.go` generates into a temporary directory and compares the complete CRD contract with checked-in YAML, ignoring descriptions, generator metadata annotations, and empty subresources. Defaults, CEL rules, enum values, field types, scope, names, and printer columns must match. `make test-generated` installs the configured generator if missing and runs this check explicitly; ordinary local tests run it when `CONTROLLER_GEN` is set or `controller-gen` is on PATH, otherwise skip it. Checked-in YAML is not rewritten.

### Additional test coverage and execution

- Informer tests in `pkg/policy/informer/informer_test.go` use a fake dynamic client and watch to cover initial list/cache sync, live add/update/delete propagation, singleton filtering, failed initial list, cancellation, malformed objects, and deletion tombstones. The deletion callback delegates to a small `remove` helper so real callback handling and tombstone tests share the same path; behavior is unchanged.
- Watch recovery tests close a synced watch and verify enforcement after reconnection, then separately inject an expired resource version to force a relist after an update or deletion while disconnected. They assert the recovered policy, unchanged initial-sync readiness semantics, and cancellation of the replacement watch.
- Concurrent admission tests run four request workers while a writer alternates correlated Deny/maximum and Mutate/maximum policy snapshots and deletes the singleton. Every denial, patch/reason pair, or no-policy allowance must reflect one complete policy snapshot; the race detector checks shared access.
- Admission configuration-boundary tests cover `0s` maximums (including zero-valued patches), malformed/fractional/signed/overflow/numeric-only durations, and exemption ordering, trimming, and bypass-before-duration-validation behavior. They document current zero-maximum behavior without changing downstream API validation.
- API tests in `api/v1alpha1/types_test.go` exercise group helpers, scheme creation, policy/list serialization round trips, metadata/exemption/list deep-copy isolation, nil receivers, and preservation of nil versus empty lists.
- `FuzzParse` in `pkg/duration/fuzz_test.go` checks results against an independent regular-expression/arbitrary-precision model plus formatter round trips. `FuzzAdmissionDecode` in `pkg/webhook/fuzz_test.go` exercises malformed and valid reviews in no-policy, Deny, and Mutate modes; it asserts response envelopes/UIDs, bypass behavior, and valid cap patches (including patch application for object-valued specs). Input sizes are bounded for fuzz throughput. An inline admission seed preserves the mixed-case `ResourCe` regression covering Kubernetes' case-sensitive handling of unknown JSON fields; no separate corpus file is needed. Seed cases run in normal tests; longer campaigns use `go test ./pkg/duration -run '^$' -fuzz '^FuzzParse$' -fuzztime=30s` and the equivalent `./pkg/webhook` / `FuzzAdmissionDecode` command documented in README.
- Admission protocol tests in `pkg/webhook/protocol_test.go` cover malformed outer AdmissionReview and missing request, UID preservation, unrelated group/version/resource/subresource/operation bypass, invalid-policy denials, exact JSON Patch type/operation, and applying patches to omitted/zero/over-limit expirations and an int64-maximum policy cap while preserving audiences. JSON Patch application uses the test-only `gopkg.in/evanphx/json-patch.v4` dependency, also needed by client-go's fake client.
- Store tests in `pkg/policy/store_test.go` verify input/output deep-copy isolation, ignored nil inputs and non-singleton deletions, and concurrent reads/writes/deletions under the race detector.
- Endpoint tests cover healthy and ready responses, unready and nil-callback readiness, and per-decision metric counter increments. `cmd/webhook/main_test.go` covers explicit kubeconfig precedence over `KUBECONFIG`, environment precedence over in-cluster lookup, invalid paths not silently falling back, missing in-cluster credentials, and informer sync wait completion/cancellation.
- Deployment workflow tests in `test/workflow/deploy_test.go` stub Podman and `oc` to verify local push-before-deploy, exact digest pinning (including tagged and untagged registry-port references), preserved workload YAML, readiness-before-registration, cleanup, and aborts on push/rollout failure. They also verify that dry runs do not push and plain `make deploy` does not publish an image. These tests make no registry or cluster changes.
- `test/integration/cleanup_test.go` runs locally without the integration tag and uses a fake command runner to test replacement of an existing installation, webhook-first deletion, bounded deletion waits, repeated resets, namespace ownership, preservation of unrelated resources, aborts on inspection/deletion failures, and classification of explicit denials from this webhook. The live suite uses the same reset/removal helpers. A policy rejection is identified by the configured webhook name, an explicit denial, and the over-limit message; it does not assume the API server labels webhook denials as Forbidden.
- `make test` runs local unit, process, manifest, and workflow tests; `make test-race` adds the race detector. Neither includes live cluster tests.
- `test/integration/webhook_test.go` is opt-in via the `integration` build tag. `make test-integration` requires `WEBHOOK_TEST_KUBECONFIG`, pointing to an OpenShift test cluster with cluster-admin access, `oc`, Go, and pull access to the image under test. Relative `WEBHOOK_TEST_KUBECONFIG` paths are resolved from the repository root, independent of the Go test package working directory; absolute paths are preserved. `test/integration/paths_test.go` covers relative/dot-relative/parent/absolute paths and loads a temporary kubeconfig outside the package directory. `WEBHOOK_TEST_IMAGE` selects that image; default is `quay.io/pladd/token-lifetime-webhook:latest`. Build and push the current code first to test local changes. Before installing, the suite removes any existing project MWC, named Deployment/Service/ServiceAccount/PodDisruptionBudget/TLS Secret, ClusterRoleBinding/ClusterRole, and CRD (including its policies). Deletion is bounded and awaited; failures stop reset before installation. The MWC is always removed first. Existing installation/policy state is not restored. A pre-existing workload namespace and its unrelated objects are retained; a workload namespace created by the suite is removed at final cleanup. No global deletes or label-wide pruning are used.
- Integration coverage: install the real CRD and workload YAML; verify CRD defaults, singleton restriction and mode enum; wait for workload readiness before registration and Service CA injection; exercise no-policy allowance, default one-year mutation, live maximum/mode updates, under-limit allowance, namespace exemptions, and policy deletion/recreation. Validate both admitted expirationSeconds and issued JWT lifetime/expirationTimestamp without logging tokens. Scale all webhook replicas down to verify fail-closed behavior and self-namespace token access, unregister temporarily to permit requests, restore readiness, re-register, and verify enforcement returns. Cleanup removes registration first, then the named workload/RBAC/CRD resources and the generated test namespace; it removes the workload namespace only if created by the suite.
- Validation on 2026-12-10: the full local suite passes with the race detector and `go vet -tags=integration ./...` passes. The live lifecycle suite passed all eight subtests on the documented development cluster using the default published `quay.io/pladd/token-lifetime-webhook:latest` image. It replaced the existing installation and verified CRD defaults/validation, no-policy allowance, one-year mutation, live maximum/mode updates, exemptions, policy deletion/recreation, and outage/recovery. Post-test checks confirmed project workload/RBAC/MWC/CRD resources were removed and the pre-existing namespace remained. That validation did not build or publish a new image.

### Added regression tests and current coverage

The latest results, reproduction commands, statement counts, and validation limits are recorded in [coverage.md](coverage.md). Keep this single report updated and record its completion date, time, and timezone. Capture the exact completion time immediately for future coverage runs and reviews; report completion times only, without start times or timing provenance.

- `test/workflow/manifests_test.go` strictly decodes the checked-in workload and webhook YAML into Kubernetes types, rejects duplicate port/protocol declarations, checks named Service/probe port references and selector/protocol consistency, and verifies webhook Service wiring and fail-closed configuration. Negative fixtures reproduce the duplicate `metrics`/`https` port bug and broken Service/probe references. The live integration suite additionally runs a server-side dry-run with `--warnings-as-errors` after initial workload application.
- `test/workflow/cleanup_test.go` uses a fake Podman to cover default/custom image selection, absent-image success, repeated cleanup, and propagation of in-use/storage failures without forced removal or global pruning. A temporary filesystem fixture verifies `make clean` removes only `bin/`. No real images or project binaries are deleted by these tests.
- `cmd/webhook/process_test.go` launches the real `main` in isolated subprocesses using temporary certificates and a TLS fake Kubernetes API with a real list/watch exchange. It tests readiness after cache sync, all four documented endpoints (`/mutate`, `/healthz`, `/readyz`, `/metrics`) over verified TLS, readable denial output and counters, rejection of TLS below 1.2, SIGTERM shutdown, and preservation of an active request during shutdown. Startup failure tests cover missing/invalid certificates, a missing key, an occupied listener, an invalid kubeconfig, and valid kubeconfig structure with invalid API-server CA PEM that fails during dynamic-client transport construction. In-cluster credential-source success/error selection is tested through an injected loader; loading real mounted credentials is delegated to client-go and remains part of live-cluster validation.
- Subprocess coverage collection forwards the parent test binary's nonempty `-test.gocoverdir` setting before the application-argument separator. Successful child test runs then emit counters into the same intermediate directory collected by the parent, complementing inherited `GOCOVERDIR` for early-exit paths. Child processes do not share a text coverage-profile filename; the parent produces the combined profile. Non-coverage runs omit the directory flag.
- The active-request test exposed an early-exit bug: `ListenAndServeTLS` returned when the listener closed before the shutdown goroutine finished draining requests. `main` now waits for shutdown completion; the grace period remains 10 seconds and an exceeded/failed graceful shutdown closes remaining connections. Kubeconfig selection uses a small dependency-injection helper while production still calls `rest.InClusterConfig`.
- `TestProcessShutdownTimeoutClosesStuckRequest` waits for `100 Continue` to establish that the real handler is reading a body, leaves that body pending, and sends SIGTERM. It verifies the real ten-second grace period, the deadline/force-close diagnostic, closed client connection, and successful bounded process exit. No test-only production timeout setting is introduced; the local suite now includes this ten-second wait.
- Policy edge-case tests cover malformed-glob error propagation and empty/whitespace exemption entries. A response-writer fixture covers HTTP encoding/write failure handling.

Coverage rechecked with `go test -race -count=1 -coverpkg=./... -coverprofile=... ./...`; latest completion time **2026-12-11 11:43:48 EST**: the local suite passes with no reported races. Combined cross-package statement coverage after unreachable-code cleanup, subprocess coverage collection fixes, and the dynamic-client failure test is 99.4% overall (310/312 statements): `pkg/duration` 100%, `pkg/policy` 100%, `pkg/policy/informer` 100%, `pkg/webhook` 97.9%, `cmd/webhook` 100% (42/42), and `api/v1alpha1` 100%. Successful child-process coverage now joins the combined profile, including readiness, shutdown completion, and the shutdown-timeout fallback. The dynamic-client construction failure is covered by an invalid API-server CA PEM fixture that reaches the real transport setup error path.

Remaining limits: live Service CA/CRD/outage validation has passed against the published image; testing a different local build still requires pushing that build and selecting it with `WEBHOOK_TEST_IMAGE`. The lifecycle test remains opt-in via `WEBHOOK_TEST_KUBECONFIG`. The only remaining uncovered statements are the two in the deliberately retained unknown-action fail-closed branch; no injection points are added merely to reach that branch. API/list/registration helpers and the real shutdown-timeout fallback now have explicit behavioral tests. Go statement coverage does not measure YAML or shell recipes; their explicit validation/workflow tests provide those checks.

Unreachable-code cleanup removed the duration parser's redundant `sawUnit`/no-units and negative-total checks, the informer's always-nil error return and caller startup-error branch, the impossible patch-encoding error path and unused patch-operation struct, and the API package's unused duplicate `DefaultMaxExpiration` constant. Empty-input defaulting, earlier syntax errors, and checked arithmetic still enforce the parser's nonnegative int64 invariant; runtime defaults remain in `pkg/duration`. The handler's unknown-action branch remains a deliberate fail-closed safeguard for future evaluator changes. Patch-application regression coverage includes the exact int64 maximum.

Project review on 2026-12-11 compared this plan with all implementation packages, API/CRD definitions, manifests, both policy samples, Dockerfile/build inputs, Makefile, README, and local/live test sources. The expanded local race/coverage suite, `go vet -tags=integration ./...`, real CRD regeneration check with controller-gen v0.16.5, and ten-second fuzz campaigns for both targets passed. Coverage rose from 84.9% to 96.0% after the added tests, then to 97.4% after unreachable-code cleanup, and to 99.4% after fixing subprocess collection and testing dynamic-client construction failure. Parser/patch fuzz campaigns passed again after cleanup; the full race/coverage suite and vet passed again after the subprocess changes. Targeted startup/SIGTERM tests also passed without coverage enabled. A Go 1.26.12 release image has now been built and checked locally as recorded above; no image was published and no live-cluster validation was repeated. The 2026-12-10 results above are historical. The recent expiration-log changes and sample namespace rules are covered locally, not verified in a newly deployed image or applied cluster policy.

### Code and security reviews

[reviews.md](reviews.md) records completion times (code review results confirmed at `2026-12-11 11:09:22 EST`, security review approximately `2026-12-11 11:08 EST`), base commit/scope, detailed AI reviewer identities and capabilities, and current validation state. Reproduction metadata includes local Codex CLI `0.177.0-alpha.2.1`, extension `26.1209.21055`, Go `1.26.11-X:nodwarf5`, Git `2.56.1`, GNU Make `4.4.1`, controller-gen `v0.16.5`, dependency versions, exact review-skill SHA-256 hashes. Exact model snapshot and sampling settings are unavailable, so matching tool versions cannot guarantee identical AI output. Code review used the primary Codex GPT-6-family agent `/root` in place under the Bugbot fallback instructions; security review used a separate general Codex agent `/root/security_review` because dedicated review-agent types were unavailable. The separate security review preceded the final namespace configuration. Current sample exemptions are `openshift`, `openshift-*`, and `kube-*`; tests load both actual sample YAML files and verify platform exemptions and tenant namespace enforcement in Deny/Mutate modes. The primary agent verified the current state with local tests; no second independent security review or cluster update was performed.

The dependency/build follow-up self-review completed at **2026-12-11 11:46:04 EST**, using the same primary reviewer and Bugbot in-place fallback; Bugbot found no bugs. Scope includes the current Dockerfile, module/checksum updates, build allowlist, CRD generation compatibility, deployment ordering, and validation records. The separate earlier security review was not rerun.

Automated Go vulnerability scans use the systemwide `/usr/bin/govulncheck`, RPM `govulncheck-1.1.4-1.20260218gita9cf566.fc44.x86_64` (embedded commit `a9cf566971d512048614ae269b160fe47a1fceb3`; banner `v0.0.0`). Source completed at **2026-12-11 11:43:26 EST**, test/integration-tag source at **2026-12-11 11:43:31 EST**, and the actual release-image binary scan at **2026-12-11 11:45:35 EST**. All exit 0; source/tests have no findings and the release binary has the single module-only JSON notice assessed above. Tests were statically analyzed with the integration tag, not executed against a cluster. [reviews.md](reviews.md) records scanner identity, exact image/binary identities, commands, results, and scope limits.

### Commit message notes

Keep all commit-message instructions in this plan, not in the coverage or review reports.

Include the final coverage results in the eventual commit message: **99.4% overall (310/312 statements), 100% entrypoint coverage, race suite and vet passing; the fail-closed unknown-action fallback is retained**.

Include the review completion times above and coverage completion time **2026-12-11 11:43:48 EST**, reviewers **Codex GPT-6-family primary agent `/root` and separate general agent `/root/security_review`**, and the dedicated-agent limitation. Include the focused dependency/build self-review completion **2026-12-11 11:46:04 EST**, identifying it as a self-review. Summarize final namespace exemptions, sample-policy regression tests, passing race/vet/coverage results, module upgrades, Go 1.26.0 minimum, Go 1.26.12 container build, and unchanged Fedora system Go.

Include the govulncheck RPM version and exact scan completion times above: zero source/test findings, zero release-binary symbol/package findings, one module-only GO-2026-7038 notice assessed as outside the binary's affected package/toolchain configuration. Mention successful actual-image build/nonroot smoke test and container-compiler race tests. Reference `docs/reviews.md` for full identities, digests, scope, and limits, and `docs/coverage.md` for statement counts. Distinguish AI reviews from automated scans; do not characterize this as a human audit, independent review of the final snapshot, dedicated specialist-agent run, OS-package scan, or live validation of the new image. No image was pushed or deployed.

### Docs

- README: singleton `cluster`, duration units, default `1y`, exempt namespace globs (sample defaults: `openshift`, `openshift-*`, `kube-*`), Deny vs Mutate, a dedicated `Building` section, install, samples, a `Usage` section with `oc create token ... --duration=...` examples, limitations (not a substitute for `--service-account-max-token-expiration`; no OAuth coverage). The build section uses Makefile image targets backed by Podman and covers destination repository and tag selection (including a Quay image reference example), building directly from the repository with the `.containerignore` allowlist, pushing, architecture considerations, and new tags for subsequent builds. Registry authentication is a prerequisite; login instructions are out of scope. The Usage section uses a two-hour request and an over-limit `17520h` request against the default `1y`/`Mutate` policy, showing the full TokenRequest YAML response including the token, requested lifetime, and expiration time. Representative YAML output for both requests uses placeholder tokens, consistent timestamps and lifetimes (`7200` and `31536000` seconds), and notes that timestamps/audiences vary and the API server may issue shorter lifetimes. A rejection example explicitly patches `onExceed` to `Deny`, requests `17520h` with YAML output against the unchanged one-year maximum, and restores the default sample policy; representative denial output uses the configured webhook name and the evaluator's `requested 2y (63072000s) exceeds max 1y (31536000s)` message. Mention asynchronous informer propagation before expecting rejection. Installation links to the build section and directs custom-image users to edit the Deployment's `image` field in `config/deploy/manifests.yaml`. The README ends with a `Project documentation` section linking to the project plan (`docs/plan.md`), code/security reviews (`docs/reviews.md`), and test coverage (`docs/coverage.md`).

## Defaults locked in

- Direct runtime dependencies: Go stdlib (`expvar`, `net/http`), `k8s.io/api`, `k8s.io/apimachinery`, `k8s.io/client-go` (all `v0.31.2`), and `k8s.io/klog/v2` (`v2.130.1`); their transitive dependencies are recorded in `go.mod`/`go.sum`. Tests additionally use `gopkg.in/evanphx/json-patch.v4 v4.12.0` for RFC 6902 patch application and `sigs.k8s.io/yaml v1.4.0` for manifest fixtures.
- Binary name: `token-lifetime-webhook`; `make build` writes `bin/token-lifetime-webhook` from `cmd/webhook`, and the container runs `/token-lifetime-webhook`.
- Image: distroless static binary
- Build baseline: `go.mod` requires Go `1.26.0`; the Dockerfile builds with `docker.io/library/golang:1.26.12`, `GOTOOLCHAIN=local`, `CGO_ENABLED=0`, and `GOOS=linux`, then copies the binary into `gcr.io/distroless/static:nonroot` and runs as UID/GID `65532:65532`.
- No Helm/OLM or Kustomize in v1; plain `oc apply -f` YAML deployment
- CRD default for `maxExpiration`: `1y`
- CRD default for `onExceed`: `Mutate`; runtime evaluation and logging use Mutate when omitted/empty. The primary sample also uses Mutate.
- Omitted or nonpositive requested expiration is treated as unbounded: deny in Deny mode, patch to max in Mutate mode (after no-policy/exemption bypass).
- `exemptNamespaces` omit/empty = no exemptions (enforce everywhere); match = allow
- Sample/recommended exemptions: `openshift`, `openshift-*`, `kube-*` (not a CRD schema default)
- Glob implementation: `path.Match`
- Singleton name: `cluster`
