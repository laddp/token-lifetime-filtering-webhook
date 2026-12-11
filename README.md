# Token Lifetime Filtering Webhook

Mutating admission webhook for OpenShift/Kubernetes that enforces a maximum lifetime on ServiceAccount `TokenRequest` objects (`oc create token` / `serviceaccounts/token`).

## Configuration

A singleton cluster-scoped CR drives enforcement:

```yaml
apiVersion: tokenfiltering.openshift.io/v1alpha1
kind: TokenLifetimePolicy
metadata:
  name: cluster   # singleton name — required
spec:
  maxExpiration: 1y          # human-readable (e.g. 24h, 1h30m, 7d); default 1y
  onExceed: Mutate           # Deny | Mutate (default Mutate)
  exemptNamespaces:          # globs; matching namespaces skip enforcement
    - openshift
    - openshift-*
    - kube-*
```

| Situation | Result |
|-----------|--------|
| No `TokenLifetimePolicy/cluster` | Allow unchanged |
| Namespace matches `exemptNamespaces` | Allow unchanged |
| Positive `expirationSeconds` ≤ max | Allow |
| Over limit + `onExceed: Deny` | Reject |
| Over limit + `onExceed: Mutate` | Patch `spec.expirationSeconds` to the max |
| Unset/nonpositive expiration | Treated as unbounded → enforce (deny or mutate) |

Over-limit requests are mutated by default. Set `onExceed: Deny` to reject them instead.

### Duration units

`maxExpiration` accepts `s`, `m`, `h`, `d`, `w`, `y` (case-insensitive), including composites like `1h30m` or `2d12h`. Empty defaults to `1y` (365 days). Durations exceeding the maximum signed 64-bit integer seconds are rejected, including overflow in composite durations.

## Install (OpenShift)

Run from the repository root after `oc login` as a cluster administrator:

```bash
oc apply -f config/crd
oc wait --for=condition=Established crd/tokenlifetimepolicies.tokenfiltering.openshift.io --timeout=120s
oc apply -f config/deploy/manifests.yaml
oc rollout restart deployment/token-lifetime-webhook -n token-lifetime-webhook
oc rollout status deployment/token-lifetime-webhook -n token-lifetime-webhook --timeout=180s
oc apply -f config/samples/tokenlifetimepolicy-cluster.yaml
oc apply -f config/webhook
oc wait --for=jsonpath='{.webhooks[0].clientConfig.caBundle}' mutatingwebhookconfiguration/token-lifetime-webhook --timeout=120s
```

Or run `make deploy`. Deployment restarts the pods to pull the current image, including when reusing a tag.

The default image is `quay.io/pladd/token-lifetime-webhook:latest`. For a [custom build](#building), edit the Deployment's `image` field in `config/deploy/manifests.yaml`.

## Uninstall

```bash
oc delete -f config/webhook --ignore-not-found
oc delete -f config/samples/tokenlifetimepolicy-cluster.yaml --ignore-not-found
oc delete -f config/deploy/manifests.yaml --ignore-not-found
oc delete -f config/crd --ignore-not-found
```

Or run `make undeploy`.

## Usage

The default policy caps requests at `1y` (8,760 hours) using `Mutate`; over-limit requests are shortened rather than rejected. Examples below show representative output with placeholder tokens; timestamps and audiences vary by cluster. The API server may issue a shorter lifetime.

Within the default limit:

```bash
oc create token default -n default --duration=2h -o yaml
```

```yaml
apiVersion: authentication.k8s.io/v1
kind: TokenRequest
metadata:
  creationTimestamp: "2026-12-10T17:00:00Z"
  name: default
  namespace: default
spec:
  audiences:
    - https://kubernetes.default.svc
  expirationSeconds: 7200
status:
  expirationTimestamp: "2026-12-10T19:00:00Z"
  token: <issued JWT>
```

Request two years; the default policy caps it at one year:

```bash
oc create token default -n default --duration=17520h -o yaml
```

```yaml
apiVersion: authentication.k8s.io/v1
kind: TokenRequest
metadata:
  creationTimestamp: "2026-12-10T17:00:00Z"
  name: default
  namespace: default
spec:
  audiences:
    - https://kubernetes.default.svc
  expirationSeconds: 31536000
status:
  expirationTimestamp: "2027-12-10T17:00:00Z"
  token: <issued JWT>
```

To verify rejection, temporarily switch to `Deny` while keeping the default one-year maximum:

```bash
oc patch tokenlifetimepolicy cluster --type=merge -p '{"spec":{"onExceed":"Deny"}}'
oc create token default -n default --duration=17520h -o yaml
```

Expected error:

```text
error: failed to create token: admission webhook "tokenlifetime.tokenfiltering.openshift.io" denied the request: requested 2y (63072000s) exceeds max 1y (31536000s)
```

Policy changes are observed asynchronously; if the request succeeds immediately after switching to `Deny`, retry after the webhook observes the change.

Restore the default policy:

```bash
oc apply -f config/samples/tokenlifetimepolicy-cluster.yaml
```

Apply an alternative maximum of `30d12h` in mutate mode with:

```bash
oc apply -f config/samples/tokenlifetimepolicy-mutate.yaml
```

## Logs

The webhook writes admission decisions, startup messages, and errors to its container logs. Follow logs from both replicas with:

```bash
oc logs -n token-lifetime-webhook \
  -l app.kubernetes.io/name=token-lifetime-webhook \
  -c webhook --prefix --tail=100 -f
```

Decision messages include `decision`, namespace (`ns`), ServiceAccount (`sa`), requested and maximum lifetimes in seconds (`requested` and `max`), `mode`, `exempt`, and `reason`. Bypassed requests also report the requested lifetime when decodable; malformed bypassed objects use `requested=unread` and still allow unchanged. Requests without a policy use `mode=none`.

Allow and mutate messages also include `expirationTimestamp` in UTC RFC3339 format, estimated from the current time plus the accepted lifetime (the patched maximum for mutations). The API server may issue a shorter-lived token; its TokenRequest response contains the actual expiration. Bypassed requests use their requested lifetime for this estimate. Missing, nonpositive, unreadable, or unrepresentable lifetimes (beyond RFC3339's year 9999) use `expirationTimestamp=unknown`.

Sample decision messages at `2026-12-11T17:00:00Z` (pod and klog prefixes omitted). These show an under-limit allow, a mutation, a denial with `onExceed: Deny`, an exempt namespace, no policy, and a malformed bypassed request:

```text
decision=allow ns=default sa=default requested=7200 max=31536000 mode=Mutate exempt=false reason="requested 7200s within max 31536000s" expirationTimestamp=2026-12-11T19:00:00Z
decision=mutate ns=default sa=default requested=63072000 max=31536000 mode=Mutate exempt=false reason="requested 2y (63072000s) exceeds max 1y (31536000s); mutating to max" expirationTimestamp=2027-12-11T17:00:00Z
decision=deny ns=default sa=default requested=63072000 max=31536000 mode=Deny exempt=false reason="requested 2y (63072000s) exceeds max 1y (31536000s)"
decision=allow ns=openshift-monitoring sa=prometheus requested=7200 max=0 mode=Mutate exempt=true reason="namespace \"openshift-monitoring\" is exempt" expirationTimestamp=2026-12-11T19:00:00Z
decision=allow ns=default sa=default requested=7200 max=0 mode=none exempt=false reason="no TokenLifetimePolicy/cluster configured" expirationTimestamp=2026-12-11T19:00:00Z
decision=allow ns=default sa=default requested=unread max=0 mode=none exempt=false reason="no TokenLifetimePolicy/cluster configured" expirationTimestamp=unknown
```

In the OpenShift console, select project **token-lifetime-webhook**, then **Workloads → Pods → select a pod → Logs**. Check both pods because requests can reach either replica.

## Building

Build an image from your local checkout and push it to a registry you can write to and your cluster can pull from. Run these commands from the repository root with Make and Podman installed. The build uses Go 1.26.12 inside the builder container and needs access to the Dockerfile's base images and Go modules. Authenticate to your chosen registry separately before pushing.

1. Choose the destination image repository and tag. The default repository is `quay.io/pladd/token-lifetime-webhook`; use a repository you can write to when publishing your own build:

```bash
export IMG=quay.io/pladd/token-lifetime-webhook:latest
```

2. Build from the repository directory and push:

```bash
make image-build
make image-push
```

After pushing, run `make deploy` to roll out the published image.

The Makefile runs Podman and uses the exported `IMG` value (default `quay.io/pladd/token-lifetime-webhook:latest`). You can also pass `IMG` directly, for example `make image-build IMG=quay.io/your-namespace/token-lifetime-webhook:v0.1.0`.

The repository's `.containerignore` includes only `Dockerfile`, `go.mod`, `go.sum`, `api/`, `cmd/`, and `pkg/` in the build context. Local research files, kubeconfigs, Git metadata, and build outputs stay outside the context. Update the allowlist if the Dockerfile needs additional inputs.

Build for the architecture of your cluster's nodes if it differs from your workstation.

For subsequent builds, prefer a new tag (for example, `v0.1.0`) so each release has a distinct image reference. Set `IMG` to the new reference and repeat the build and push commands.

## Development

Use Go 1.26 or newer and Make for local development. Run `make` or `make help` to list available targets and descriptions.

### Local binary

```bash
make build
```

The build produces `bin/token-lifetime-webhook`. The container runs the same binary as `/token-lifetime-webhook`.

Flags:

- `--listen` (default `:8443`)
- `--tls-cert` / `--tls-key`
- `--kubeconfig` (optional; in-cluster config by default)

Endpoints: `/mutate`, `/healthz`, `/readyz`, `/metrics` (stdlib `expvar` JSON counters).

### Local deployment

For local development, build the image and deploy it with:

```bash
make image-build
make deploy-local
```

`make deploy-local` pushes the existing local `IMG` to its registry and deploys the returned digest using temporary YAML. This ensures the pods use that image even if the tag is reused. It does not rebuild the image or edit the checked-in manifests. The cluster must have pull access to the registry. `make deploy` continues to use the image in the checked-in YAML without building or pushing.

### Local tests

```bash
make test
make test-race
make test-generated
```

`make test` runs unit, process, manifest, and Makefile workflow tests. `make test-race` adds the race detector. All four documented endpoints are tested through a running HTTPS process using a fake Kubernetes API; neither target runs live cluster tests.

`make test-generated` installs `controller-gen` if missing and checks that generating the CRD into a temporary directory preserves the checked-in API contract, including defaults, validation, and printer columns. It leaves the checked-in YAML unchanged. The same test runs during `make test` when `controller-gen` is on `PATH` or `CONTROLLER_GEN` is set; otherwise that check is skipped.

Fuzz seed cases run with the local tests. To run longer fuzz campaigns:

```bash
go test ./pkg/duration -run '^$' -fuzz '^FuzzParse$' -fuzztime=30s
go test ./pkg/webhook -run '^$' -fuzz '^FuzzAdmissionDecode$' -fuzztime=30s
```

### Integration tests

Use an **OpenShift test cluster** with `oc` and cluster-admin credentials. The suite removes any existing installation of this project, installs the test image, changes the policy, tests an outage, and removes the test installation afterward. Existing policies and webhook resources are not restored. It preserves a pre-existing workload namespace and its unrelated resources; a namespace created by the suite is removed during cleanup.

[Build and push](#building) the image under test, then run:

```bash
WEBHOOK_TEST_KUBECONFIG=/path/to/test-cluster.kubeconfig \
WEBHOOK_TEST_IMAGE=quay.io/your-namespace/token-lifetime-webhook:test \
  make test-integration
```

Relative `WEBHOOK_TEST_KUBECONFIG` paths resolve from the repository root; absolute paths are used as provided.

The test cluster must be able to pull that image. If `WEBHOOK_TEST_IMAGE` is omitted, the suite uses `quay.io/pladd/token-lifetime-webhook:latest`.

### Cleanup

```bash
make clean
make image-clean
```

`make clean` removes `bin/`. `make image-clean` removes the local image selected by `IMG`, succeeding if it is already absent. Images in use are protected; shared build caches and unrelated images are retained.

## Limitations

- Does **not** replace kube-apiserver `--service-account-max-token-expiration`.
- Does **not** cover OAuth access tokens (`OAuthAccessToken`); those resources are webhook-restricted on OpenShift.
- Only the singleton named `cluster` is honored.

## Project documentation

- [Project plan and design](docs/plan.md)
- [Code and security reviews](docs/reviews.md)
- [Test coverage](docs/coverage.md)
