# Web UI: schema-driven executor parameters

Date: 2026-12-03. Status: approved (option 1 below), with the combobox refactor and the Karpenter fix in the same change.

## Intent

In the plan form, the executor type is an `<input list>` with a `datalist`. Once a value is typed the browser only suggests matches for it, so people delete the text to discover the other executors. Target parameters are a raw JSON textarea, so people have to know each executor's parameter shape from the docs.

`pkg/executorparams` already holds the parameter structs (with good doc comments) and the validators the admission webhook and the controller use. The console should take everything it knows about an executor from there, so a new field or a new executor shows up in the console without UI changes and the rules live in one place.

## Goals

- A reusable combobox: typing filters, but opening it always lists every option, each with a description. Used for the executor type (fed by the server) and the connector provider type.
- The parameters for a target render as a form built from the executor's JSON Schema, generated from the Go structs.
- The console validates parameters with the same Go validators the webhook runs, through the API, and shows errors and warnings inline.
- A raw JSON toggle that round-trips both ways without losing keys the form doesn't know.
- The Karpenter `nodeSelector` field stops being reported as unknown, and the known-field lists can't drift from the structs again.

## Non-goals

- Changing the admission webhook or controller behavior.
- Validating parameters against live cloud resources (instance IDs that exist, node groups in a cluster).
- A general JSON Schema renderer: the form supports the shapes `pkg/executorparams` uses.

## Anti-goals

- Re-implementing the cross-field rules (mutual exclusivity, "at least one of") in TypeScript. If the console disagreed with the webhook, people would see a form that says yes and an apply that says no.
- Parsing prose in comments to infer rules.

## Approaches considered

1. **Generate JSON Schema from the Go structs and serve it, with a validate endpoint (chosen).** A generator turns the structs and their doc comments into committed JSON Schema files; CI fails if they drift. `GET /api/v1/executors` serves the catalog and schemas; `POST /api/v1/executors/{type}/validate` runs `executorparams.ValidateParams`. One source of truth for shape and rules.
2. **Same schema, generated into the UI at build time.** No new endpoints, but the cross-field rules would have to be copied into TypeScript or only be caught on save.
3. **Hand-written TypeScript forms per executor.** Fastest to start, drifts from Go on every executor change.

## Design

### Karpenter fix

`init()` in `validation.go` registered Karpenter's known fields by hand without `nodeSelector`. Known fields now come from the JSON tags of each parameter struct (`jsonFieldNames`), and a test asserts every registered executor's known fields equal its struct's fields.

`noop` stays unregistered as a validator. The webhook's `ValidateParams` returns nil for unregistered types, so registering it would start rejecting or warning on noop parameters at admission, which is a behavior change outside this work. It is in the executor catalog, so the console shows it and renders its form; its validate call returns no findings.

### Executor catalog

`pkg/executorparams/catalog.go` lists every executor the runner knows: type, display name, description, the connector kinds it works with, whether it is a preview, its parameter struct, and its choice groups (below).

Connector kinds come from the executors themselves:

- `ec2`, `eks`, `rds` declare `ConnectorKind: CloudProvider` in `Requires()`.
- `karpenter`, `workloadscaler` declare `ConnectorKind: K8SCluster`.
- `gke` declares nothing but its `Validate` requires the K8S connector config, so `K8SCluster`.
- `cloudsql` declares nothing and reads no connector config (placeholder implementation); listed as working with either kind, marked preview.
- `noop` accepts either (its `Validate` needs AWS or K8S config).

Display descriptions and the preview flag mirror `cmd/runner/app/factory.go` (`defaultEnabled: false` means preview). A test in `cmd/runner/app` keeps the catalog in step with the runner's registry and with each executor's `Requires()`.

### Schema annotations

Field-level facts go in a `schema` struct tag on the parameter structs, comma-separated:

- `optional`: a field without `omitempty` that is still optional (`awaitCompletion`).
- `format=duration`: a Go duration string; the schema gets `x-hibernator-format: go-duration` and the duration pattern the validators accept.
- `enum=a|b|c`, `min=N`, `max=N`, `maxLength=N`.

Everything else is derived: a field is required when its JSON tag has no `omitempty` and it isn't tagged `optional`; `deprecated: true` when its doc comment contains `DEPRECATED`; descriptions are the doc comments.

Cross-field rules are declared in the catalog next to each executor as **choice groups**, never parsed from prose:

```go
Choices: []Choice{{
    Path:  "selector",
    Label: "Select resources by",
    Options: []ChoiceOption{
        {Label: "Tag selector", Fields: []string{"tagSelector"}},
        {Label: "Instance or cluster IDs", Fields: []string{"instanceIds", "clusterIds"}},
        ...
    },
}}
```

They land in the schema as `x-hibernator-choices` on the object at `Path`. Fields not named by any option are always shown. The validators remain the authority; choice groups only shape the form.

### Generated schema

- `make generate-executor-schemas` runs `hack/tools/gen-executor-schemas` and writes `pkg/executorparams/schemas/<type>.json` (JSON Schema draft 2020-12), embedded by `pkg/executorparams/schemas` with `go:embed`. It's part of the CI `generated` drift job.
- Property order follows struct field order; output is byte-identical across runs.
- Shared shapes go in `$defs` with local `$ref`: `labelSelector` (Kubernetes `metav1.LabelSelector`) and `tagSelector` (`awsutil.TagSelector`). They carry `x-hibernator-widget` so the UI can render a dedicated editor. Key/value maps are `type: object` with `additionalProperties: {type: string}` and `x-hibernator-widget: keyValue`.
- No new Go dependency: reflection for types, `go/parser` for comments, as the existing `gen-executor-params-docs` generator does.

### API

- `GET /api/v1/executors` returns `{items: [{type, displayName, description, connectorKinds, preview, schema}]}`.
- `POST /api/v1/executors/{type}/validate` takes the parameters object and returns `{errors: [], warnings: []}`. An unknown type is 404. It never touches the cluster.
- Both are authenticated-only: they expose no cluster data, so Casbin scoping doesn't apply. Same mode as `/api/v1/me`.
- An empty body or `null` is a target without parameters (`ValidateParams(type, nil)`, as the webhook passes for a missing `parameters`); `{}` is passed through as written.

### UI

- `Combobox` (WAI-ARIA 1.2): free typing filters; clicking, ArrowDown or the toggle button open the full list whenever the text equals a known option; options have descriptions and an optional note ("Needs a K8SCluster connector"). `TimezoneCombobox` wraps it.
- Executor type combobox fed by `GET /api/v1/executors`, falling back to the built-in list if the call fails. Types that don't work with the target's connector kind are marked, not hidden.
- The parameters editor renders the schema: text, number, boolean, string lists, key/value maps, nested objects as sections, label and tag selector editors with an operator picker, duration hints, descriptions as help text, deprecated fields behind "Show deprecated fields", choice groups as a segmented control that clears the other options' fields when switched.
- Validation is a debounced call to the validate endpoint; errors and warnings show in a summary and, where the message names a field path, next to that field. Save is blocked on errors, warnings are allowed. If the endpoint is unreachable the form says so and leaves the final word to the server.
- "Raw JSON" toggles to the textarea. Switching back parses the JSON; keys the schema doesn't know are kept and listed, never dropped.
- Editing an existing plan renders its parameters into the form; anything the form can't represent keeps the target in raw JSON mode with a note.

## Left to the builder

Exact styling within the design tokens, debounce timing, and which validator messages map to which field.
