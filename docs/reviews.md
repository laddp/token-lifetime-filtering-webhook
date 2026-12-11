# Code and security reviews

Completion times (EST):

- Code review results confirmed: **2026-12-11 11:09:22**.
- Security review: **2026-12-11 approximately 11:08**.
- Focused dependency/build self-review: **2026-12-11 11:46:04**.

## Current state

Both shipped policy samples and the README use separate `openshift`, `openshift-*`, and `kube-*` exemptions. Bare/hyphenated platform namespaces are exempt; names such as `openshiftcustom`, `openshiftuser`, `my-openshift`, `kubecustom`, and `default` receive lifetime enforcement.

`test/workflow/policy_samples_test.go` reads both actual sample YAML files. Forty namespace/mode cases verify the expected exemptions and Deny/Mutate behavior at each sample's configured maximum. The general glob matcher remains configurable.

The local race suite and vet pass. Source/test vulnerability scans have no findings. The actual release binary has zero symbol/package findings and one module-only standard-library notice, assessed below. Statement coverage is **99.4% (310/312 statements)**, with **100% entrypoint coverage**. The only uncovered statements are the deliberately retained unknown-action fail-closed fallback. Detailed counts and the completion time are in [coverage.md](coverage.md).

The separate security review examined a working-tree snapshot before the final namespace configuration. The current state above is supported by the primary agent's source checks and regression tests; it has not received a second independent security review. No live cluster was modified.

## Reviewers and method

| Detail | Code review | Security review |
|---|---|---|
| Reviewer | Codex AI assistant, primary agent `/root` | Codex AI assistant, separate agent `/root/security_review` |
| Assigned role | General code and regression reviewer; Bugbot skill's in-place fallback | General Codex agent assigned security threat and data-flow review |
| Model information | GPT-6 family, as identified by runtime instructions | Same inherited GPT-6 family, as identified by runtime instructions |
| Exact model revision and deployment ID | Not exposed by the environment; not inferred | Not exposed by the environment; not inferred |
| Independence | The primary agent also implemented the changes; this is a self-review | Separate execution context from the primary agent, with shared repository and inherited conversation context; not a different model family or human reviewer |
| Tools | Local Git, source inspection, Go tooling, and primary-source web verification | Local Git, source inspection, targeted Go test, and primary-source web verification |
| Review scope | Correctness, regressions, interfaces, concurrency/shutdown, tests, build/deployment workflows, documentation consistency | Enforcement boundaries, namespace exemptions, admission inputs, logging/patch output, credentials/TLS, RBAC, manifests, image build context, and integration cleanup/token handling |

Dedicated `bugbot` and `security-review` subagent types were unavailable. The code review followed `/home/pladd/.agents/skills/review-bugbot/SKILL.md` in place, as that skill directs when its dedicated agent type is unavailable. The security review used a separate general agent following the review scope and reporting conventions from `/home/pladd/.agents/skills/review-security/SKILL.md`; it was not executed by the unavailable dedicated specialist type. These were AI reviews, not a human audit or certification.

## Versions and reproducibility

The following versions were queried from the local environment when recording reproduction metadata. Tool versions identify the available tooling, not an undisclosed model deployment.

| Component | Recorded version or identifier | Provenance / qualification |
|---|---|---|
| Reviewing model family, both agents | GPT-6 | Runtime identity; exact model snapshot/revision, sampling parameters, and deployment ID are unavailable. |
| Local Codex CLI | `0.177.0-alpha.2.1` | `codex --version`; this is the installed CLI version, not proof of which backend served the reviewing agents. |
| Local OpenAI ChatGPT extension | `26.1209.21055` | Installed `openai.chatgpt` extension's `package.json`; not a model version. |
| Go toolchain | `go1.26.11-X:nodwarf5 linux/amd64` | `go version`; includes the environment's exact custom toolchain suffix. |
| Release compiler | `go1.26.12 linux/amd64` | Official `docker.io/library/golang:1.26.12` builder; `GOTOOLCHAIN=local`. |
| Updated modules | `x/net v0.64.0`, `x/oauth2 v0.27.0`, `x/sys v0.50.0`, `x/term v0.48.0`, `x/text v0.44.0` | `go.mod` / `go.sum`; module Go requirement `1.26.0`. |
| Podman | `5.8.11` | Rootless local image build/test. |
| Git | `2.56.1` | `git --version`. |
| GNU Make | `4.4.1`, built for `x86_64-redhat-linux-gnu` | `make --version`. |
| CRD generator | `v0.16.5` | `/tmp/token-lifetime-test-tools/controller-gen --version`. |
| Kubernetes API, apimachinery, client-go modules | `v0.31.2` each | `go list -m`; full dependency versions and checksums are in `go.mod` / `go.sum`. |
| klog module | `v2.130.1` | `go list -m k8s.io/klog/v2`. |
| JSON Patch test dependency | `v4.12.0` | `go list -m gopkg.in/evanphx/json-patch.v4`. |
| Systemwide govulncheck | RPM `govulncheck-1.1.4-1.20260218gita9cf566.fc44.x86_64` | `/usr/bin/govulncheck`; embedded build commit `a9cf566971d512048614ae269b160fe47a1fceb3`. Its version banner reports `v0.0.0`; use the RPM/build identity and SHA-256 below. |
| Dedicated Bugbot / Security Review agent versions | Not applicable | Those specialist agent types were unavailable; the actual reviewer setup is described above. |

The local review skills declare no semantic version. Their exact instruction files are identified by SHA-256 instead:

| Skill | Instruction file at review time | SHA-256 |
|---|---|---|
| Code review | `/home/pladd/.agents/skills/review-bugbot/SKILL.md` | `11c792211e4d76116804ea5d9e870840c35ef323131eb91ebe0c08464df28e76` |
| Security review | `/home/pladd/.agents/skills/review-security/SKILL.md` | `1cb1e2901206f88b434d858e70161d6ad8723087ec325bcb14016779ec2a2e56` |

For reproduction, check out the eventual commit containing this report, match the tool versions and review-skill hashes above, and run the commands in this report and [coverage.md](coverage.md). A matching skill hash identifies the instructions but does not supply a missing copy of that external skill. Rerun reviews with the recorded roles and branch-diff scope against the base below, including the listed repository working agreements. Exact AI-output reproduction cannot be guaranteed: the model snapshot, complete hosted runtime configuration, and sampling settings were not exposed. The focused dependency/build review uses the same primary reviewer and in-place method. It checks the Dockerfile, module/checksum changes, build allowlist, generated-CRD compatibility, deployment ordering, and recorded validation; Bugbot found no bugs. It is a self-review, not a new independent security review.

## Reviewed snapshot

- Repository: `/home/pladd/git/token-lifetime-filtering-webhook`.
- Branch: `main`.
- Local default reference: `origin/HEAD` resolves to `origin/main`.
- HEAD and merge base with the locally available default reference: `ce742161e9ea64ad1baa01b1e220b17582978bc2`.
- Diff mode: branch changes against that merge base, including staged/unstaged changes and relevant untracked project files. No remote refs were fetched.
- Reviewed areas: `api/v1alpha1`, `cmd/webhook`, `pkg/duration`, `pkg/policy`, `pkg/webhook`, workload/webhook/CRD/sample manifests, Makefile, Dockerfile/build context, module changes, README, project plan, coverage report, and new unit/process/workflow/integration/generation/fuzz test sources.
- Ignored `stuff/` credentials and local research artifacts were excluded. This report and its plan bookkeeping were written after the review snapshot; the current namespace configuration is covered by the final-state checks above. The focused review covers the current dependency/build changes in the same working tree.

## Automated Go vulnerability scan

Executed by the primary agent using the user's systemwide `/usr/bin/govulncheck`.

| Scan | Completion time (EST) | Symbol findings | Package-only findings | Module-only findings | Exit code |
|---|---|---:|---:|---:|---:|
| Source, `./...` | 2026-12-11 11:43:26 | 0 | 0 | 0 | 0 |
| Source including tests and integration build tag | 2026-12-11 11:43:31 | 0 | 0 | 0 | 0 |
| Binary extracted from release image | 2026-12-11 11:45:35 | 0 | 0 | 1 | 0 |

The source scan analyzed 29 modules plus Fedora Go 1.26.11's standard library; the test/tag scan analyzed 44 modules plus that standard library. The binary scan analyzed 29 modules plus Go 1.26.12's standard library. These scopes overlap and counts are not additive.

The binary's module-only notice is [GO-2026-7038](https://pkg.go.dev/vuln/GO-2026-7038), excessive JSON decoding resource consumption. The advisory covers `encoding/json` starting in Go 1.27 and `encoding/json/v2` starting in Go 1.25, with a fix in Go 1.27.5. This binary uses Go 1.26.12 without the JSON v2 experiment; its legacy `encoding/json` is outside the advisory's affected range and it contains no affected JSON v2 package/symbol. Govulncheck reports zero affected vulnerabilities and exits 0. This module-level notice does not justify changing the system Go installation.

The module versions are `golang.org/x/net v0.64.0`, `x/oauth2 v0.27.0`, `x/sys v0.50.0`, `x/term v0.48.0`, and `x/text v0.44.0`. Kubernetes modules remain `v0.31.2`; `go mod tidy` also classifies test-imported `sigs.k8s.io/yaml v1.4.0` as direct. Fedora Go remains `golang-1.26.11-2.fc44.x86_64`; no system compiler or scanner was replaced. Dependency sources come from the upstream Go module cache, with no Fedora replacement directives.

Reproduction commands, from the repository root:

```bash
GOTOOLCHAIN=local /usr/bin/govulncheck -show verbose,version ./...
GOTOOLCHAIN=local /usr/bin/govulncheck -show verbose,version -test -tags=integration ./...
podman build -t localhost/token-lifetime-webhook:validation .
container=$(podman create localhost/token-lifetime-webhook:validation)
podman cp "$container":/token-lifetime-webhook /tmp/token-lifetime-release-webhook
podman rm "$container"
/usr/bin/govulncheck -show verbose,version -mode=binary /tmp/token-lifetime-release-webhook
```

Scanner identity: RPM `govulncheck-1.1.4-1.20260218gita9cf566.fc44.x86_64`, built with `go1.26.0-X:nodwarf5`; embedded commit `a9cf566971d512048614ae269b160fe47a1fceb3`; SHA-256 `10f74879d190478656bfec3d2e0ee0b5508356d16017c09a556ddd4ef5c5d486`. Its banner reports `v0.0.0`, so use this package/build identity.

All scans used the live Go vulnerability database at `https://vuln.go.dev`, reporting database update `2026-12-10 21:46:02 UTC`. The database was not archived; results can change. See the [official govulncheck documentation](https://pkg.go.dev/golang.org/x/vuln/cmd/govulncheck) for source/binary analysis limits. Binary scanning identifies symbols rather than reconstructing source call stacks; these results are not an OS-package image scan.

## Release image validation

Local image: `localhost/token-lifetime-webhook:validation`, Linux/amd64, UID/GID `65532:65532`.

| Artifact | Recorded identity |
|---|---|
| Release image ID | `692a41bc4f8757c8f10df5f0deebb801ec494f940636b9a47ccc9f823ab3cd03` |
| Release image manifest digest | `sha256:dce09d5766f509ae4c718e702540d6e7448e632eea01b5bb045e4d2a69277e7a` |
| Go builder base digest | `sha256:18ca4da30c300da23df0aa5a8e4c2bd2d1bffdebdd157069347b9460a121273a` |
| Distroless runtime base digest | `sha256:89e00a7e78df216bcbf495e7f43135f03ddbd3e98024a4104731872d6c8cf3c6` |
| Extracted binary SHA-256 | `929cf0298aa8a350fbc3a748915e7349f193a9951f45ec39665780b5985c8281` |

`go version -m` confirms Go 1.26.12, `CGO_ENABLED=0`, `GOOS=linux`, `GOARCH=amd64`, and the updated dependency versions. Git metadata is excluded by the build-context allowlist, so the binary has no embedded Git revision. These recorded digests identify the tested artifacts; the Dockerfile uses tags and future builds can resolve to different base digests.

| Check | Completion time (EST) | Result |
|---|---|---|
| Builder-stage build | 2026-12-11 11:45:10 | PASS |
| Nonroot release image `--help`, read-only filesystem, all capabilities dropped, no-new-privileges | 2026-12-11 11:45:11 | PASS |
| CRD regeneration contract, controller-gen v0.16.5 | 2026-12-11 11:45:25 | PASS |
| Application race tests with container Go 1.26.12 | 2026-12-11 11:45:52 | PASS |
| Local vet including integration build tag | 2026-12-11 11:43:42 | PASS |
| Local full race/coverage suite with Fedora Go | 2026-12-11 11:43:48 | PASS; 99.4% |

```bash
podman build --target builder -t localhost/token-lifetime-webhook:builder-validation .
podman run --rm localhost/token-lifetime-webhook:builder-validation go test -race -count=1 ./...
podman run --rm --read-only --cap-drop=ALL --security-opt=no-new-privileges \
  localhost/token-lifetime-webhook:validation --help
make test-generated CONTROLLER_GEN=/path/to/controller-gen
```

The builder context includes application sources/tests under `api`, `cmd`, and `pkg`; container tests cover those packages, including TLS, readiness, and shutdown process tests. The full Fedora-host suite additionally covers `test/workflow` and local integration helpers. Workflow tests verify deployment ordering, manifest wiring, and fail-closed configuration. The image smoke test exercises executable startup/flag parsing, not an in-cluster TLS session.

## Checks and limitations

The security agent ran `go test ./pkg/policy -run '^TestIsExempt$' -count=1 -v` and `git diff --check`; both passed. The primary reviewer inspected the changed source and test paths, checked platform naming rules against upstream source, and ran `go vet -tags=integration ./...` and `git diff --check`; both passed.

For the current state, the full local race/coverage suite, integration-tag vet, CRD regeneration contract, container-compiler application race tests, nonroot image smoke test, and scans above passed. Coverage is **99.4% (310/312 statements), with 100% entrypoint coverage**.

No image was pushed or deployed. No live-cluster security test, runtime OS-package vulnerability scan, or penetration test was performed. The separate security review predates the current dependency/build updates; the focused self-review and automated checks cover these updates. These checks do not establish that dependencies, infrastructure, or every execution path are vulnerability-free. Prior live lifecycle results in the project plan remain historical.
