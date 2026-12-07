# Plugins

Status: **Milestone 2 implemented** (your own plugins load in dev mode
only), plus [bundled plugins](#bundled-plugins) that load by default:
External Secrets, Dynamic Resource Allocation, Kyverno and cert-manager.
The format, `k8sman.dev/v1`, is **frozen**: see
[Compatibility](#compatibility). Sections 1–12 are the design;
[§13 As built](#13-as-built) says where the build differs from it,
[Writing a plugin](#writing-a-plugin) is how to use it, and
[the v1 freeze](#the-v1-freeze) lists what was settled before the freeze and
what comes after it.

Deep integrations (Argo CD, Helm, Gateway API, …) are compile-time modules
(see [DEVELOPMENT.md](DEVELOPMENT.md#adding-an-integration)). Plugins cover
the long tail of CRDs (cert-manager, Karpenter, Crossplane, …): a folder
with a `plugin.yaml`, in YAML and [CEL](https://cel.dev), loaded at runtime.

## Compatibility

`k8sman.dev/v1` is stable. A plugin that loads in one release of k8sman
loads, and means the same, in every later release. The format is what a
plugin can depend on: the fields and values of `plugin.yaml`
([§3](#3-pluginyaml-reference),
[`schema/plugin.v1.json`](../schema/plugin.v1.json)), the panel vocabulary
and core section ids ([§4](#4-panel-vocabulary-v1)), the CEL variables and
functions ([§5](#5-cel-environment-v1)), the shell action variables and the
fixtures format. How the app draws a block (layout, colours) is not part of
it.

**Additive changes** may come in any release:

- new optional fields;
- new enum values: column and value types, block types, icons, alert
  sections, severities, host tabs for `into`, and so on;
- new CEL functions, variables and libraries;
- new core section ids;
- new `plugin validate` warnings.

The app rejects fields and values it doesn't know, so a plugin that uses an
addition sets `minAppVersion` to the release that brought it; older apps
then say "needs k8sman ≥ x" instead of failing to parse.

**Breaking changes** never happen in v1: removing or renaming a field, an
enum value, a block type, a CEL function or variable, or a core section id;
making an optional field required; narrowing a field's type or values;
turning a warning into a load error; changing what a valid manifest means
(a default, a function's result). `TestSchemaV1Frozen` compares the schema
with [`schema/plugin.v1.frozen.json`](../schema/plugin.v1.frozen.json), the
schema at the freeze, and fails on such a change; the snapshot is refreshed
only to record additive ones. The CEL environment and the vocabulary's
meaning are kept by review.

**Deprecations.** A deprecated field or value keeps loading and working for
all of v1. `plugin validate` warns where it is written and says what to use
instead, and the schema marks deprecated fields for editors. Deprecated in
v1:

- `nav.after`: ignored (plugin sections follow the core ones, and users
  reorder them in Settings ▸ Sidebar);
- `row` in table columns: use `item`;
- the severities `critical`, `warn` and `success` in severity expressions:
  use `error`, `warning` and `ok` (alerts and status counts take `error`
  too, as a synonym of `critical`, which stays valid).

**v2.** A change that can't be made additively goes into a new format,
`apiVersion: k8sman.dev/v2`, with its own schema. The app would load v1 and
v2 plugins side by side, each by its `apiVersion`, so v1 plugins keep
working unchanged. Nothing is planned for v2 yet.

## Writing a plugin

Your own plugins load only in **developer mode**, from folders on your
computer, and reload as you save. (Plugins bundled with the app load
without it: see [Bundled plugins](#bundled-plugins).)

1. Start one: `k8sman-server plugin new my-plugin` writes `my-plugin/` with
   a `plugin.yaml` (a column, a panel section with a related object, a patch
   action and an alert), a README, and one fixture with its snapshot. Or
   copy [`examples/plugins/cert-manager`](../examples/plugins/cert-manager),
   a short commented example (columns, a panel section, an alert, a shell
   action, nav and an icon). The full cert-manager plugin, which uses most
   of the format, is in the plugin directory:
   [`k8sman-plugins/plugins/cert-manager`](https://github.com/matty234/k8sman-plugins/tree/main/plugins/cert-manager).
   The example keeps the id `cert-manager`: turn off or uninstall the
   cert-manager plugin from the Marketplace before loading it (two plugins
   can't share an id).
2. Turn developer mode on: **Settings ▸ Integrations ▸ Installed ▸
   Developer ▸ Developer mode** (or the palette's **Integrations…**). Or start the backend with
   `--plugin-dev <folder>` (repeatable), e.g.
   `make backend BACKEND_ARGS="--plugin-dev examples/plugins/cert-manager"`
   with `make app-dev`, or for the packaged macOS app
   `defaults write dev.k8sman.app BackendArgs -array --plugin-dev /path/to/plugin`.
3. **Load plugin folder…** and pick a folder with a `plugin.yaml` (or a
   folder of such folders).
4. Open a table of one of its kinds: the plugin's columns are there (hover a
   header for its description). Open an object: its sections are on the
   Overview tab, and its actions are in the inspector header, the row menu
   and the command palette. Its alerts show on the Overview and in the
   dock's Issues tab.
5. Edit `plugin.yaml` and save. Tables and open panels update within a
   moment. A mistake shows inline in Settings ▸ Integrations ▸ Installed as
   `plugin.yaml:42:21: undeclared reference to 'objet'` with the line and a
   caret, and the previous version keeps running until the file loads again.
   A failing expression shows its error (with its line) in its cell, field or
   block; the rest still renders. Editors that use the YAML language server
   (VS Code and others) complete and document fields from the JSON Schema
   named on the file's first line.
6. Add fixtures, and check the plugin without the app, e.g. in CI:
   `k8sman-server plugin validate ./my-plugin` and
   `k8sman-server plugin test ./my-plugin` (both exit 1 on problems).

The Plugins settings also list, per plugin, its kinds (active where the
cluster serves them) with what each adds, its permissions, consent (Allow…
/ Revoke), and load, compile and evaluation timings (p50/p95/max per
contribution type).

Shell actions run on your computer in a dock tab (or, with `background:
true`, without one: the app reports the exit status and the last lines of
output). The first action of a plugin asks you to allow its permissions;
every run shows the full command or the change and asks first. Plugin
actions are hidden on read-only contexts. Differences from the design below
(notably `ns` instead of `namespace`, a CEL reserved word) are in [§13](#13-as-built).

### Related objects and metrics

A kind's `related` names the objects its panels and actions read, served
from the app's shared watch cache. Their kinds must be in
`permissions.read`:

```yaml
permissions:
  read: [cert-manager.io/Certificate, cert-manager.io/CertificateRequest, /Secret, /Pod]
kinds:
  cert-manager.io/Certificate:
    related:
      secret:                        # related.secret: the object, absent until found
        kind: /Secret
        name: object.spec.secretName # in the object's namespace (or set `namespace:`)
      requests:                      # related.requests: a list, possibly empty
        kind: cert-manager.io/CertificateRequest
        owner: true                  # their ownerReferences include this object (≤ 200)
      pods:
        kind: /Pod
        selector: '{"app": object.metadata.name}'   # matchLabels, or a LabelSelector
        when: has(object.spec.app)                  # otherwise skip the lookup
```

Read them as `related.secret` (test with `has(related.secret)` or use
`related.?secret`) and `related.requests` (a list, e.g. a `table` block's
`rows`).

A list relation can also keep only the objects a `filter` accepts. The host
evaluates it for each candidate (as `item`) before the list is capped, so
nothing is missed past the cap. Alone, without `name`, `owner` or
`selector`, the candidates are every object of the kind in the namespace
(every namespace for a cluster-scoped object, or with `namespace: '""'`).
`limit` raises the cap (default 200, at most 2,000):

```yaml
      users:                         # the ExternalSecrets that use this store
        kind: external-secrets.io/ExternalSecret
        filter: item.spec.?secretStoreRef.?name.orValue("") == object.metadata.name
      slices:                        # a Node's ResourceSlices (cluster-wide)
        kind: resource.k8s.io/ResourceSlice
        filter: item.spec.?nodeName.orValue("") == object.metadata.name
        limit: 500
```

Prefer `name`, `owner` or `selector` where they fit: they are answered in
Go (a field or label selector, a uid match), a filter costs about 1.3 µs of
CEL per candidate. Only the relations that a panel's (or an action's) expressions
mention are looked up. Secrets show their keys with `""` values: plugins
never see Secret values. While a panel that reads related objects is open,
it renders again every 5 seconds from the warm cache, so a Secret that
appears shows up. A kind the cluster doesn't serve, or a list you aren't
allowed to read, leaves the relation empty and says so above the plugin's
sections; the rest renders.

Columns and alerts see the object only: `related` there (also through a
variable) is a load error at the expression, so tables and overview polls
stay cheap.

`metrics` are instant PromQL queries through the Prometheus integration,
for panels only. They need `permissions.prometheus: true`:

```yaml
    metrics:
      expiry:
        query: '"certmanager_certificate_expiration_timestamp_seconds{namespace=" + promQuote(ns) + ", name=" + promQuote(object.metadata.name) + "}"'
```

`metrics.expiry` is a list of `{labels, value}`, cached for 15 seconds per
query, and empty (with a note) without Prometheus. Lookup expressions
(`name`, `selector`, `namespace`, `when`, `query`) can't read `now`,
`related` or `metrics`. Map keys come out in no particular order: sort a
list made from them (`related.secret.?data.orValue({}).map(k, k).sort()`).

### Subresource data

*Since 0.2.22: set `minAppVersion: 0.2.22` (older apps reject the fields).*
A kind's `subresources` are GETs of one of the object's subresources, read
in panels as `subresources.<name>`: the JSON the API server answers. They
are what KubeVirt serves about a running guest through its guest agent
(`guestosinfo`, `filesystemlist`, `userlist`). Each needs
`kind key/subresource` in `permissions.readSubresources`, a list of its own
(reading a subresource never lets an action call it, nor the other way
round):

```yaml
minAppVersion: 0.2.22
permissions:
  read: [kubevirt.io/VirtualMachineInstance]
  readSubresources: [kubevirt.io/VirtualMachineInstance/filesystemlist]
kinds:
  kubevirt.io/VirtualMachineInstance:
    subresources:
      filesystems:                   # subresources.filesystems
        name: filesystemlist         # GET /apis/subresources.kubevirt.io/v1/namespaces/{ns}/virtualmachineinstances/{name}/filesystemlist
        group: subresources.kubevirt.io
        version: v1
        when: object.status.?phase.orValue("") == "Running"
    panel:
      sections:
        - title: Guest filesystems
          when: has(subresources.filesystems)
          blocks:
            - type: table
              rows: subresources.filesystems.?items.orValue([])
              columns:
                - {name: Mount, value: item.mountPoint, mono: true}
                - {name: Type, value: item.fileSystemType}
                - {name: Used, value: 'string(item.usedBytes / 1073741824) + " GiB"'}
                - {name: Free, value: 'string((item.totalBytes - item.usedBytes) / 1073741824) + " GiB"'}
                - {name: Use, value: 'item.totalBytes > 0 ? string(item.usedBytes * 100 / item.totalBytes) + "%" : ""'}
```

`group` and `version` default to the object's; the path is built as for
[subresource actions](#subresource-and-create-actions). The call is made
with your credentials, on read-only contexts too (it only reads), only
when a panel expression mentions `subresources.<name>` and its `when`
holds (`when` can't read `now`, `related`, `metrics` or `subresources`).
Whole numbers in the answer are ints, as in objects.

A subresource call can be slow or fail (a VM without a guest agent, a
forbidden call): calls get a few seconds together, and one that fails or
times out leaves `subresources.<name>` **absent**, with a one-line note
above the plugin's sections; the rest of the panel renders. Guard what
reads it with `has(subresources.x)` (a section's or block's `when`) or
`subresources.?x`. Answers and failures are reused for 10 seconds, and an
open panel that reads subresources renders again every 15 seconds.
`subresources` is for panels only: in columns, alerts, status counts and
actions (also through a variable) it is a load error. Like subresource
actions, it never reaches `exec`, `attach`, `portforward`, `proxy`, `log`
and the other denied subresources, nor any subresource of Secrets and
ServiceAccounts, and it belongs to a kind, not to `"*"`.

### History charts

*Since 0.2.26: set `minAppVersion: 0.2.26` (older apps reject the block).*
A `chart` block draws Prometheus history with the app's own history chart:
the range picker of the core charts (10m, 15m, 1h, 6h, 1d, 1w; the
Prometheus settings choose the first), hover values, and the object's
events as ticks. It needs `permissions.prometheus: true`. Each series is a
PromQL query of its own (a CEL string, like a metric's) or one of the
kind's `metrics`, run as a range query:

```yaml
minAppVersion: 0.2.26
permissions:
  read: [kubevirt.io/VirtualMachineInstance]
  prometheus: true
kinds:
  kubevirt.io/VirtualMachineInstance:
    variables:
      sel: '"{namespace=" + promQuote(ns) + ", name=" + promQuote(object.metadata.name) + "}"'
    metrics:
      memory: {query: '"sum(kubevirt_vmi_memory_used_bytes" + variables.sel + ")"'}
      memoryTotal: {query: '"sum(kubevirt_vmi_memory_domain_bytes" + variables.sel + ")"'}
    panel:
      sections:
        - title: Usage history
          blocks:
            - type: chart
              label: CPU
              format: cores
              max: double(object.status.currentCPUTopology.cores)   # a faint ceiling line
              events: true                                           # the VMI's events on the time axis
              series:
                - label: used
                  query: '"sum(rate(kubevirt_vmi_cpu_usage_seconds_total" + variables.sel + "[" + rateWindow + "]))"'
            - type: chart
              label: Memory
              format: bytes
              series:
                - {label: used, metric: memory}                      # metrics.memory's query, over time
                - {label: domain total, metric: memoryTotal, style: dashed}
            - type: chart
              label: Received
              format: bytesPerSecond
              series:
                - labelFrom: interface                               # one series per interface
                  query: '"sum by (interface) (rate(kubevirt_vmi_network_receive_bytes_total" + variables.sel + "[" + rateWindow + "]))"'
```

The panel renders the block's `label`, `format` and `max`; the series are
fetched only when the chart is on screen (its section open), for the
window the picker shows. The charts of a section share one picker. The
host picks the step (about 240 points: 15s for 1h) and evaluates each
query with **`rateWindow`**, the rate window the core charts use for that
step (at least four steps and `2m`: `2m` for 1h, `6m` for 6h, `24m` for
1d), so `rate(x[" + rateWindow + "])` stays smooth at every range; a
`[5m]` written in a query (as in a reused metric) stays as it is. Chart
queries see `object`, `ns`, `context`, `variables` and `rateWindow`, not
`now`, `related` or `metrics`. Answers are cached for 15 seconds per
query and window. A chart draws at most 10 series (the rest are left out,
with a note); without Prometheus the first chart of the section says so
quietly, and the rest of the panel renders.

`format` is `number` (default), `percent` (a 0–1 ratio), `bytes`,
`bytesPerSecond` or `cores`. A series' `style` is `data` (default), or
`line` or `dashed` for a reference line (a limit, a request) drawn faint
and left out of the "now" readout. Naming: `label`; with `labelFrom`, each
series of the result is named by that label's value (after `label` when
both are set); without either, the chart's label. A `metric` series uses
the metric's `instance`; a `query` series may set its own.

### Patch actions

A patch action changes the object it is offered for, through the app's own
action path: never on read-only contexts, only for kinds in
`permissions.patch` (never Secrets), and only after a dry run whose change
you confirm:

```yaml
permissions:
  patch: [cert-manager.io/Certificate]
…
    actions:
      - id: renew-before
        label: Set renewal time…
        icon: schedule
        dangerous: false
        inputs:
          - name: renewBefore
            label: Renew before
            default: object.spec.?renewBefore.orValue("360h")
            validate: input.renewBefore.matches("^([0-9]+h)?([0-9]+m)?([0-9]+s)?$") && input.renewBefore != ""
            validateMessage: Enter a duration such as 360h or 720h30m.
        patch:
          type: merge                # or json: a list of {op, path, value}
          body: '{"spec": {"renewBefore": input.renewBefore}}'
```

Inputs are `string`, `int`, `bool` or `enum` (with `options`). The app
shows a form with the defaults. The backend checks each value (its type,
the options, then `validate`, whose `validateMessage` shows in the form),
builds the body from the object as it is now, and runs a dry run. The
confirmation shows the patch, the object's diff and the context.

An action's `shortcut` (one letter or digit, optionally `shift+`) runs it
on the table's selected row once the inspector has loaded that row's
actions. The table's own keys win; the loader warns about a clash or a
shortcut it can't bind.

### Subresource and create actions

*Since 0.2.20: set `minAppVersion: 0.2.20` (older apps reject the fields).*
Two more kinds of action take the same path as patch actions (read-only
refusal, consent, inputs checked by the backend, a confirmation):

- **subresource** calls a subresource of the object with your
  credentials: `PUT` (default) or `POST`
  `/apis/{group}/{version}/namespaces/{ns}/{resource}/{name}/{subresource}`
  (`/api/v1/…` for the core group, no `namespaces/{ns}` for cluster-scoped
  kinds). `group` and `version` default to the object's; set them for an
  aggregated API such as KubeVirt's `subresources.kubevirt.io`. `body` is
  an optional CEL map (default `{}`). Subresource writes have no dry run,
  so the confirmation shows the request (method, path, body) and nothing
  is sent until you confirm.
- **create** creates an object that refers to this one. `kind` is its kind
  key; `body` (CEL) is the object: `apiVersion` and `kind` matching
  `kind`, and `metadata.name` or `metadata.generateName`. A namespaced
  object goes in the object's namespace (a body can't name another one);
  a cluster-scoped one has none. The dry run is a server-side create; the
  confirmation shows the object it would create, and the result names it.

```yaml
minAppVersion: 0.2.20
permissions:
  read: [kubevirt.io/VirtualMachine]
  subresources: [kubevirt.io/VirtualMachine/restart]   # kind key + "/" + subresource
  create: [kubevirt.io/VirtualMachineInstanceMigration]
kinds:
  kubevirt.io/VirtualMachine:
    actions:
      - id: restart
        label: Restart
        subresource:
          name: restart
          group: subresources.kubevirt.io
          body: '{"gracePeriodSeconds": 0}'
      - id: migrate
        label: Migrate
        dangerous: false
        create:
          kind: kubevirt.io/VirtualMachineInstanceMigration
          body: >-
            {"apiVersion": "kubevirt.io/v1", "kind": "VirtualMachineInstanceMigration",
             "metadata": {"generateName": object.metadata.name + "-migration-"},
             "spec": {"vmiName": object.metadata.name}}
```

Some subresources and kinds are never a plugin's, whatever it declares:
the subresources `exec`, `attach`, `portforward`, `proxy`, `log`,
`eviction`, `status`, `scale`, `binding`, `token`, `approval` and
`ephemeralcontainers`, and any subresource of Secrets and ServiceAccounts;
creating Secrets, ServiceAccounts, RBAC kinds (`rbac.authorization.k8s.io`)
and admission kinds (`admissionregistration.k8s.io`).

### Alerts

```yaml
    alerts:
      - id: expiring
        label: Certificates expiring within 14 days   # the Overview's row
        severity: warning                              # error (or critical), warning or info
        section: custom                                # or pods, workloads, jobs, nodes, storage, network
        when: >-
          variables.notAfter.hasValue() && timestamp(variables.notAfter.value()) >= now &&
          until(variables.notAfter.value()) < duration("336h")
        message: '"Expires in " + humanDuration(until(variables.notAfter.value()))'
        since: variables.notAfter.value()             # optional
```

Each alert runs for every object of its kind on each overview poll (over
the lists the overview reads from the watch cache, in its namespace scope)
and raises an issue in category `plugin.<plugin>.<alert>`. Alerts in the
`custom` section show under **Plugins** on the Overview; all of them show
in the dock's Issues tab.

### Status lines

A kind's `status` adds to the plugin's one-line summary, shown on a bundled
plugin's row in Settings ▸ Integrations as modules show theirs:

```yaml
    status:
      label: Certificates               # "Certificates: 12"
      counts:
        - label: not ready              # " · not ready: 2"
          severity: warning             # colours the line while the count isn't zero
          when: condition(object, "Ready").hasValue() && !conditionTrue(object, "Ready")
```

Objects are counted across the cluster, from the watch cache, with the
alerts' budgets; counts see the object only, like alerts. A shared
predicate is best a variable that both an alert and a count read.

### Panels that replace the generic one

For a kind without a compiled-in panel (most custom resources), the
generic panel's sections (Health, Conditions, Spec, Status, …) follow the
plugin's. `panel.generic` changes that: `collapse` keeps them, collapsed;
`replace` leaves them out, so the plugin's sections are the panel (the
inspector's Owns and Metadata sections, and the YAML and Events tabs,
stay). Use `replace` when the sections cover the object, conditions
included.

```yaml
    panel:
      generic: replace       # keep (default), collapse or replace
      sections: […]
```

The CRD's printer columns can be dropped the same way: `hideColumns:
["*"]` drops every default column but Name, Namespace and Age, so the
plugin's columns are the table's. Names match in any case (printer columns
are often `READY`, `AGE`), for `hideColumns` and for a plugin column that
replaces a default one.

### Section summaries and detail columns

A section's `summary` is a short text at the right of its header (a count,
a state). A table column with `detail: true` is drawn on a line of its own
under the row's other cells, across the table: a message, a description,
or (with `type: code`) part of the object as YAML:

```yaml
        - title: Requests
          summary: string(size(variables.requests))
          blocks:
            - type: table
              rows: variables.requests
              columns:
                - {name: Request, value: item.name, mono: true}
                - {name: Class, value: item.deviceClassName}
                - name: Selectors
                  detail: true
                  mono: true
                  value: item.?selectors.orValue([]).map(s, s.cel.expression).join("\n")
                - name: Definition
                  type: code         # a value that isn't a string is shown as YAML
                  detail: true
                  value: '{?"match": item.?match, ?"validate": item.?validate}'
```

### Header badges, severities and placement

A section's `badge` is a coloured state in its header, beside the summary
(`text` and `severity`, as a badges block's items). `severity` on a field
or a table column colours the value (a `status` value's badge, or the text
of others); it is CEL returning one of `error`, `warning`, `ok`, `info`,
`neutral`, so the plugin decides, not the app's word list:

```yaml
        - title: Sync status
          badge:
            text: variables.reason
            severity: 'variables.ready.?status.orValue("") == "True" ? "ok" : "error"'
          blocks:
            - type: table
              rows: object.status.results
              columns:
                - name: Result
                  type: status
                  value: item.result
                  severity: 'item.result == "fail" ? "error" : item.result == "pass" ? "ok" : "neutral"'
```

On a kind with a compiled-in panel (a Pod, a Node, a Deployment, …) plugin
sections come after the panel's own. `placement: top` puts one first, and
`after: <id>` after the core section with that id (§4 lists them per kind):

```yaml
  /Pod:
    panel:
      sections:
        - title: Resource claims
          after: configuration       # or placement: top | bottom (default)
```

### Tabs, and plugins for any kind

`panel.tabs` adds inspector tabs, each with its own sections, after the
kind's own tabs. A tab shows for an object while its `when` holds, which
may read related objects: it appears once the object's panel has been
rendered. `into` names a tab of the app's that the sections go into on
kinds that have it, instead of a tab of their own: `security`, the Security
tab of Pods and workloads. `security` is the only host tab in v1 (any other
value is a load error and the schema's `enum` lists it); more may be added
later, which is additive and never changes an existing plugin. A tab's `id`
(default: a slug of its title) is what the app remembers the open tab by, so
a title can change without losing it.

The `"*"` kind key is any kind. A plugin with a `"*"` entry must declare
`permissions: {read: ["*"]}`, or it fails to load (the error points at the
`"*"` entry): the entry reads every object you inspect, and the consent
screen says "Reads every object you inspect". It may hold `variables`, `related`,
`metrics`, `panel` sections and tabs, and `actions`, but not columns,
alerts or a status line (those run over whole tables and every object of a
kind, so they stay per kind). Together they let a policy engine show its
results on whatever object they are about, as the bundled Kyverno plugin
does:

```yaml
  "*":
    related:
      reports:                       # the reports the object owns (by uid)
        kind: wgpolicyk8s.io/PolicyReport
        owner: true
        when: ns != ""
    panel:
      tabs:
        - title: Policy results
          icon: policy
          into: security             # a section of the Security tab on Pods and workloads
          when: size(related.reports) > 0
          sections:
            - title: Policy results
              summary: string(size(related.reports.map(r, r.results).flatten()))
              blocks: […]
```

A `"*"` entry can say where it doesn't apply: `exceptKinds: [/Event,
events.k8s.io/Event]` (kind keys) and `scope: namespaced | cluster | any`
(default `any`). The app skips the plugin-panel fetch for kinds no entry
applies to (`GET /api/plugins` lists both per kind entry), and the entry's
actions don't apply there either, so authors needn't write `when` for it.

An inspected object whose kind a `"*"` entry applies to asks for its plugin
panel (`GET /api/plugins/panel`), so keep a `"*"` entry's lookups cheap: an `owner` or
`name` relation from the watch cache, skipped with `when` for kinds that
have none. A panel that shows nothing (no section, no tab) is fetched again
every 30 seconds rather than every 5. What a `"*"` relation can't read (a
kind the cluster doesn't serve) is noted only where the plugin shows
something. Objects seen through `"*"` are prepared as for their own kind:
a Secret's values are blanked there too.

Each plugin's `"*"` entry has a **budget per inspection**: at most 4 related
lookups (`starMaxLookups`) within 300 ms (`starDeadline`). Lookups past it
are skipped, the panel notes `related.<name>: skipped: over budget`, and
the inspection is counted under `budget` in the plugin's stats
(Settings ▸ Integrations ▸ Installed ▸ Developer ▸ Timings). Entries for a kind of their own have
no such budget.

### Templates

A kind's `templates` are starting points for **New Resource** (the
full-window editor's create mode). They are listed in its Templates pane
under the plugin's name and icon, beside the app's own: first when the
editor was opened for that kind (from its table), after the built-in ones
otherwise. Picking one puts its YAML in the editor; Validate (a dry run)
and Create work as for any manifest.

```yaml
kinds:
  cert-manager.io/ClusterIssuer:
    templates:
      - name: Let's Encrypt (HTTP-01)
        description: ACME issuer using an ingress solver
        yaml: |
          apiVersion: cert-manager.io/v1
          kind: ClusterIssuer
          metadata:
            name: ${name:letsencrypt}
          spec:
            acme:
              server: https://acme-v02.api.letsencrypt.org/directory
              email: ${email}
              privateKeySecretRef:
                name: ${name:letsencrypt}-account-key
              solvers:
                - http01:
                    ingress:
                      ingressClassName: ${ingressClass:nginx}
```

**Placeholders.** `${name}` or `${name:default}`, where the name is a letter
or `_` followed by letters, digits, `_` and `-`, and the default is any text
without `}` or a line break:

- `${namespace}` (with or without a default) is replaced with the
  namespace chosen in the editor's title bar, and again when it changes
  before you edit;
- every other placeholder stays in the text for you to fill. The first one
  is selected when the template is picked, so typing replaces it; **Tab**
  selects the next one (wrapping around), and copies what you typed into the
  other placeholders of the same name first. Without placeholders left, Tab
  indents as usual. Placeholders are highlighted in plain values (not
  inside quoted or block strings), and "2 placeholders left" shows beside
  Validate, with **Use defaults** to replace each `${name:default}` with
  its default.

A placeholder left in the text is sent as it is, so the dry run (or the
API server) rejects what isn't valid there. Any other `${…}` (`${1}`,
`${ x }`) is plain text, and `plugin validate` warns about it in case it is
a typo; there is no escape for a literal `${name}`.

**Rules** (checked by `plugin validate` and at load, with `file:line`
positions inside the block):

- `name` (required) is unique within the kind; `description` is optional;
  `yaml` is required, at most 16 KiB, and parses as YAML with the
  placeholders in it (`name: ${name}` is a plain string);
- every document has `apiVersion` and `kind`; the first one creates the
  kind the template sits under (its group and Kind match the key). The
  others may be any kind (an issuer and the Secret it reads, a GitRepository
  and the Kustomization that applies it);
- at most 20 templates per kind; the `"*"` kind has none.

Templates are text you review and create yourself, through your own
credentials, so they need no permissions: they don't change the plugin's
permissions, its permissions hash or the consent it asks for. Only enabled,
loaded plugins contribute them.

Kinds that share an anchor (`cert-manager.io/ClusterIssuer: *issuer`) share
their templates too, which then fail the kind check for one of them; anchor
the shared fields (`panel: &issuerPanel`) instead and give each kind its own
`templates`.

### Fixtures and tests

```
my-plugin/
  plugin.yaml
  fixtures/
    test.yaml                now, context, readOnly, metric and subresource answers
    certificate-ready.yaml   first document: the object; the rest: what related lookups see
    __snapshots__/
      certificate-ready.yaml written by plugin test --update
```

`fixtures/test.yaml`:

```yaml
now: 2026-01-01T00:00:00Z     # what `now` is (default 2026-01-01T00:00:00Z)
context: demo                 # the context's name (default demo)
readOnly: false               # true: actions are hidden, as in the app
metrics:                      # query string → samples; without it there is no Prometheus
  'certmanager_certificate_expiration_timestamp_seconds{namespace="default", name="web-tls"}':
    - {labels: {name: web-tls}, value: 1774915200}
subresources:                 # since 0.2.22: what subresource GETs answer, by
  default/fedora/filesystemlist:   # namespace/name/subresource, name/subresource or subresource
    items:
      - {mountPoint: /, fileSystemType: ext4, usedBytes: 2147483648, totalBytes: 10737418240}
ranges:                       # since 0.2.26: chart range queries (rateWindow as for 1h: 2m)
  'sum(rate(kubevirt_vmi_cpu_usage_seconds_total{namespace="default", name="fedora"}[2m]))':
    - {labels: {}, values: [0.2, 0.25, 0.9, 0.4]}   # spread over the window, ending at now
```

A chart query without an answer in `ranges` draws its `metrics` answer as a
flat line, so a series that reuses a metric needs nothing more. A snapshot
shows each chart's data over the last hour: the queries it ran and, per
series, its name, point count and last value (not every point).

A subresource call with no answer in `subresources` fails, as one without
a guest agent does, so a fixture can show both.

Capture objects with **Copy YAML** or `kubectl get -o yaml`, and remove
what shouldn't be committed. `k8sman-server plugin test <folder>` renders
each fixture (the plugin's cells, the resolved panel, the actions offered
with their argv or patch body built from the input defaults, and the
alerts raised) and compares it with `fixtures/__snapshots__/<fixture>`,
printing a diff when they differ; `--update` writes the snapshots. Review
that diff before committing, as for any golden file.

### Tooling without a cluster

`k8sman-server plugin …` (linked as `k8sman` by the packages):

| Command | What it does |
|---|---|
| `validate <folder>…` | load and compile; every error and warning with its line; exit 1 on errors |
| `test [--update] <folder>…` | render the fixtures and compare them with (or write) the snapshots; exit 1 on a difference |
| `render <folder> <fixture.yaml>` | print what one fixture renders to, without comparing |
| `new <id> [<parent folder>]` | start a plugin, with one fixture and its snapshot |
| `import-k9s [--id <id>] <plugins.yaml>` | convert k9s plugins into shell actions (to stdout; warnings to stderr) |
| `schema` | print `plugin.yaml`'s JSON Schema, [`schema/plugin.v1.json`](../schema/plugin.v1.json) |

`import-k9s` maps scopes to kind keys (`pods` → `/Pod`, `deploy` →
`apps/Deployment`, `all` → `"*"`, and `certificates.cert-manager.io` →
`cert-manager.io/Certificate` with a warning to check it). It keeps
`shortCut`, `background` and `dangerous` (missing means `true`), renames
`$RESOURCE_NAME`, `$RESOURCE_GROUP` and `$RESOURCE_VERSION`, and skips
entries that use `$POD`, `$CONTAINER` or `$FILTER`. Validate the result
before loading it.

## Bundled plugins

One of the app's own integrations is a plugin: an ordinary plugin folder
compiled into the backend with Go `embed`, in
[`backend/internal/plugins/bundled/<id>/`](../backend/internal/plugins/bundled)
(`plugin.yaml`, `README.md`, `fixtures/`; only the first two are embedded):
[Dynamic Resource Allocation](../backend/internal/plugins/bundled/dra)
(`dra`), which replaced the `dra` module, since removed.

External Secrets, cert-manager and Kyverno were bundled up to 0.2.16 and
now ship through the plugin directory
([`k8sman-plugins/plugins`](https://github.com/matty234/k8sman-plugins/tree/main/plugins/), same ids); see
[Bundled plugins moved to the directory](#bundled-plugins-moved-to-the-directory).

- **Loaded by default.** They load at start (a parse each; a kind compiles
  on first use), with or without developer mode, and whether the Plugins
  integration is on or off: that switch now turns off only your own plugins.
- **Trusted.** No consent prompt: their actions need no Allow… first. They
  still read only the kinds they declare (and never Secret values), change
  the cluster only through the action path, every patch still shows its dry
  run and asks, every shell command still asks, and all of them are hidden
  and refused on read-only contexts.
- **A switch each.** Each has a row in **Settings ▸ Integrations**, like a
  module (name, description, on/off, and its [status line](#status-lines),
  or else whether the cluster serves its kinds), marked "plugin", in the
  place of the module it replaces, if any. Off is saved in
  settings.json's `plugins.disabled`, as for any plugin. In developer mode
  they also appear under Integrations ▸ Installed ▸ Developer (marked
  *built in*) with their kinds and permissions (the row's chevron).
- **Overridable.** A plugin folder with the same `id`, loaded in developer
  mode, overrides the bundled copy while it is loaded (badges *Unpacked ·
  overrides bundled* and *Bundled · overridden*): load
  `backend/internal/plugins/bundled/dra` to work on it with hot
  reload. Two of your own folders with one id still refuse the second.
- **Tested in `go test`.** `TestPluginTestGolden` validates every bundled
  plugin and the cert-manager example, and runs their fixtures against their
  snapshots (a bundled plugin must have fixtures). By hand:
  `k8sman-server plugin test backend/internal/plugins/bundled/dra`.

To add one: a folder under `bundled/` with fixtures and snapshots, and, if
it replaces a module, an entry in `bundled.ReplacesModule`.

### Comparing a bundled plugin with the module it replaces

When a module is rewritten as a bundled plugin, the module can stay in the
app for a while to compare the two (`bundled.ReplacesModule`). They are
never on at once: a module that a bundled plugin replaces is off (the
backend leaves out its routes, overview inputs and actions, and the UI its
sidebar section, panels, icons and Integrations row), unless settings.json's
`plugins.useModule` names the plugin; then the plugin is off and the module
on. Default: the plugin.

To flip: turn on developer mode (Settings ▸ Integrations ▸ Installed ▸
Developer), open the plugin's row there and switch **Use the built-in module instead**; switch it
off to go back. It applies at once (tables, sidebar and inspector follow).
Or edit `~/.config/k8sman/settings.json` with the app closed, e.g.
`{"plugins": {"useModule": ["<plugin id>"]}}` (or `PUT /api/plugins/settings
{"useModule": [...]}`).

No bundled plugin replaces a module now: External Secrets, DRA and Kyverno
were compared with their modules and the modules removed (§13). A saved
`useModule` entry for a plugin without a module is ignored.

### Bundled plugins moved to the directory

In 0.2.17, `external-secrets`, `cert-manager` and `kyverno` left the
bundled set for the plugin directory (versions 1.1.0, 1.2.0 and 1.1.0 there,
`minAppVersion: "0.2.17"`, so 0.2.15 and 0.2.16, which refuse to install
an id they have built in, never try). They keep their ids, so
`plugins.disabled`, consent and table preferences carry over. A one-time
move per install (`internal/plugins/migrate.go`), recorded per id in
settings.json's `plugins.migrated` so it never runs again:

- **Turned off** (`plugins.disabled` names it): nothing is installed
  (`off`). The switch stays off should the user install it later.
- **Already installed** from the directory: done (`installed`).
- **In use**: it wasn't turned off (bundled plugins were on by default)
  *and* it is relevant: settings show it was used (a consent recorded for
  its id, or table preferences, `tables["group/Kind"]`, saved for one of
  its kinds), or the current cluster serves one of its kinds (the cached
  discovery, as suggestions use). These are the cheapest signals that need
  no cluster round trip; plugin usage counters aren't persisted.
  - The directory version asks for exactly the bundled permissions (the
    same permissions hash): installed silently, its consent recorded for
    that hash, as the bundled copy loaded without a prompt (`installed`).
  - Other permissions: not installed (`consent`). It is listed as an
    update that needs the user's OK (`state: update`,
    `permissionsChanged`, `installedVersion` the bundled version) in
    `GET /api/plugins/directory[/updates]` and among the suggestions where
    the cluster serves its kinds, so the app's update notice and
    Marketplace offer it with the consent prompt.
- **Not in use** (a cluster is known, it serves none of its kinds, and
  settings show nothing): nothing (`unused`). Marketplace suggests it on
  clusters that serve its kinds.
- **Undecided** (no cluster known yet, or the directory unreachable, not
  configured or without a compatible version): tried again on the app's
  next notice check (`GET /api/plugins/directory/updates`: start,
  connecting to a context, daily) and hourly in the backend (`Directory.Run`,
  which also tries once at start), for as long as this release runs.

**Fallback for one release.** The 0.2.16 copies are embedded in
[`backend/internal/plugins/legacy`](../backend/internal/plugins/legacy)
(no fixtures: those are in the directory repo). One loads, like a bundled
plugin (no consent; its switch in Settings ▸ Integrations), only while its
move is undecided or `consent` and it isn't installed from the directory,
marked *Built in · moving to Marketplace* (`moving` in `GET /api/plugins`).
It doesn't count as built in for the directory, so it can be installed
over; a directory copy with its id overrides it. TODO(0.2.19): delete
`legacy/`, `migrate.go`, `Options.Legacy`, `plugins.migrated` and this
section.

**Release order.** Publish the directory first (the three plugins in the
signed index), then the 0.2.17 app; until the index lists them, the move
waits and the legacy copies keep running.

## 1. Goals and non-goals

Goals:

- **Look native.** Plugins say *what* to show; the app draws it with its own
  widgets, so plugins follow theme changes for free.
- **Cost what built-ins cost.** CEL is compiled once and evaluated in the Go
  backend over the shared watch cache. The UI never runs plugin code.
- **Easy to write.** No build step, hot reload, file:line errors, a JSON
  Schema, golden tests against fixtures.
- **Safe.** Plugins read only what they declare, change the cluster only
  through the existing action path, and run local commands only after
  consent and a per-run confirmation.

Non-goals for v1:

- Whole pages, custom widgets, or any code other than CEL (no rfw,
  WebAssembly or native code). (Sidebar sections and kind icons are in v1:
  see §12, question 7.)
- Network access from plugins, other than PromQL through the existing
  Prometheus module.
- Replacing deep integrations. Argo CD, Helm, Hubble and the like (their
  own pages, streams, backends) stay modules. Integrations that are columns,
  panels, tabs and lookups can be plugins: External Secrets, DRA and Kyverno
  are now bundled plugins (§13).
- Reading Secret values.

## 2. Concepts and layout

A plugin contributes to **kinds**. For each kind it can add:

| Contribution | Where it shows | Evaluated |
|---|---|---|
| Columns | the kind's table | per row, in the table builder |
| Panel sections | the inspector's Overview tab | per object change, streamed |
| Tabs | inspector tabs of their own, or sections of the Security tab | with the panel sections |
| Actions | inspector header, row menu, palette | on click |
| Alerts | Overview page and Alerts tiles | per object, on each overview poll |
| Status line | the plugin's row in Settings ▸ Integrations | per object, when the row is shown (at most every 30 s) |

Palette entries are not a separate contribution: plugin actions appear in the
palette wherever built-in actions do.

```
cert-manager/
  plugin.yaml          the plugin (one file in v1)
  README.md            shown in the in-app browser
  icon.png             optional, ≤ 64 KB, square
  fixtures/
    test.yaml          test settings (now, context)
    certificate-ready.yaml
    certificate-expiring.yaml
    __snapshots__/     golden output, written by `k8sman plugin test --update`
```

Installed plugins live next to the settings, in
`~/.config/k8sman/plugins/<id>/` on every platform (decided in §12, question
1). Dev plugins are loaded from wherever they are.

## 3. `plugin.yaml` reference

Fields marked **CEL** hold a CEL expression; all others are plain text or
literals. A field is never both. Plain text never contains expressions.

### Top level

| Field | Type | Notes |
|---|---|---|
| `apiVersion` | string | `k8sman.dev/v1` |
| `id` | string | `^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$`, unique in the index |
| `name` | string | display name |
| `version` | semver | |
| `description` | string | ≤ 200 characters |
| `authors` | list of string | |
| `homepage` | URL | optional |
| `minAppVersion` | semver | optional; older apps say "needs k8sman ≥ x" instead of failing to parse |
| `permissions` | Permissions | see §6 |
| `nav` | `{title, kinds, icon}` | optional: a sidebar section for the plugin's kinds; `kinds` in display order (default: the plugin's kinds in file order). `icon` is the section's glyph, a name from the icon list (default: the plugin's `icon.png`, else its first kind's API group logo; a section of built-in kinds, listed under Kubernetes, gets a generic glyph). `icon` needs k8sman ≥ 0.2.27 (set `minAppVersion`). `after` is deprecated and ignored |
| `kinds` | map of kind key → Kind | |

Unknown fields are a load error (typos are caught), so a plugin that uses a
field added after v1 was frozen sets `minAppVersion` (see
[Compatibility](#compatibility)).

A **kind key** is `group/Kind`, as in the UI: `/Pod`,
`cert-manager.io/Certificate`. The key `"*"` (any kind) may hold
`variables`, `related`, `metrics`, `panel` (sections and tabs, not
`generic`) and `actions`, and only it takes `exceptKinds` (kind keys it
skips) and `scope` (`any` (default), `namespaced` or `cluster`); columns,
`hideColumns`, alerts, `status`, `icon`, `version` and `templates` are per kind. YAML anchors work, so two kinds can
share a definition (or one field of it).

### Kind

| Field | Type | Notes |
|---|---|---|
| `version` | string | optional; the entry applies only to this API version, which is the one read (default: any version; the preferred one is read) |
| `icon` | string | the kind's sidebar glyph: a name from the icon list (§4), or `icon.png` for the plugin's own |
| `variables` | map of name → **CEL** | named values, `variables.<name>`; evaluated lazily, at most once per evaluation |
| `related` | map of name → Related | §6 |
| `metrics` | map of name → Metric | §6 |
| `subresources` | map of name → `{name, group, version, when}` | since 0.2.22; GET subresources for panels ([Subresource data](#subresource-data)); not on `"*"` |
| `columns` | list of Column | |
| `hideColumns` | list of string | default columns to drop (by name, any case); `"*"`: all but Name, Namespace and Age |
| `panel` | `{generic, sections: [Section], tabs: [Tab]}` | §4; `generic`: `keep` (default), `collapse` or `replace` |
| `actions` | list of Action | |
| `alerts` | list of Alert | |
| `status` | Status | the kind's part of the plugin's status line (below) |
| `templates` | list of Template | starting points for the create editor ([Template](#template)); not on `"*"` |
| `exceptKinds`, `scope` | list of kind keys; enum | `"*"` only, see above |

### Column

| Field | Type | Notes |
|---|---|---|
| `name` | string | a plugin column with the same name as a default (built-in or CRD printer) column replaces it in place; new ones go before Age |
| `value` | **CEL** | the cell; null or an empty optional renders empty |
| `type` | enum | `string` (default), `number`, `age`, `until`, `status`, `percent`, `bool`, `labels`, `quantity`, `bytes` (the app's table column types, so `string` rather than the panels' `text`) |
| `description` | string | header tooltip |

`until` is new for plugins (and available to jq columns): a future
timestamp shown as time remaining ("29d"), red once it has passed. It keeps
`now` out of most column expressions, so rows stay memoised.

### Action

| Field | Type | Notes |
|---|---|---|
| `id`, `label` | string | |
| `icon` | string | from the icon list (§4) |
| `when` | **CEL** | whether the action is offered for this object |
| `shortcut` | string | e.g. `shift+R`; ignored with a warning if it clashes with a built-in |
| `dangerous` | bool | default `true`; styles the action as dangerous. Every plugin action is hidden, and refused, on read-only contexts |
| `confirm` | bool | k9s compatibility: every plugin action is confirmed in v1, so `false` is ignored (with a warning) |
| `message` | string | extra text in the confirmation |
| `shell` | Shell | exactly one of `shell`, `patch`, `subresource` and `create` |
| `patch` | Patch | |
| `subresource` | Subresource | since 0.2.20; call a subresource of the object ([Subresource and create actions](#subresource-and-create-actions)) |
| `create` | Create | since 0.2.20; create an object that refers to this one |
| `inputs` | list of Input | patch, subresource and create actions |

Shell (k9s-compatible, see below):

| Field | Type | Notes |
|---|---|---|
| `command` | string | must be listed in `permissions.commands` |
| `args` | list of string | `$VAR` expanded per argument |
| `env` | map of string | extra environment, `$VAR` expanded |
| `background` | bool | run without a dock tab; report exit status and the last lines of output |

Patch:

| Field | Type | Notes |
|---|---|---|
| `type` | enum | `merge` or `json` |
| `body` | **CEL** | a map (merge) or a list of operations (json) |

Subresource (since 0.2.20):

| Field | Type | Notes |
|---|---|---|
| `name` | string | required; kind key + `/` + name must be in `permissions.subresources` |
| `method` | enum | `PUT` (default) or `POST` |
| `group`, `version` | string | the API serving it (default: the object's group and version) |
| `body` | **CEL** | a map sent as JSON (default `{}`); sees `input` |

Create (since 0.2.20):

| Field | Type | Notes |
|---|---|---|
| `kind` | kind key | required; must be in `permissions.create` |
| `body` | **CEL** | required; the object: `apiVersion` and `kind` matching `kind`, `metadata.name` or `metadata.generateName`; sees `input` |

Input: `name`, `label`, `type` (`string`, `int`, `bool`, `enum`), `options`
(enum only), `default` (**CEL**), `validate` (**CEL**, bool, sees `input`),
`validateMessage`.

Patch, subresource and create actions always confirm (the existing
dialog: context named, a warning on non-local clusters, a dry-run first,
or for a subresource the request) and are refused on read-only contexts.
There is no field to turn that off. The core already offers Scale for any
kind with a scale subresource, so plugins don't redeclare it (`scale` is
not a subresource a plugin may call).

### Alert

| Field | Type | Notes |
|---|---|---|
| `id` | string | category id `plugin.<pluginId>.<id>` |
| `label` | string | tile label, e.g. "Certificates expiring" |
| `severity` | enum | `error` (same as `critical`), `critical`, `warning`, `info` |
| `section` | enum | an existing overview section (`pods`, `workloads`, `jobs`, `nodes`, `storage`, `network`) or `custom` (default) |
| `when` | **CEL** | bool: whether this object has the problem |
| `message` | **CEL** | string |
| `since` | **CEL** | optional timestamp or RFC3339 string |

### Status

A plugin's status line is its kinds' `status` parts in file order, joined
with ` · `: "ExternalSecrets: 12 · not synced: 2". It is coloured by the
most severe count that isn't zero (error/critical red, warning amber).

| Field | Type | Notes |
|---|---|---|
| `label` | string | what the objects are called: "ExternalSecrets: 12" |
| `counts` | list of `{label, when` **CEL** bool`, severity}` | objects for which `when` is true: " · not synced: 2"; `severity` `error` (same as `critical`), `critical`, `warning` (default) or `info` |

Counted over every namespace from the watch cache, with the alerts'
limits (100,000 per expression, 500 ms per plugin); `when` sees what an
alert's does (the object, `variables`, `now`; not `related` or `metrics`).
Served by `GET /api/plugins/status`.

### Template

| Field | Type | Notes |
|---|---|---|
| `name` | string | required; unique within the kind; the row's title in the editor |
| `description` | string | optional; the row's second line |
| `yaml` | string | required, ≤ 16 KiB: one or more YAML documents, each with `apiVersion` and `kind`; the first creates this kind, the others may be any kind |

At most 20 per kind. Placeholders: `${namespace}` is the editor's
namespace; `${name}` and `${name:default}` are filled by the user (name:
`[A-Za-z_][A-Za-z0-9_-]*`; default: no `}` or line break). Templates need
no permissions and don't change the permissions hash. Served by
`GET /api/plugins/templates?kind=group/Kind` (enabled, loaded plugins only).
See [Templates](#templates) in the guide. Added after the v1 freeze (an
optional field): a plugin with templates sets `minAppVersion: 0.2.17` so
older apps say what they need instead of rejecting the field.

### k9s compatibility

Shell actions follow k9s: `command` + `args` with variable expansion,
`background`, `confirm`, `dangerous`, `shortCut` → `shortcut`, `scopes` →
kind keys. Supported variables: `$NAME`, `$NAMESPACE`, `$CONTEXT`,
`$CLUSTER`, `$USER`, `$KUBECONFIG`, `$GROUP`, `$VERSION`, `$RESOURCE`,
`$KIND` and `$COL-<NAME>` (a column of the object's row, upper-cased,
spaces as `_`). `$POD`, `$CONTAINER` and `$FILTER` are not supported in v1.
`k8sman plugin import-k9s plugins.yaml` converts a k9s file; scopes are
mapped to kind keys through discovery, and a missing `dangerous` becomes
`true`.

Commands run without a shell (argv, one argument per entry), in a new tab of
the local shell dock, with the same `KUBECONFIG` as local shells (the
context on screen first). Values are also exported as environment variables
(`K8SMAN_NAME`, …). A plugin that wants a shell writes
`command: sh, args: [-c, 'cmctl renew "$K8SMAN_NAME"']`; the validator warns
when a `-c` script interpolates `$COL-…` directly.

### Example: cert-manager

The full plugin is in the plugin directory, in
[`k8sman-plugins/plugins/cert-manager`](https://github.com/matty234/k8sman-plugins/tree/main/plugins/cert-manager)
(bundled with the app up to 0.2.16); the listing below is its shape from
the design. A short commented copy to
start from is [`examples/plugins/cert-manager`](../examples/plugins/cert-manager).

```yaml
# yaml-language-server: $schema=https://raw.githubusercontent.com/matty234/k8sman-plugins/main/schema/plugin.v1.json
apiVersion: k8sman.dev/v1
id: cert-manager
name: cert-manager
version: 1.0.0
description: Columns, panels, renew and expiry alerts for cert-manager.
authors: [k8sman]
homepage: https://cert-manager.io

permissions:
  read:
    - cert-manager.io/Certificate
    - cert-manager.io/CertificateRequest
    - cert-manager.io/Issuer
    - cert-manager.io/ClusterIssuer
    - /Secret                 # names and keys only; values are never given to plugins
  commands: [cmctl]

kinds:
  cert-manager.io/Certificate:
    variables:
      notAfter: object.?status.?notAfter                  # optional
      issuer: related.?issuer.or(related.?clusterIssuer)  # optional; panels only (uses related)

    related:
      secret:
        kind: /Secret
        name: object.spec.secretName
      issuer:
        kind: cert-manager.io/Issuer
        when: >-
          object.spec.issuerRef.?group.orValue("cert-manager.io") == "cert-manager.io" &&
          object.spec.issuerRef.?kind.orValue("Issuer") == "Issuer"
        name: object.spec.issuerRef.name
      clusterIssuer:
        kind: cert-manager.io/ClusterIssuer
        when: >-
          object.spec.issuerRef.?group.orValue("cert-manager.io") == "cert-manager.io" &&
          object.spec.issuerRef.?kind.orValue("Issuer") == "ClusterIssuer"
        name: object.spec.issuerRef.name
      requests:
        kind: cert-manager.io/CertificateRequest
        owner: true

    hideColumns: [Status]     # the CRD's printer column; Ready says the same
    columns:
      - name: Ready           # replaces the printer column of the same name
        type: status
        value: 'conditionTrue(object, "Ready") ? "Ready" : condition(object, "Ready").?reason.orValue("Pending")'
      - name: Issuer
        value: object.spec.issuerRef.?kind.orValue("Issuer") + "/" + object.spec.issuerRef.name
      - name: Expires
        type: until
        value: variables.notAfter

    panel:
      sections:
        - title: Certificate
          icon: verified
          blocks:
            - type: message
              severity: error
              when: variables.notAfter.hasValue() && timestamp(variables.notAfter.value()) < now
              text: '"Expired " + humanDuration(age(variables.notAfter.value())) + " ago"'
            - type: message
              severity: warning
              when: >-
                variables.notAfter.hasValue() && timestamp(variables.notAfter.value()) >= now &&
                until(variables.notAfter.value()) < duration("336h")
              text: '"Expires in " + humanDuration(until(variables.notAfter.value()))'
            - type: fields
              items:
                - label: Secret
                  value: object.spec.secretName
                  link: ref("", "Secret", object.spec.secretName)
                - label: Issuer
                  value: object.spec.issuerRef.?kind.orValue("Issuer") + "/" + object.spec.issuerRef.name
                  link: >-
                    ref(object.spec.issuerRef.?group.orValue("cert-manager.io"),
                        object.spec.issuerRef.?kind.orValue("Issuer"), object.spec.issuerRef.name)
                - label: Issuer status
                  type: status
                  value: >-
                    !variables.issuer.hasValue() ? "Not found" :
                    conditionTrue(variables.issuer.value(), "Ready") ? "Ready" : "Not ready"
                - label: Common name
                  value: object.spec.?commonName
                - label: Expires
                  type: until
                  value: variables.notAfter
                - label: Renews
                  type: until
                  value: object.?status.?renewalTime
                - label: Duration
                  value: object.spec.?duration.orValue("2160h (default)")
        - title: DNS names
          icon: dns
          when: object.spec.?dnsNames.orValue([]).size() > 0
          blocks:
            - type: chips
              items: object.spec.dnsNames
        - title: Conditions
          blocks:
            - type: conditions
        - title: Secret
          icon: key
          blocks:
            - type: message
              severity: warning
              when: '!has(related.secret)'
              text: '"Secret " + object.spec.secretName + " does not exist yet"'
            - type: fields
              when: has(related.secret)
              items:
                - label: Name
                  value: related.secret.metadata.name
                  link: ref(related.secret)
                - label: Type
                  value: related.secret.type
                - label: Created
                  type: age
                  value: related.secret.metadata.creationTimestamp
            - type: chips
              when: has(related.secret)
              items: related.secret.?data.orValue({}).map(k, k)
        - title: Requests
          icon: history
          when: size(related.requests) > 0
          blocks:
            - type: table
              rows: related.requests
              sortBy: Created
              descending: true
              limit: 5
              columns:
                - name: Name
                  value: item.metadata.name
                  link: ref(item)
                - name: Ready
                  type: status
                  value: 'conditionTrue(item, "Ready") ? "Ready" : condition(item, "Ready").?reason.orValue("Pending")'
                - name: Created
                  type: age
                  value: item.metadata.creationTimestamp

    actions:
      - id: renew
        label: Renew
        icon: refresh
        shortcut: shift+R
        message: cmctl marks the certificate for renewal; cert-manager issues a new one now.
        shell:
          command: cmctl
          args: [renew, --context, $CONTEXT, -n, $NAMESPACE, $NAME]

    alerts:
      - id: expired
        label: Certificates expired
        severity: critical
        when: variables.notAfter.hasValue() && timestamp(variables.notAfter.value()) < now
        message: '"Expired " + humanDuration(age(variables.notAfter.value())) + " ago"'
        since: variables.notAfter.value()
      - id: expiring
        label: Certificates expiring within 14 days
        severity: warning
        when: >-
          variables.notAfter.hasValue() && timestamp(variables.notAfter.value()) >= now &&
          until(variables.notAfter.value()) < duration("336h")
        message: '"Expires in " + humanDuration(until(variables.notAfter.value()))'
      - id: not-ready
        label: Certificates not ready
        severity: warning
        when: condition(object, "Ready").hasValue() && !conditionTrue(object, "Ready")
        message: condition(object, "Ready").?message.orValue("Not ready")
        since: condition(object, "Ready").?lastTransitionTime.orValue(object.metadata.creationTimestamp)

  cert-manager.io/Issuer: &issuer
    columns:
      - name: Type
        value: >-
          has(object.spec.acme) ? "ACME" : has(object.spec.ca) ? "CA" :
          has(object.spec.vault) ? "Vault" : has(object.spec.venafi) ? "Venafi" :
          has(object.spec.selfSigned) ? "SelfSigned" : "Other"
      - name: Server
        value: object.spec.?acme.?server
    panel:
      sections:
        - title: Issuer
          blocks:
            - type: fields
              items:
                - label: ACME server
                  value: object.spec.?acme.?server
                - label: ACME email
                  value: object.spec.?acme.?email
                - label: CA secret
                  value: object.spec.?ca.?secretName
            - type: conditions
  cert-manager.io/ClusterIssuer: *issuer
```

Notes on the expressions: `object.?a.?b` is CEL's optional chaining (absent
fields give an empty optional instead of an error); `variables.issuer`
refers to `related`, so it may only be used in panels and actions (§5).
`dnsNames` and `secretName` are required by the CRD schema, so they are read
directly; a fixture without them shows an error in that cell or row, not a
crash.

### Example: Karpenter NodePool

```yaml
apiVersion: k8sman.dev/v1
id: karpenter
name: Karpenter
version: 0.1.0
description: NodePool limits, node claims and a CPU-limit action.
permissions:
  read: [karpenter.sh/NodePool, karpenter.sh/NodeClaim]
  patch: [karpenter.sh/NodePool]

kinds:
  karpenter.sh/NodePool:
    version: v1
    variables:
      cpuLimit: object.spec.?limits.?cpu                      # optional
      cpuUsed: object.?status.?resources.?cpu.orValue("0")
    related:
      claims:
        kind: karpenter.sh/NodeClaim
        selector: '{"karpenter.sh/nodepool": object.metadata.name}'
    columns:
      - name: Nodes
        type: quantity
        value: object.?status.?resources.?nodes.orValue("0")
      - name: CPU used
        type: percent
        value: >-
          variables.cpuLimit.hasValue()
            ? dyn(100.0 * quantity(variables.cpuUsed).asApproximateFloat()
                  / quantity(variables.cpuLimit.value()).asApproximateFloat())
            : dyn(null)
    panel:
      sections:
        - title: Capacity
          icon: memory
          blocks:
            - type: bar
              label: CPU
              when: variables.cpuLimit.hasValue()
              value: quantity(variables.cpuUsed).asApproximateFloat()
              max: quantity(variables.cpuLimit.value()).asApproximateFloat()
              format: quantity
            - type: fields
              items:
                - label: Node class
                  value: object.spec.template.spec.nodeClassRef.name
                  link: >-
                    ref(object.spec.template.spec.nodeClassRef.group,
                        object.spec.template.spec.nodeClassRef.kind,
                        object.spec.template.spec.nodeClassRef.name)
                - label: Consolidation
                  value: object.spec.?disruption.?consolidationPolicy
                - label: Weight
                  type: number
                  value: object.spec.?weight
        - title: Node claims
          blocks:
            - type: table
              rows: related.claims
              empty: No node claims.
              columns:
                - name: Name
                  value: item.metadata.name
                  link: ref(item)
                - name: Type
                  value: item.metadata.?labels[?"node.kubernetes.io/instance-type"]
                - name: Ready
                  type: status
                  value: 'conditionTrue(item, "Ready") ? "Ready" : "Not ready"'
        - title: Conditions
          blocks:
            - type: conditions
    actions:
      - id: set-cpu-limit
        label: Set CPU limit…
        icon: tune
        inputs:
          - name: cpu
            label: CPU limit
            type: string
            default: variables.cpuLimit.orValue("")
            validate: isQuantity(input.cpu)
            validateMessage: Enter a quantity such as 100 or 64000m.
        patch:
          type: merge
          body: '{"spec": {"limits": {"cpu": input.cpu}}}'
    alerts:
      - id: near-cpu-limit
        label: NodePools near their CPU limit
        severity: warning
        section: nodes
        when: >-
          variables.cpuLimit.hasValue() &&
          quantity(variables.cpuUsed).asApproximateFloat()
            >= 0.9 * quantity(variables.cpuLimit.value()).asApproximateFloat()
        message: '"Using " + string(variables.cpuUsed) + " of " + string(variables.cpuLimit.value()) + " CPU"'
```

## 4. Panel vocabulary v1

A panel is a list of **sections**: `title` (text), `icon` (text), `when`
(**CEL** bool), `summary` (**CEL** string: a short text at the right of the
header), `badge` (`{text` **CEL**`, severity` **CEL**`, when}`: a coloured
badge in the header, before the summary), `collapsed` (bool), `placement`
(`top` or `bottom`, the default) or `after` (a core section id; see
*Placement* below), `blocks` (list). Each section is a `DetailSection`.
Every block also takes `when`.

**Severities.** A `severity` expression (badges, a section's badge, fields,
table columns) returns one of `error`, `warning`, `ok`, `info`, `neutral`
(`$defs/Severity` in the schema; its literals are offered as completions).
`critical`, `warn` and `success`, accepted before v1, still mean `error`,
`warning` and `ok`, and `plugin validate` warns where they are written, as
it does for a name that is no severity (shown as if none were given). The
backend sends only the five names. Without a severity a `status` value or a
badge colours itself from its text, as before; the `message` block's
`severity` stays a fixed `info`, `warning` or `error`.

A panel's **tabs** (`panel.tabs`) are `{id, title, icon, when` **CEL** bool`,
into, sections}`: an inspector tab with its own sections, after the kind's
tabs, shown while `when` holds (default: always). `into: security` puts the
sections in the Security tab instead, on the kinds that have one (Pods and
workloads); there they are drawn as that tab's sections. A title may not be
Overview, YAML or Events, nor appear twice in a kind entry. `id` matches
`^[a-z][a-z0-9-]*$`, is unique among the entry's tabs and defaults to a slug
of the title; set it on a tab you may retitle. `into` is `security` (the
only host tab in v1; more may be added later).

| Block | Widget | Fields |
|---|---|---|
| `fields` | `KeyValueTable` | `items`: list of `{label, value` **CEL**`, type, link` **CEL** `Ref, copy: bool, mono: bool, severity` **CEL**`, when}`. A row whose value is null or empty is hidden; `mono` draws it in the monospace font; `severity` colours it |
| `badges` | `StatusBadge` row | `items`: list of `{text` **CEL**`, severity` **CEL** optional`, when}`; without severity the badge colours itself from the text |
| `chips` | `Chipish` / `LabelChips` | `items` **CEL**: a list of strings, or a map (shown as `key=value`) |
| `conditions` | `ConditionsTable` | `from` **CEL**, default `object.status.conditions` |
| `links` | `ResourceLink` list | `items` **CEL**: a list of Refs; `empty` (text) |
| `table` | compact table | `rows` **CEL** list; `columns`: list of `{name, value` **CEL** (sees `item`)`, type, link, mono: bool, detail: bool, severity` **CEL** (sees `item`)`}`; `sortBy` (column name), `descending`, `limit` (default 20, "Show all" beyond), `empty` (text). A `detail` column is drawn on its own line under its row, across the table |
| `settings` | `KeyValueTable` | `value` **CEL**: a map of any depth, flattened into sorted `path → value` rows; `limit` (default 14, at most 50; "and N more" beyond), `empty` (text). See below |
| `bar` | `UsageBar` | `label`, `value` **CEL** number, `max` **CEL** number, `format`: `number`, `quantity` (SI: 34.4G), `bytes` (binary: 32 GiB) or `percent`; amber from 80%, red from 90% |
| `chart` | `MetricHistoryChart` | since 0.2.26 (needs `permissions.prometheus`): `label` (title), `series`: list of `{label, labelFrom, query` **CEL** string (may read `rateWindow`) **or** `metric` (a metrics name)`, instance, style}` (`style`: `data`, `line` or `dashed`), `max` **CEL** number (a ceiling line), `format`: `number`, `percent` (0–1), `bytes`, `bytesPerSecond` or `cores`; `events` (bool): the object's events on the time axis. One range picker per section; see [History charts](#history-charts) |
| `code` | `CodeBlock` | `value` **CEL**: a string, or any value, shown as YAML (JSON with `language: json`); `language`: `text`, `yaml`, `json` or `shell` |
| `json` | `JsonTree` | `value` **CEL**, any value |
| `message` | `InlineMessage` / `Callout` | `text` **CEL** string, `severity`: `info`, `warning` or `error`; `title` **CEL** string, optional: a warning or error with a title is a callout headed by it, the text under it |

Value `type` in `fields` and `table` columns: `text` (default), `number`,
`bool`, `status`, `age` (with the timestamp in a tooltip), `until`,
`timestamp`, `quantity`, `labels`, `url` (opens the browser on click),
`code` (monospace, with copy; a value that isn't a string is shown as
YAML). A `status` value colours itself from its text (Ready, Failed,
Pending, …, and the policy-report results pass, warn and fail) unless the
field or column gives a `severity`; with one, other values are drawn in
its colour (`neutral`: quiet).

**The `settings` block** shows a configuration object (a store's provider,
an issuer's ACME or Vault settings) as the module panels did, which CEL
can't (it has no recursion). The host walks the map: nested keys join with
`.`; a list of scalars is one row (`a, b`), a list of maps says how many
entries it has; a value longer than 80 characters says how long it is;
nulls and empty strings are skipped. A map with a string `name` under a key
ending in `SecretRef`, `ConfigMapRef` or `ServiceAccountRef` (any case:
`tokenSecretRef`, `secretRef`, `serviceAccountRef`) is a **reference**: one
row, `Secret/<name> · <key>`, linked to that object in the map's
`namespace` or the object's (not linked when neither is known, as for a
cluster-scoped object). A reference shows a name and a key, never anything
read from the object it names: plugins never see Secret values, and this
block reads nothing beyond the value it is given.

`icon` is one of a fixed list of ~40 Material icon names (in the schema as an
enum: `verified`, `key`, `dns`, `history`, `memory`, `tune`, `refresh`,
`lock`, `storage`, `cloud`, `link`, `warning`, …). Flutter tree-shakes its
icon font, so arbitrary names can't be looked up at runtime.

**Placement.** Plugin sections come after the shared Metadata section. For a
kind with a compiled-in panel they follow its sections. For a kind that only
has the generic custom-resource panel, they replace its summary; the generic
spec and status trees stay, collapsed, at the end. Two plugins for one kind
appear in plugin id order. Panels get the shared YAML and Events tabs as
before; plugin tabs come after the kind's own tabs and before YAML. (As
built: plugin sections come before Owns and Metadata, and the generic
panel's sections follow them unless `panel.generic` says `collapse` or
`replace`; see §13. Tabs were added with the DRA and Kyverno ports.)

On a kind with a compiled-in panel a section's `placement` and `after`
choose where among the panel's sections it goes: `top` before them,
`bottom` (the default) after them, `after: <id>` right after the core
section with that id. Several plugin sections in one place keep their
plugin, then manifest, order. An `after` the panel doesn't show for this
object (a conditional section, a module that is off, a typo) puts the
section at the bottom; `plugin validate` warns about ids the kind's panel
doesn't have (for a `"*"` entry, ids no panel has), and that placement does
nothing on kinds without a compiled-in panel (plugin sections lead there)
and in tabs. A plugin's notes and errors go with its first section.

**Core section ids.** Ids are stable API: a title may change, its id
doesn't. Top to bottom; *(c)* = shown only for some objects. A panel that
draws one view of several sections (Service, Ingress, Node, …) has one id
for it, `overview`; nothing can go between its parts.

| Kind | Section ids |
|---|---|
| `/Pod` | `status`, `containers`, `volumes` (c), `scheduling` (c), `configuration`, `history` (c, Prometheus), `network` (c), `gpus` (c), `conditions` |
| `apps/Deployment` | `status`, `pods`, `usage`, `history`, `rollout-history`, `strategy`, `pod-template`, `scheduling`, `conditions`, `selector` |
| `apps/StatefulSet` | `status`, `pods`, `usage`, `history`, `volume-claims` (c), `strategy`, `pod-template`, `scheduling`, `conditions` (c), `selector` |
| `apps/DaemonSet` | `status`, `pods`, `usage`, `history`, `strategy`, `scheduling`, `pod-template`, `conditions` (c), `selector` |
| `apps/ReplicaSet` | `status`, `pods`, `pod-template`, `scheduling`, `conditions` (c), `selector` |
| `autoscaling/HorizontalPodAutoscaler` | `status`, `metrics`, `behavior`, `conditions` |
| `policy/PodDisruptionBudget` | `status`, `pods`, `conditions`, `selector` |
| `batch/Job` | `status`, `pods`, `spec`, `pod-template`, `conditions` |
| `batch/CronJob` | `status`, `jobs`, `next-runs`, `spec`, `job-template` |
| `/Service` | `overview` (header, ports, endpoints, access), `routed-by` (c) |
| `networking.k8s.io/Ingress`, `networking.k8s.io/NetworkPolicy` | `overview` |
| `networking.k8s.io/IngressClass` | `class`, `used-by` |
| `discovery.k8s.io/EndpointSlice` | `status`, `endpoints` |
| `/Endpoints` | `status`, then `subset-0`, `subset-1`, … (c, one per subset) |
| `/ConfigMap` | `status`, `data`, `used-by`, `binary-data` (c) |
| `/Secret` | `status`, `external-secret` (c), `data`, `used-by` |
| `/ServiceAccount` | `status`, `used-by`, `secrets`, `permissions` |
| `/PersistentVolumeClaim` | `status`, `history` (c), `mounted-by`, `volume`, `data-source` (c), `conditions` (c), `statefulset` (c) |
| `/PersistentVolume` | `status`, `source`, `node-affinity` (c), `mount-options` (c) |
| `storage.k8s.io/StorageClass` | `status`, `used-by`, `parameters`, `allowed-topologies` (c) |
| `/Node` | `overview` (status, pods, history, usage), `gpus` (c), `capacity`, `taints`, `conditions`, `system-info`, `addresses`, `images` |
| `/Namespace` | `overview`, `quotas`, `warnings` |
| `/Event`, `events.k8s.io/Event` | `status`, `other-events` (c) |
| `/ResourceQuota` | `usage`, `scopes` (c) |
| `/LimitRange` | `limits` |
| `rbac.authorization.k8s.io/Role`, `…/ClusterRole` | `permission-matrix` (c), `rules`, `aggregation` (c, ClusterRole), `bound-by` |
| `rbac.authorization.k8s.io/RoleBinding`, `…/ClusterRoleBinding` | `role-reference`, `subjects`, `granted-rules` |
| `admissionregistration.k8s.io/ValidatingAdmissionPolicy`, `…/MutatingAdmissionPolicy` | `policy`, `match-constraints`, `match-conditions` (c), `variables` (c), `validations` (validating), `audit-annotations` (c, validating), `mutations` (mutating), `bindings`, `status` (c) |
| `admissionregistration.k8s.io/ValidatingAdmissionPolicyBinding`, `…/MutatingAdmissionPolicyBinding` | `binding`, `parameters` (c), `match-resources` |
| `admissionregistration.k8s.io/ValidatingWebhookConfiguration`, `…/MutatingWebhookConfiguration` | `webhooks` |
| `apiextensions.k8s.io/CustomResourceDefinition` | `definition`, `conditions` (c), `versions`, `instances`, `schema` |

Panels of the integration modules (while the module is on):

| Kind | Section ids |
|---|---|
| `gateway.networking.k8s.io/GatewayClass` | `class`, `supported-features` (c), `gateways` |
| `gateway.networking.k8s.io/Gateway`, `HTTPRoute`, `GRPCRoute`, `TLSRoute`, `TCPRoute`, `UDPRoute` | `overview` |
| `gateway.networking.k8s.io/ReferenceGrant` | `grant`, `used-by` |
| `argoproj.io/Application` | `status`, `last-operation` (c), `source`, `destination`, `managed-resources`, `sync-history` |
| `argoproj.io/ApplicationSet` | `status`, `generated-applications`, `generators`, `template`, `conditions` |
| `argoproj.io/AppProject` | `summary`, `applications`, `source-repositories`, `destinations`, `resource-kinds`, `sync-windows`, `roles`, `orphaned-resources` |
| `argoproj.io/Workflow` | `summary`, `parameters`, `steps`, `conditions` (c), `spec` |
| `argoproj.io/CronWorkflow` | `schedule`, `status`, `conditions` (c), `workflows`, `workflow-spec` |
| `argoproj.io/WorkflowTemplate`, `…/ClusterWorkflowTemplate` | `template`, `parameters`, `templates`, `workflows` |
| `monitoring.coreos.com/ServiceMonitor`, `…/PodMonitor` | `selects`, `selected-by`, `targets` |
| `monitoring.coreos.com/Probe`, `…/ScrapeConfig` | `overview`, `selected-by`, `targets` |
| `monitoring.coreos.com/Prometheus` | `overview`, `selects`, `targets` (c), `alerting` (c), `conditions` (c) |
| `monitoring.coreos.com/Alertmanager` | `overview`, `configuration`, `routing`, `alerts`, `silences`, `conditions` (c) |
| `monitoring.coreos.com/AlertmanagerConfig` | `applies`, `route`, `receivers`, `inhibit` (c), `time-intervals` (c) |
| `monitoring.coreos.com/PrometheusRule` | `rules`, `selected-by` |

The frontend wraps each section in a `CoreSection(id, …)`
(`lib/panels/panel.dart`); the backend keeps the same list
(`coreSections`, `internal/plugins/sections.go`) for `plugin validate`.
Change all three together.

The vocabulary grows by adding blocks or fields (see
[Compatibility](#compatibility)); a plugin that uses one sets
`minAppVersion`, and an older app says it needs a newer k8sman.

## 5. CEL environment v1

Built on [cel-go](https://github.com/google/cel-go) with:

- the standard library and macros (`has`, `all`, `exists`, `exists_one`,
  `map`, `filter`, `size`, `matches`, conversions, timestamp and duration
  arithmetic and accessors);
- `cel.OptionalTypes()` (`a.?b`, `m[?"k"]`, `.orValue()`, `.or()`,
  `.hasValue()`, `.value()`, `optional.of/none`);
- `ext.Strings()` (`lowerAscii`, `split`, `join`, `replace`, `trim`, …) and
  `ext.Sets()`;
- the Kubernetes libraries from `k8s.io/apiserver/pkg/cel/library`: Lists
  (`sum`, `min`, `max`, `isSorted`, `indexOf`), Regex (`find`, `findAll`),
  URLs (`url`, `isURL`, `getHost`, …), Quantity (`quantity`, `isQuantity`,
  `asApproximateFloat`, `compareTo`, `add`, …), IP, CIDR, Format and Semver;
- `cel.DefaultUTCTimeZone(true)` and `cel.CrossTypeNumericComparisons(true)`
  (so `1 < 1.5` type-checks).

Unlike Kubernetes, `HomogeneousAggregateLiterals` is **off**, so patch bodies
such as `{"spec": {"suspend": true, "replicas": 3}}` work. Branches of `?:`
must still have one type; use `dyn()` to mix (as in the Karpenter column).

### Variables

| Variable | Type | Columns | Alerts | Panels | Actions | `related`/`metrics` exprs |
|---|---|---|---|---|---|---|
| `object` | `map(string, dyn)` | ✓ | ✓ | ✓ | ✓ | ✓ |
| `variables` | `map(string, dyn)`, lazy | ✓¹ | ✓¹ | ✓ | ✓ | ✓¹ |
| `now` | `timestamp` | ✓ | ✓ | ✓ | ✓ | |
| `context` | `string`: kube context name | ✓ | ✓ | ✓ | ✓ | ✓ |
| `ns` | `string`: the object's namespace, `""` if cluster-scoped (not `namespace`: that is a reserved word in CEL and can't name a variable) | ✓ | ✓ | ✓ | ✓ | ✓ |
| `related` | `map(string, dyn)` | | | ✓ | ✓ | |
| `metrics` | `map(string, list(dyn))` | | | ✓ | | |
| `subresources` | `map(string, dyn)`, since 0.2.22 | | | ✓ | | |
| `item` | `dyn` (a map for a related filter) | | | `table` columns: the row | | a related `filter`: the candidate |
| `row` | `dyn` | | | `table` columns | | |
| `input` | `map(string, dyn)` | | | | patch `body`, `validate` | |
| `rateWindow` | `string`, since 0.2.26: the rate window for the chart's step (`"2m"` for 1h) | | | `chart` series `query` only | | |

`item` is the element being evaluated, in table columns and related filters
alike. `row` is its **deprecated** alias in table columns: it works for all of
v1 and `plugin validate` warns about it. `input` is what the user entered in
an action's form and stays as is (final); so does `ns`.

¹ Only variables that don't (directly or through other variables) reference
`related` or `metrics`. The loader checks this from the compiled ASTs and
reports it with the file and line.

`related.<name>` is an object for `name` relations, present only when found
(test with `has(related.x)` or `related.?x`), and a list (possibly empty) for
`owner` and `selector` relations. `now` is fixed for one evaluation pass, so
all rows of a table see the same instant. Objects are as served by the API,
minus `managedFields`; Secrets have every `data` and `stringData` value
replaced with `""`.

### Functions

| Function | Returns | Notes |
|---|---|---|
| `ref(obj dyn)` | Ref | link to an object (group and kind from `apiVersion`/`kind`) |
| `ref(group, kind, name string)` | Ref | in `namespace`; ignored for cluster-scoped kinds |
| `ref(group, kind, namespace, name string)` | Ref | |
| `condition(obj dyn, type string)` | `optional(dyn)` | the entry of `obj.status.conditions` with that `type` |
| `conditionTrue(obj dyn, type string)` | bool | that condition exists with `status == "True"` |
| `age(t)` | duration | `now - t`; `t` a timestamp or RFC3339 string |
| `until(t)` | duration | `t - now` |
| `humanDuration(d duration)` | string | kubectl style: `45s`, `3h12m`, `29d`, `1y20d`; negative gets `-` |
| `promQuote(s string)` | string | `s` as an escaped PromQL string literal, for `metrics` queries |
| `l.sort()` | list | `l` in order (strings, numbers, booleans or timestamps); added in Milestone 2 |
| `l.flatten()` | list | the lists in `l` joined into one (one level; other elements kept) |
| `l.distinct()` | list | each value of `l` once, in first-seen order |

CEL durations have no day unit: write `duration("336h")`, not `"14d"`.

**Contract.** The vocabulary and this environment are the public API of
`k8sman.dev/v1` ([Compatibility](#compatibility)). Adding blocks, fields,
variables, functions or libraries is compatible; removing or changing them
is not, and would need `v2` (the app would keep loading `v1`). Library
versions are pinned in the app, not taken from the cluster.

**A future `logic:` field.** A later optional `logic:` (some richer
evaluator) would be a new kind-level field gated by `minAppVersion` and its
own permission. Its outputs would appear to CEL as one more variable (e.g.
`logic.<name>`), so the vocabulary and everything above stay as they are and
v1 plugins don't change. Nothing in v1 reserves more than the field name.

## 6. Data sources and permissions

**Related objects** are declared per kind, never fetched by plugin code:

| Field | Type | Notes |
|---|---|---|
| `kind` | kind key | must be in `permissions.read` (a `"*"` kind entry needs `"*"` there: it reads every object you inspect) |
| `name` | **CEL** string | one object by name |
| `owner` | bool | objects whose `ownerReferences` include this object's uid |
| `selector` | **CEL** | a `matchLabels` map or a `LabelSelector` object |
| `namespace` | **CEL** string | default `ns` (the object's namespace); `""` = every namespace; ignored for cluster-scoped kinds |
| `when` | **CEL** bool | skip the lookup |
| `filter` | **CEL** bool, sees `item` | keep the candidates for which it is true, before the cap; alone: every object of the kind in the namespace |
| `limit` | int | list relations: how many objects to keep (default 200, at most 2,000) |

At most one of `name`, `owner` and `selector`, and at least one of them or
`filter`. All are served from `kcache`: `name` reads the namespace's
stream, `selector` uses a label-selector key (which rides a warm broader
stream when there is one), `owner` filters the namespace's stream by uid,
and `filter` alone reads the namespace's stream; `filter` then runs on what
they found, and a list keeps `limit` objects (default 200).
While a panel is open its related streams stay subscribed, so a change to
the Secret re-renders the Certificate panel. A related kind the cluster
doesn't serve gives an empty result and a note in the panel.

**Metrics** (panels only, needs `permissions.prometheus: true` and the
Prometheus module on): `metrics: {name: {query: CEL string, instance?:
string}}`. Instant queries through the existing `/api/prom/query` code,
cached for 15 s per query string. `metrics.<name>` is a list of
`{labels: map, value: double}`, empty when Prometheus isn't there (with a
note in the section).

```yaml
    metrics:
      expiry:
        query: '"certmanager_certificate_expiration_timestamp_seconds{namespace=" + promQuote(ns) + ", name=" + promQuote(object.metadata.name) + "}"'
```

**Subresources** (panels only, since 0.2.22): `subresources: {name:
{name: subresource, group?, version?, when?: CEL bool}}`, a GET of the
object's subresource with the user's credentials, each in
`permissions.readSubresources`. `subresources.<name>` is the JSON answer,
absent (with a note) when the call fails or takes too long (a few seconds
for a render's calls together); answers and errors are cached for 10 s per
path. See [Subresource data](#subresource-data).

**History** (`chart` blocks, since 0.2.26, needs `permissions.prometheus`):
range queries through the Prometheus module (`prom.QueryRangeAt`, the
limits of `/api/prom/query_range`), asked for by the UI with
`GET /api/plugins/chart?<resource>&name&plugin&chart=<ref>&range=<s>&end=<unix>`
when a chart is on screen. The host evaluates the series' queries for the
object (with `rateWindow`) and answers `{series: [{name, style, points}],
start, end, step, notes}`; at most 10 series, cached 15 s per query and
window (windows end on a step). See [History charts](#history-charts).

**Permissions** in `plugin.yaml`:

| Field | Type | Grants |
|---|---|---|
| `read` | list of kind keys | the plugin's own kinds and related kinds |
| `patch` | list of kind keys | patch actions on these kinds |
| `commands` | list of string | executables shell actions may run |
| `prometheus` | bool | PromQL queries |
| `subresources` | list of `group/Kind/subresource` | subresource actions calling these (since 0.2.20; never the denied subresources, nor on Secrets or ServiceAccounts) |
| `create` | list of kind keys | create actions creating these (since 0.2.20; never Secrets, ServiceAccounts, RBAC or admission kinds) |
| `readSubresources` | list of `group/Kind/subresource` | a kind's `subresources` GETting these, for panels (since 0.2.22; the same subresources and kinds are denied as for `subresources`) |

The loader checks both ways: anything used must be declared (load error),
anything declared but unused is a warning. Declared rather than inferred so
that a permission change is visible in review and triggers re-consent.

RBAC is enforced by the API server with the user's credentials as usual. A
forbidden list shows "not allowed to list Secrets in `cert-manager`" in the
section that needed it; the rest of the panel renders. Plugin actions go through `POST /api/actions/{action}` (so
`handleAction`'s read-only check, availability check and dry-run apply) and
the UI's `runResourceAction`/`confirmAction`. On read-only contexts every
plugin action, shell, patch, subresource or create, dangerous or not, is hidden and refused by
the backend (question 3, §12).

## 7. Lifecycle

1. **Discovery.** At backend start, in a goroutine (the backend doesn't wait
   for it before `K8SMAN_LISTENING`), list the installed plugins folder and
   dev folders (`--plugin-dev <dir>`, repeatable, plus `devPlugins` in
   `settings.json`). Skip plugins in `disabledPlugins` or without matching
   consent (`pluginConsent: {id: permissionsHash}`).
2. **Load.** Parse `plugin.yaml` strictly (yaml.v3 nodes, so every value
   keeps its line and column), check structure and permissions, index
   contributions by kind. No CEL is compiled.
3. **Activate**, per (plugin, kind), on first use: a table, panel, action
   list or overview poll for that kind on a cluster that serves it. Compile
   every expression of that kind entry, type-check against §5, estimate
   cost, resolve kinds to resources through discovery. Activation is atomic
   per kind entry: one compile error disables that entry and the error shows
   in its panel and on the Plugins page; the plugin's other kinds still work.
4. **Hot reload** (dev plugins only). fsnotify on the folder, debounced
   150 ms. Dev plugins compile eagerly so errors appear on save. A good
   reload swaps the plugin atomically and bumps a generation number; the UI
   (`WS /api/plugins/events`) refetches table columns and panel streams. A
   bad reload keeps the previous version running and shows the errors.
5. **Errors.** Every error carries `file:line:col`, mapped from the CEL
   position into the YAML (block scalars included). Evaluation errors show
   in their cell (`columnErrors`, as for jq), field or section; they never
   fail the table, the panel, or the overview.

## 8. Performance design and budgets

Where the work happens:

- **Columns** are `columns.Column`s with a `cel` field instead of `query`,
  evaluated by the same `tableBuilder`, cached by the same row memo
  (UID, resourceVersion, column set). CEL doesn't write to its input, so a
  CEL-only row skips `columns.PrivateCopy`. Columns that reference `now` are
  found at compile time and re-evaluated on a 30 s tick, as the usage
  columns are on theirs; most expiry columns use `type: until` and don't.
- **Panels** are rendered in the backend into a tree of resolved blocks
  (plain JSON) and streamed over `WS /api/plugins/panel`. A new frame is sent
  only when the tree's hash changes. Panels using `now` re-render every
  30 s. The UI maps blocks to existing widgets; there is no plugin code on
  the render path.
- **Alerts** run inside the overview's `OverviewLists.Go`, over the same
  `kcache` lists the overview already uses.

Limits per evaluation (cel-go `CostLimit` plus `ContextEval` with
`InterruptCheckFrequency`):

| Contribution | Cost limit | Timeout |
|---|---|---|
| Column cell | 100,000 | 10 ms |
| Alert `when` + `message`, per object | 100,000 | 10 ms |
| Panel expression | 1,000,000 | — |
| Whole panel render | 5,000,000 | 250 ms |
| Action `when` / body / validate | 1,000,000 | 50 ms |
| All alerts of one plugin, per overview poll | — | 500 ms |

A contribution that hits a limit 5 times in a minute is suspended for 5
minutes ("suspended: too slow", with Resume on the Plugins page). Dev
plugins are never suspended; they show the error instead.

Targets (M1 Pro, release build; checked by benchmarks):

| | Target |
|---|---|
| Read and validate one manifest | ≤ 2 ms (20 plugins ≤ 20 ms, off the start-up path) |
| Compile one kind entry (≈30 expressions) | ≤ 15 ms, once |
| Simple column cell (field select, `?:`) | ≤ 2 µs; ≤ 1.2× a jq column doing the same |
| 1,500-row snapshot with 3 plugin columns, memo cold / warm | + ≤ 10 ms / + 0 ms over `BenchmarkTableSnapshot` |
| Panel render, related data warm | ≤ 5 ms p95 |
| Overview poll with 5 typical plugins | + ≤ 5 ms p50 |
| Memory per active plugin (compiled programs) | ≤ 2 MiB, plus whatever watch streams its related kinds keep warm |
| Backend binary growth (cel-go + k8s libraries) | ≤ 6 MB |

The Plugins settings page shows, per plugin: load and compile time, active
kinds, evaluations, p50/p95/max per contribution type, cost-limit hits,
timeouts and errors (`GET /api/plugins`).

## 9. Authoring workflow

1. Start from `k8sman plugin new cert-manager` (a skeleton with the schema
   comment and one fixture), or copy one from the plugins repo.
2. Run the app with `--plugin-dev ./cert-manager`, or **Plugins… → Load
   unpacked plugin…**. Edit and save; tables and panels update in place.
   Errors appear inline, e.g.
   `plugin.yaml:42:21: undeclared reference to 'objet'`, with the line and a
   caret.
3. The schema (`schema/plugin.v1.json` in the plugins repo, generated from
   the Go manifest types; a test fails when it is stale) gives completion
   and hover docs in VS Code and other YAML language server editors. It
   cannot check CEL; `k8sman plugin validate` does.
4. Add fixtures: each `fixtures/*.yaml` is multi-document YAML, the first
   document the subject and the rest the cluster the related lookups see.
   `fixtures/test.yaml` sets `now`, `context` and `readOnly`. Capture real
   objects with **Copy YAML** or `kubectl get -o yaml`.
5. `k8sman plugin test [--update]` renders every fixture and compares with
   `fixtures/__snapshots__/<fixture>.yaml`: the row cells, the resolved panel
   tree, the actions offered with their expanded argv or patch body, and the
   alerts raised. Snapshots are text, so diffs review well.

The commands are subcommands of the backend binary (`k8sman-server plugin
validate|test|render|new|import-k9s`), so they run headless in CI on Linux.
Homebrew and the Linux packages link it as `k8sman`.

## 10. Distribution and trust

- **Repo.** `matty234/k8sman-plugins`: `plugins/<id>/` folders,
  `schema/`, and CI that runs `validate` and `test` against the latest and
  the oldest supported app release. Changes need maintainer review
  (CODEOWNERS); a PR that changes `permissions` is labelled for closer
  review.
- **Index.** On merge, CI packs each plugin (tar.gz; only `.yaml`, `.md`,
  `.png`, `.svg`; ≤ 1 MiB) and writes `index.json`: `{generatedAt, expires,
  plugins: [{id, name, version, description, kinds, permissions,
  minAppVersion, url, sha256, size}], revoked: [id@version]}`. The exact
  bytes are signed with ed25519 (`index.json.sig`), with a key separate from
  the Sparkle key. `expires` is 30 days ahead and CI re-signs weekly, so an
  old index can't be replayed forever.
- **Tooling** (`k8sman-server plugin …`, used by that repo's CI):
  `keygen <file>` writes a new ed25519 private key (mode 0600, never
  overwrites) and prints the public key; `pack <dir> -o <out>` validates and
  writes a deterministic `<id>-<version>.tar.gz` (sorted, zero times,
  fixtures left out; symlinks and other files are errors); `index <root> -o
  <out> [--base-url URL] [--revoked FILE] [--previous index.json]` packs
  every `<root>/*/plugin.yaml` into `<out>/packages/`, copies `icon.png` and
  `README.md` to `icons/` and `readme/`, and writes `index.json` (URLs
  relative to it unless `--base-url`), signed into `index.json.sig` when
  `K8SMAN_PLUGIN_INDEX_KEY` (the base64 private key) is set. The index lists
  each plugin's current version; with `--previous`, older versions stay only
  while their package file is still in `<out>/packages/`. `verify-index
  <dir> --key <base64 public key>` checks the signature, expiry and every
  package's sha256 and size. The index is published at
  `https://matty234.github.io/k8sman-plugins/index.json`.
- **Install.** The backend fetches and verifies the index (public key built
  in), downloads the tarball, checks its sha256 against the signed index,
  extracts to a staging folder (rejecting absolute paths, `..` and links),
  validates, and asks for consent. On consent it renames the folder into
  place and stores the permissions hash.
- **Consent** reads like a browser extension's: "Reads Certificates,
  CertificateRequests, Issuers, ClusterIssuers and Secrets (names and keys
  only). Runs on this computer: `cmctl`. Changes: nothing." The Karpenter one
  adds "Changes: NodePools (with your confirmation)".
- **Updates** are checked when Settings ▸ Integrations opens and daily while any
  plugin is installed. Same permissions: install on click (or
  automatically, if turned on). New permissions: ask again. Revoked
  versions are disabled on the next check. The app shows the count on
  Settings ▸ Integrations (and its Installed tab) and a dismissible "Updates for 2
  plugins" notice.
- **Suggestions.** Integrations ▸ Marketplace leads with "Suggested for this cluster": plugins
  the current cluster has kinds for ("This cluster has Cluster, Backup and
  Pooler (postgresql.cnpg.io)") that are compatible and not installed,
  built in or unpacked (External Secrets, cert-manager and Kyverno, bundled
  up to 0.2.16, are directory plugins now and suggested like any other). On connecting to a context with new suggestions the
  app shows one quiet notice ("3 plugins match what's installed on this
  cluster"); nothing installs without the usual consent.
- **Unsigned plugins** load only in dev mode, carry an "Unpacked" badge, and
  are never updated.

A plugin can't open connections, read files, or reach the cluster except
through its declared reads and the action path. Its two real powers are
patches (confirmed each time) and local commands (consented at install,
confirmed on each run with the full argv shown).

## 11. Mapping onto the existing code

Plugins are not modules, but the plugin host is: one built-in module,
`plugins`, that can be turned off in Integrations like any other, which
turns every plugin off. (As built, it turns off the user's own plugins;
bundled ones have a switch each: see [Bundled plugins](#bundled-plugins).)

**Backend**

| Where | What |
|---|---|
| `internal/plugins/manifest.go` | v1 types, strict decode with positions |
| `internal/plugins/load.go`, `devwatch.go` | discovery, dev folders, fsnotify |
| `internal/plugins/celenv.go` | the §5 environment and functions |
| `internal/plugins/compile.go` | per-kind activation, reference checks, cost estimates |
| `internal/plugins/eval.go`, `stats.go` | limits, suspension, timings |
| `internal/plugins/related.go`, `metrics.go` | lookups through `kcache` and `internal/prom` |
| `internal/plugins/render.go` | panel block trees |
| `internal/plugins/actions.go`, `shell.go` | patch bodies, k9s-style argv expansion |
| `internal/plugins/index.go` | index, signatures, install, consent |
| `internal/plugins/fixtures.go` | fixtures and snapshots for `plugin test` |
| `internal/server/plugins.go` | the `plugins` Module: routes (`/api/plugins`, `/api/plugins/panel`, `/api/plugins/events`, install/dev endpoints), `OverviewSource` (alerts), `ActionSource` (actions named `plugin.<id>.<action>`) |
| `internal/server/localshell.go` | `/api/local-shell?plugin=&action=&…`: the backend builds the argv from the loaded plugin, so the UI can't send a command |
| `internal/columns` | `Column.CEL`, `Column.Plugin`; the `Evaluator` takes CEL programs through a small interface (no import cycle); `until` type |
| `internal/server/server.go` | default columns = `columns.Defaults` + plugin columns, with replace-by-name and `hideColumns` |
| `internal/settings` | `disabledPlugins`, `devPlugins`, `pluginConsent` |
| `cmd/k8sman-server` | `--plugin-dev`, `plugin` subcommands |

**Frontend**

| Where | What |
|---|---|
| `lib/plugins/plugin_api.dart` | models and API calls |
| `lib/plugins/blocks.dart` | block JSON → widgets from `ui/widgets/common.dart` |
| `lib/plugins/plugin_panel.dart` | a `ResourcePanel` that subscribes to the panel stream (keyed by uid, per PANELS.md) and supplies `actions(ctx)` |
| `lib/plugins/plugins_dialog.dart` | installed and dev plugins, errors, timings, enable/disable, Load unpacked |
| `lib/plugins/plugin_browser.dart` | index browser and consent |
| `lib/modules/plugins_module.dart` | the `plugins` AppModule |
| `lib/panels/registry.dart` (shared) | `panelFor` composes a plugin panel with the built-in or fallback one |
| `lib/ui/resource_table.dart` (shared) | `until` cells |
| terminal dock (shared) | a tab for a plugin command |

Reused unchanged: `kcache` (streams, memo), the row memo and
`columnErrors`, `OverviewLists`, the actions endpoint and its read-only
guard, `confirmAction`, the local shell's kubeconfig handling, the widgets
in `common.dart`, the Integrations switch, and the ed25519 tooling from
the Sparkle feed.

### Milestones

1. **MVP.** Manifest, loader and lazy activation; the CEL environment
   without `related` and `metrics`; columns; panels (all blocks, object
   data only); shell actions in the dock with k9s variables; dev mode with
   hot reload and inline errors; the Plugins dialog with timings. Plugins
   load only in dev mode. The table benchmark gains a plugin-column case.
2. **Data and tooling.** Related objects; patch actions with inputs;
   alerts; PromQL; the JSON Schema; fixtures, `plugin test`/`validate`/
   `render`/`new`; `import-k9s`.
3. **Distribution.** The plugins repo with CI and the first plugins
   (cert-manager, Karpenter, external-secrets); the signed index; the
   browser, consent, updates and revocation.

## 12. Open questions

Answered by the owner for Milestone 1 (the questions are kept below):

1. **Install location:** follow the settings directory
   (`~/.config/k8sman/plugins`), not `os.UserConfigDir()`.
2. **Related data in columns and alerts:** out of scope for Milestone 1
   (related data itself is Milestone 2).
3. **Shell actions on read-only contexts:** hide (and refuse) all plugin
   shell actions there, dangerous or not.
4. **Kubernetes CEL libraries:** implementer's call; prefer copying if the
   import is large. Copied (see §13).
5. **Panel transport:** implementer's call, simplest is fine. HTTP per object
   version (see §13).
6. **CLI:** `k8sman-server plugin …` subcommands; Milestone 1 has
   `plugin validate <dir>`, the rest is Milestone 2.
7. **Navigation:** yes: plugins may add a sidebar section (`NavGroup`) and
   kind icons in v1, icons by name from the fixed list or the plugin's
   `icon.png`.
8. **Certificate details:** out of scope.
9. **Whole pages:** out of scope.

1. **Install location.** Using `os.UserConfigDir()` puts plugins in
   Application Support on macOS while settings live in `~/.config/k8sman`.
   Should plugins follow settings instead, for consistency?
2. **Related data in columns and alerts.** v1 keeps them object-only, which
   keeps tables cheap. "Number of failing child objects" is a common ask;
   a later version could allow owner/selector relations in columns with a
   per-table budget.
3. **Non-dangerous shell actions on read-only contexts.** They run with the
   user's credentials, as local shells do. Should read-only contexts hide
   all plugin shell actions instead?
4. **Kubernetes CEL libraries.** Importing
   `k8s.io/apiserver/pkg/cel/library` pulls in part of the apiserver module.
   If it costs more than the size budget, copy the libraries we use
   (Apache-2.0) instead.
5. **Panel transport.** A WebSocket per open panel is simplest. If several
   inspectors (or the editor) are open at once, one multiplexed stream may
   be better.
6. **CLI name.** `k8sman-server plugin …` linked as `k8sman`, or a separate
   small `k8sman-plugin` binary for CI?
7. **Navigation.** Plugins can't add sidebar sections or kind icons in v1;
   their kinds appear under Custom Resources. `NavGroup` and `kindIcons`
   already exist and would be cheap to expose.
8. **Certificate details.** Without Secret values, plugins can't show what
   is actually in `tls.crt`. A host-side `x509` helper that parses a
   Secret's certificate (never exposing the bytes) could be added later
   under its own permission.
9. **Whole pages** stay out of v1 as decided. If asked for, a filtered
   object list built from the same vocabulary would cover most cases.

## 13. As built

### Milestone 1

**Where.** Backend: `internal/plugins` (`decode.go` and `exprpos.go`
strict YAML with positions, `manifest.go`, `icons.go`, `celenv.go`,
`compile.go`, `eval.go`, `shell.go`, `stats.go`, `host.go` for loading, dev
folders, fsnotify and lookups, `k8scel/` the copied Kubernetes libraries),
`internal/server/plugins.go` (the `plugins` module and its routes),
`internal/server/localshell.go` (plugin actions), `columns.Column`
(`Plugin`, `Program`, `Rev`, `Description`) and `settings.PluginSettings`.
Frontend: `lib/plugins/` (`plugin_api.dart`, `plugin_host.dart`,
`blocks.dart`, `plugin_panel.dart`, `plugins_settings.dart`,
`plugin_icons.dart`) and `lib/modules/plugins_module.dart`.

**Loading and settings.**

- Plugins load only in developer mode: Settings ▸ Integrations ▸ Installed
  ▸ Developer ▸ Developer mode, or `--plugin-dev <dir>` (repeatable; turns dev mode on).
  A dev folder is a plugin folder or a folder of them. In dev mode the
  installed folder (`~/.config/k8sman/plugins/*`) loads too. There is no
  install, index or signing yet; every plugin is "Unpacked".
- settings.json keeps them under one key, `plugins: {devMode, devFolders,
  disabled, consent}`, instead of `devPlugins`, `disabledPlugins` and
  `pluginConsent`.
- Discovery runs in a goroutine at start. Dev plugins compile every kind at
  load, so errors show on save; plugins from the installed folder compile a
  kind entry on first use. A kind entry is *active* where the current
  cluster serves its kind (shown on the Plugins page); contributions only
  ever apply to served kinds. A kind's `version` pin applies the entry only
  when the table reads that version.
- Fields of v1 that Milestone 1 doesn't build (`related`, `metrics`,
  `alerts`, patch actions and `inputs`, `permissions.patch` and
  `.prometheus`, `background`) are a warning and ignored, not an error, so
  a manifest written for the full v1 still loads. An expression that uses
  `related` fails to compile (undeclared reference). Milestone 2 builds
  them all; none warns any more.
- Unknown fields, wrong types, bad ids, icons, block fields and column
  types are errors at their `file:line:col`. CEL errors are mapped from the
  expression into the file, through quoting and block scalars.
- Hot reload: fsnotify on each plugin folder and on the folders of plugins,
  debounced 150 ms. A good load replaces the plugin and bumps a generation;
  a bad one keeps the previous version running, with the new errors shown.
  Open tables resubscribe (a fresh snapshot with the new columns) when a
  change alters their columns; the UI refetches panels and the plugin list
  on `WS /api/plugins/events`.

**CEL.**

- cel-go v0.27.0, with the standard library, optional types,
  `ext.Strings`, `ext.Sets`, UTC default time zone and cross-type numeric
  comparisons; homogeneous aggregate literals off.
- The Kubernetes Lists, Regex, URLs and Quantity libraries are copied from
  `k8s.io/apiserver` v0.33.3 into `internal/plugins/k8scel` (Apache-2.0,
  attribution in `doc.go` and each file). IP, CIDR, Format and Semver are
  not included yet. Importing the apiserver package instead would have
  pulled in most of its module.
- `namespace` is a reserved word in CEL (cel-go refuses it as a variable),
  so the object's namespace is **`ns`**; `ref(group, kind, name)` uses it.
- `variables` is not a map: each variable is declared as
  `variables.<name>` with the type its expression checks to, compiled in
  dependency order, and evaluated lazily at most once per evaluation. So
  `variables.notAfter.value()` type-checks like the expression it names (a
  `map(string, dyn)` made `timestamp(variables.x.value())` fail at run
  time). `variables.?x` and `has(variables.x)` aren't available (every
  variable is declared); an unknown name is an error at its position, a
  cycle an error naming the path.
- `age(t)`, `until(t)` and `ref(group, kind, name)` are macros for
  functions that take `now` / `ns`, so functions stay pure and a use of
  `now` is visible in the AST.
- Results are plain JSON: an empty optional is null, timestamps RFC3339,
  durations seconds, quantities and URLs strings. A Ref is
  `{group, kind, namespace, name}`.
- Secrets: plugins see `data` and `stringData` keys with `""` values, and
  no `last-applied-configuration` annotation.

**Columns.**

- `columns.Column` gains `Plugin` (the plugin id, serialised), `Program`
  (an interface the plugin package implements, so no import cycle) and
  `Rev`. The table builder's row-memo tag includes plugin revisions; a row
  without jq columns skips `PrivateCopy` (CEL doesn't write to its input).
- A column reading `now` puts a 30 s bucket in its memo key: it is
  re-evaluated on the next snapshot or event after the bucket turns, not on
  a timer. `type: until` columns don't need `now` and count down in the UI.
- Cells are bounded by the cost limit (100,000) only; there is no 10 ms
  per-cell timeout, since a timer per cell would cost more than the cell.
- A saved column set (an override or a view) keeps plugin columns by
  plugin and name; if the plugin isn't loaded the cell says so.
- Measured on an M1 Pro (`go test ./internal/server -bench
  TableSnapshot`), 1,500 pods: defaults 36.0 ms cold / 0.48 ms warm; three
  jq columns 45.3 / 0.49 ms; three plugin columns 41.4 / 0.50 ms. Plugin
  columns: +5.4 ms cold (budget 10), +0 warm, about 1.2 µs per cell, and
  cheaper than jq doing the same. The bundled cert-manager plugin loads in about
  1.3 ms and compiles (4 kinds, about 45 expressions) in about 9 ms.

**Panels.**

- Transport (question 5): plain HTTP, `GET /api/plugins/panel` for the
  object, refetched when its resourceVersion or the plugin generation
  changes; the backend reads the object from the inspector's warm watch
  (or its namespace's) before falling back to a GET.
- Placement: after the kind's own sections and before Owns and Metadata,
  for compiled-in and generic panels alike (the generic summary isn't
  replaced). `collapsed: true` sections start collapsed. Several plugins:
  plugin id order.
- Budgets as designed: 1,000,000 per expression, 5,000,000 and 250 ms per
  render.

**Shell actions.**

- Shell actions only (patch is Milestone 2). They appear in the inspector
  header (and in row menus once the inspector has loaded them for that
  object); not in the palette yet. `shortcut` is read but not bound yet
  (both are in Milestone 2).
- Hidden and refused on read-only contexts, dangerous or not (question 3).
  `dangerous` styles the confirmation; `confirm: false` is ignored with a
  warning: every run is confirmed, showing the full argv.
- First-use consent per plugin, stored as a hash of its permissions
  (re-asked when they change); also Allow… / Revoke in the Plugins
  settings.
- `GET /api/local-shell?plugin=&action=&group=&version=&resource=&namespace=&name=`:
  the backend re-checks the module, read-only, consent and the action's
  `when` on every run, expands the k9s variables (including `$COL-<NAME>`
  from the object's table row), looks the command up on the PATH and runs
  it without a shell in the dock, with `K8SMAN_<NAME>` exported. The dock
  tab's Restart doesn't re-run it (each run is confirmed).

**Navigation (question 7).** New top-level `nav: {title, kinds?}`
(a sidebar section; `kinds` defaults to the plugin's kinds in file order).
Integration sections list after the core ones, alphabetically by title; the
user can reorder them in Settings ▸ Sidebar. `after` is deprecated and
ignored (still accepted; validate warns)
and per-kind `icon` (a name from the icon list, or `icon.png`). The icon
list is 62 Material names, in `internal/plugins/icons.go` and
`lib/plugins/plugin_icons.dart`.

**Not built in Milestone 1** (per the milestones): related objects,
metrics, alerts, patch actions and inputs, the JSON Schema, fixtures and
`plugin test`/`render`/`new`/`import-k9s`, distribution (index, signing,
install, updates), suspension after repeated limit hits (dev plugins are
never suspended in the design either), and the palette entries.

**Size.** The backend grows by 5.1 MiB (68.3 → 73.7 MB, stripped,
darwin/arm64), within the 6 MB budget; most of it is cel-go and its ANTLR
runtime.

### Milestone 2

**Where.** Backend, `internal/plugins`: `related.go` (the `Lookup`
interface, related objects and metrics), `actions.go` (input checks and
patch bodies), `alerts.go`, `fixtures.go` (`plugin test` and `render`),
`schema.go` (the JSON Schema), `scaffold.go` (`plugin new`) and `k9s.go`
(`import-k9s`). `internal/server/plugins_data.go`: the lookup over `kcache`
and the Prometheus module, the plugins module as `ActionSource` (patch
actions) and `OverviewSource` (alerts), and `POST /api/plugins/run`
(background shell actions). The schema is checked in as
[`schema/plugin.v1.json`](../schema/plugin.v1.json). Frontend:
`lib/plugins/plugin_actions.dart` (consent, the input form, the dry-run
preview, background runs); `plugin_panel.dart` gains notes and refresh;
plugin actions are in the palette (`ui/palette/palette_sources.dart`) and
bound to their shortcuts in the table (`ui/resource_table.dart`).

**Related objects and metrics.**

- Served by `kcache.List`, which starts a stream (one LIST) or reads a warm
  one and keeps it warm for its idle period (90 s), rather than subscribing
  while the panel is open. Instead of a push when a related object changes,
  the panel response carries `refresh` (5 s with related objects, 15 s with
  metrics, 30 s with `now`) and the UI fetches again while the panel is
  open; renders after the first come from memory.
- A `name` relation is a `metadata.name=` field-selector key, which rides a
  warm stream of the namespace when there is one; `owner` lists the
  namespace (cluster-wide for a cluster-scoped subject without
  `namespace`) and filters by uid; `selector` is a label-selector key.
  Lists are sorted by namespace and name and capped at 200 (with a note).
  An empty selector reads nothing rather than everything.
- Only the relations and metrics that panel (or action) expressions name
  are looked up; the names come from the parsed ASTs, through variables. A
  use of the whole map (`related` passed to a function) looks up all of them.
- Lookups run first, with their own budget (250 ms of CEL for their
  expressions, 5 s for the lookups); the 250 ms render budget starts after
  them.
- Question 2 (related data in columns and alerts) is unchanged: columns
  and alerts see the object only, as §5 has it. `related` or `metrics` in a
  column or alert, also through a variable, is a load error at the
  expression ("related isn't available in columns (only in panels and
  actions); a variable it reads uses related"). Lookup expressions and
  metric queries can't read `now`, `related` or `metrics` either.
- Action expressions (`when`, input `default` and `validate`, `body`) may
  read `related`, as §5 has it (not `metrics`). The panel endpoint looks up
  the relations they name when it lists actions.
- What couldn't be read is a `notes` line above the plugin's sections ("X
  aren't served by this cluster", "not allowed to list secrets in demo",
  "Prometheus isn't available: metrics are empty").
- Metrics use the Prometheus module's `QueryVectorAt` (the default instance
  or `instance`, an id or name) and need the module on; answers and errors
  are cached 15 s per context, instance and query.

**Patch actions.**

- The plugins module is an `ActionSource`: each patch action is
  `plugin.<id>.<action>` with the target `kind:<group>/<Kind>` (a new
  target form, beside `group/resource`), so `handleAction` refuses it on
  read-only contexts, checks availability and passes `dryRun` as for any
  action. `RunAction` reads the object (a GET), checks consent (the same
  permissions hash as shell actions), `when`, the inputs and
  `permissions.patch`, builds the body and patches with field manager
  `k8sman`.
- Never Secrets: `/Secret` in `permissions.patch` is a load error and the
  server refuses it too. A body may not change `apiVersion` or `kind`; a
  merge body must be a non-empty map, a JSON patch a list of `{op, path}`
  operations.
- Inputs missing from the request take their default (or "", 0, false or
  the first option); string inputs are at most 4,096 characters; unknown
  inputs are refused.
- The UI's flow: consent if needed, the form (**Preview** runs the dry run;
  a refusal shows in the form), then the confirmation with the patch, a
  diff of the object before and after (YAML without `managedFields`,
  `resourceVersion` and `generation`) and the context, then the change. A
  dry run answers `preview` in the action result. `dangerous` only styles
  the confirmation (default true, as for shell actions).
- `background` shell actions run through `POST /api/plugins/run` (the same
  checks as a dock-tab run, at most 2 minutes, the last 20 lines of
  output), reported in a snackbar with the output on request.
- `shortcut` is bound in the table, on the selected row once the inspector
  has loaded its actions: one letter or digit, optionally `shift+`. The
  table's own keys win; other forms (`ctrl+`, `alt+`) and clashes are a
  load warning. The palette lists the inspected object's plugin actions
  (after its panel has loaded) as **Plugin Action** items.

**Alerts.**

- One overview source, `plugins`, evaluates every active plugin's alerts
  (500 ms per plugin per poll) over `listCached` in the overview's scope
  and adds `overview.Finding`s: category `plugin.<id>.<alert>`, label and
  section from the alert, the issue's reason is the label. The pending
  source is reported under the `custom` section, which the Overview titles
  **Plugins**.
- There is no 10 ms per-object timeout, as for cells: each expression is
  bounded by the 100,000 cost limit, and the plugin by its 500 ms.
- Results are memoised per object version (uid and resourceVersion) for 30
  seconds, so a poll re-evaluates only changed objects, and alerts that
  read `now` move on with the next 30 s bucket (as `now` columns do).
- Evaluation errors (the first three per kind) are returned in the
  overview's `errors`; the object is skipped.

**CEL.** A `list.sort()` function is added (strings, numbers, booleans,
timestamps), a compatible addition: CEL iterates maps in no particular
order, so a list built from a map's keys needs sorting to be stable (in
panels and in snapshots). cel-go's whole `ext.Lists()` was tried first and
dropped: it made every plugin cell about 1 µs slower (+5 ms cold on the
1,500-row benchmark).

**JSON Schema.** Generated from the manifest types and the loader's own
lists (column and value types, block fields, icons, severities, sections,
input and patch types) by `k8sman-server plugin schema`, and checked in at
`schema/plugin.v1.json` in this repository (there is no plugins repository
yet); its `$id` and the files' `yaml-language-server` comment point to
`https://raw.githubusercontent.com/matty234/k8sman/main/schema/plugin.v1.json`.
A test fails when the file is stale, and checks that the cert-manager
example passes it and that a typo doesn't. It describes fields, types,
enums and per-block fields; rules across fields (exactly one of `name`,
`owner` and `selector`, the permissions, CEL) are `plugin validate`'s.

**Fixtures and the CLI.**

- `fixtures/test.yaml` also takes `metrics` (query string → samples);
  without it there is no Prometheus. Defaults: `now`
  2026-01-01T00:00:00Z, `context` demo.
- A snapshot has the object's key, the plugin's own cells (not the
  default columns, which need a cluster), the resolved panel (with
  `notes` and `refresh`), the actions (shell argv; patch inputs and the
  body built from their defaults) and the alerts. `$RESOURCE` is the
  kind's lower-case plural, and `$COL-<NAME>` covers the plugin's columns
  only.
- `plugin new <id> [<parent>]` writes the snapshot of its fixture, so a new
  plugin passes `plugin test` at once. `plugin schema` is new.
- `import-k9s` has no cluster to ask, so scopes are mapped with a table of
  built-in kinds and their k9s aliases; a `plural.group` scope is guessed
  (with a warning) and an unknown one skipped. Entries with `$POD`,
  `$CONTAINER` or `$FILTER` are skipped, `confirm: false` and unknown fields
  are dropped with a warning, and the plugin goes to stdout.

**Numbers** (M1 Pro, `go test -bench`):

- `BenchmarkPluginData` (the bundled cert-manager plugin): alerts over 1,000
  Certificates, about 10 ms when every object is new (once per 30 s
  bucket, or for changed objects) and about 0.2 ms on a poll that reuses
  the memo; the Certificate panel with its related objects and metric
  warm, about 0.15 ms (budget 5 ms p95).
- `BenchmarkTableSnapshot` (1,500 pods, three plugin columns) is unchanged
  by Milestone 2, as related data stays out of tables: measured back to
  back on a busy machine, 41–44 ms cold and 1.9 ms warm, against 46–52 ms
  and 1.9 ms for the Milestone 1 build in the same minutes.
- The backend grows by 0.27 MB (73.86 → 74.14 MB, stripped,
  darwin/arm64).

**Not built in Milestone 2:** distribution (Milestone 3), suspension after
repeated limit hits, the IP, CIDR, Format and Semver CEL libraries, and
`$POD`, `$CONTAINER` and `$FILTER` in shell actions.

### Bundled plugins: the External Secrets pilot

**Where.** `internal/plugins/bundled` (the embedded folders and
`ReplacesModule`); `host.go` loads them from an `fs.FS`
(`Options.Bundled`, `Options.Replaces`; every plugin now reads its files
through one, `os.DirFS` for folders). Settings: `plugins.useModule`.
Server: `moduleOff` (`module.go`) keeps a replaced module off and the
`plugins` module's routes mounted; `GET /api/settings/modules` adds
`superseded`. Frontend: bundled rows in `ui/settings/integrations_settings.dart`
(`BundledPluginTile`, sharing `IntegrationRow` with modules),
`AppState.supersededModules`, plugin sidebar sections from `pluginHost`
directly (`ui/resource_nav.dart`), and the comparison switch in
`plugins/plugins_settings.dart`.

**Changes to how plugins work, for every plugin:**

- Which plugins apply is decided by the backend (`Info.active`): bundled
  ones unless turned off, overridden or set aside for their module; the
  user's own in dev mode with the `plugins` module on. The `plugins`
  module's switch no longer turns bundled plugins off, and its routes stay
  mounted (they 404 only on an older backend).
- Panels: for a kind without a dedicated panel (the generic one), plugin
  sections now come *before* the generic sections, as §4 placed them,
  instead of after. Kinds with a compiled-in panel are unchanged (after).
- Plugin sidebar sections show whether the `plugins` module is on or not.
  Kind icons from plugins win over a module's for the same kind.
- New icon: `upload` (63 names).

**Size.** The backend grows by 51,664 bytes (74,020,258 → 74,071,922,
`-trimpath -ldflags="-s -w"`, darwin/arm64): the embedded `plugin.yaml` and
README and the loading code.

**What the plugin can't match yet.** Compared with the `external_secrets`
module and its panels (`frontend/lib/panels/externalsecrets/`), in order of
how much it shows:

1. **The generic panel stays.** ESO kinds have no compiled-in panel in
   plugin mode, so the inspector shows the plugin's sections and then the
   generic panel's (Health, Conditions, Spec and Status trees). The module's
   panels replaced the generic one. Longer and partly repeated (Ready shows
   in Health and Conditions too). Needs a way for a plugin to replace or
   collapse the generic sections (the rest of §4's placement).
2. **Store provider settings.** The module walks the provider's settings to
   any depth into up to 14 `path → value` rows, turning every `*SecretRef`
   into a Secret link (with its key) and `serviceAccountRef` into a
   ServiceAccount link, and shortening long values. CEL has no recursion or
   `flatten`, so the plugin shows the provider settings as a JSON tree; the
   references are text, not links.
3. **"ExternalSecrets using this store".** There is no "every object of a
   kind" relation; the plugin lists ExternalSecrets with a selector no
   object fails (`k8sman.dev/none DoesNotExist`) and filters by
   `secretStoreRef` in CEL. Related lists are capped at 200 objects
   *before* the filter (with a note), so in a namespace (or, for a
   ClusterSecretStore, a cluster) with more than 200 ExternalSecrets some
   users can be missed. The module read them all and showed 50.
4. **Refresh now asks first.** The module's action ran on one click
   (`confirm: false`). Plugin patch actions always run a dry run and show a
   confirmation with the diff (by design, §3). It is offered on PushSecrets
   too (the backend module accepted them; its UI never offered it).
5. **Integrations status.** The module's row said "ExternalSecrets: N · not
   synced: M" and turned red when any wasn't synced; the plugin's row says
   which of its kinds the cluster serves. Plugins have no status summary.
6. **Missing target Secret.** The module GETs the Secret and warns only on
   a 404. The plugin reads it through a `name` relation (a list with a field
   selector), so it needs list rights on Secrets; without them it warns too
   (with a note saying why).
7. **Section headers.** The module puts the Ready badge and counts
   (mappings, provisioned and failed namespaces) in section headers and
   draws the first section as a card. Plugin section titles are plain text
   with no trailing widget; the badge is the first block.
8. **Small renderings.** Ready not true is a message "Reason: message"
   (warning for Pending, Progressing, Unknown or Waiting, else error) rather
   than a callout titled with the reason; a Ready message is an info line
   rather than a hint. Last refresh is an age without the timestamp;
   Synced version and the mapping tables aren't monospace; selectors are
   chips, not monospace lines; `dataFrom` entries are rows of a table.

Not a gap: the module has no overview issues, so the plugin has no alerts
("ExternalSecrets not synced" would be a natural first one). Icons, the
sidebar section, the columns, the store and target links, the owning
ClusterExternalSecret, the target's keys (never values), data mapping and
template match.

**Managed by.** The core Secret panel's "Managed by ExternalSecret X" line
(`panels/externalsecrets/managed_by.dart`) is untouched and still shows in
plugin mode. A plugin could provide it with a `/Secret` kind entry (a
section with a link built from `ownerReferences`, or "External Secrets
Operator" from the `reconcile.external-secrets.io/managed` label), but it
would sit after the Secret panel's own sections rather than at the top,
and the plugin would be asked about every Secret panel. Keep it core: move
`managed_by.dart` into `panels/config` when the module goes.

### Closing the pilot's gaps; the module removed

Four additions to the vocabulary, each generic (none names ESO), close
the gaps that mattered; the External Secrets plugin uses all of them and
the `external_secrets` module is gone.

**Vocabulary added** (compatible, per §5's contract; in the schema):

- `panel.generic: keep | collapse | replace` (gap 1). The UI reads it from
  `GET /api/plugins` (`kinds[].generic`); `panelFor` in
  `lib/panels/registry.dart` composes the panel: `collapse` builds the
  generic panel with every section collapsed (`GenericPanel(collapsed:
  true)`), `replace` leaves its sections out (`PluginComposedPanel
  .replaceBase`), keeping its tabs and actions. If two plugins disagree,
  `replace` wins over `collapse` over `keep`. The inspector shell
  (`ui/detail/detail_sidebar.dart`) needed no change: its Owns and
  Metadata sections are its own, not the panel's.
- The `settings` block (gap 2), in `internal/plugins/settings_block.go`:
  the flattening and reference detection described in §4, done by the host
  because CEL can't recurse. Rows are sorted by path (the module kept the
  YAML's order). A reference whose namespace isn't known (a
  ClusterSecretStore's `secretRef` without `namespace`) is text, not a link
  (the module linked it with no namespace).
- `status` on a kind (gap 5), in `internal/plugins/status.go`, served by
  `GET /api/plugins/status`; the bundled plugin's Integrations row shows
  the line (fetched when the row is built, again after 30 s or on a
  context or plugin change), red for a critical count, amber for a
  warning (`ModuleState.warning`, new), else as before. **Why a manifest
  field and not lines derived from the alerts:** alerts answer "which
  objects have a problem", per object and in the overview's namespace
  scope, with labels written for the Overview ("ExternalSecrets not
  synced for over a day"); the status line answers "how many are there
  and how many are wrong" across the cluster, which needs the total count
  that no alert has, and short count labels. A shared predicate goes in a
  variable both read (as `notSynced` does). Snapshots include the line
  for the fixture's object.
- `mono: true` on `fields` items and `table` columns, and `title` on
  `message` blocks (gap 8): a warning or error with a title is a `Callout`
  headed by it, as the module's Ready callout was.

**Alerts.** ExternalSecrets have two: *not synced* (warning: Ready is
False) and *not synced for over a day* (critical: Ready False since a
`lastTransitionTime` at least 24 h ago). They show under Plugins on the
Overview and in the dock's Issues tab. Fixtures: `externalsecret-error`
(failing a day: critical) and `externalsecret-not-synced` (an hour:
warning).

**Columns.** The built-in ESO jq columns (`internal/columns`) are removed:
the plugin supplies every column, and `hideColumns` drops the CRD printer
columns it repeats (`Refresh Interval`, and the filter-based `Ready` and
`Status`, which the table skips anyway). With the plugin off, the tables
show the CRDs' printer columns.

**The pilot's list, now:**

1. Generic panel: replaced (`generic: replace` on every ESO kind with
   sections; PushSecret, which has none, keeps the generic panel, as the
   module did). Stores gained a Conditions section, as the module had.
2. Provider settings: `settings` rows with Secret and ServiceAccount links.
3. "ExternalSecrets using this store" capped at 200 before the filter:
   **accepted**, unchanged.
4. Refresh now confirms with a dry run: **accepted**, unchanged.
5. Integrations status: the status line.
6. Missing target Secret needs list rights on Secrets: unchanged (it warns,
   with a note, without them).
7. Section headers: unchanged; the Ready badge is the first block, and
   sections aren't drawn as cards.
8. Small renderings: callouts titled with the reason, monospace synced
   version, mappings and selectors (a one-column table); Last refresh is an
   age whose tooltip has the timestamp (`AgeText` already did). A Ready
   message is still an info line, and `dataFrom` entries rows of a table.

**Removed.** `lib/modules/external_secrets_module.dart`,
`lib/panels/externalsecrets/` (`managed_by.dart` moved to
`lib/panels/config/`, unchanged in behaviour),
`internal/server/externalsecrets.go` (the `externalsecrets-refresh`
action; the plugin's `plugin.external-secrets.refresh` replaces it), the
ESO built-in columns and their test, and the `external-secrets` entry of
`bundled.ReplacesModule` (now empty; the `useModule` mechanism stays for
the next module a plugin replaces).

### DRA and Kyverno ports: format changes

The `dra` and `kyverno` modules are now the bundled plugins
[`dra`](../backend/internal/plugins/bundled/dra) and `kyverno` (in the
plugin directory since 0.2.17: [`kyverno`](https://github.com/matty234/k8sman-plugins/tree/main/plugins/kyverno)), and
both modules are removed. Every change to the format is an addition (no v1
plugin breaks); each is generic, and the External Secrets plugin and the
bundled cert-manager plugin use the ones that fit them.

**Where.** Backend, `internal/plugins`: `manifest.go` (`Tab`,
`Section.Summary`, `TableColumn.Detail`, `Related.Filter` and `.Limit`,
the wider `"*"` rule, `hostTabs`), `compile.go` (tabs, summaries, filters
compiled with `item`), `related.go` (filters, limits), `eval.go` (tabs,
summaries, detail columns, code values as YAML, Secrets blanked by their
own kind), `host.go` (a plugin's kind and `"*"` entries render into one
panel; `hideColumns: ["*"]`; idle refresh), `celenv.go` (`item`,
`flatten`, `distinct`), `icons.go` (15 icons, 78 in all). Frontend:
`plugins/plugin_panel.dart` (`pluginPanels`, one fetch per object shared
by the tab bar, the Overview's sections, plugin tabs and the Security tab;
`PluginTabView`; `PluginSlotSections`), `plugins/blocks.dart` (summaries,
detail columns, sections drawn as the host tab's own), `panels/panel.dart`
(`PanelTab.slot`), `ui/security/security_tab.dart` (the `security` slot),
`ui/detail/detail_sidebar.dart` (rebuilds when plugin tabs arrive).

**Format changes**, with why:

1. **`panel.tabs`** (`title`, `icon`, `when`, `into`, `sections`). The
   Kyverno module added a "Policy results" tab to any kind
   (`inspectorTabs`) and the Security tab embedded its widget for Pods and
   workloads. A tab is the generic form of both: `into: security` is a
   *slot*, a tab of the app's own that the tab's sections join on kinds
   that have it; elsewhere it is a tab of its own. Any policy engine
   (Kyverno, Gatekeeper, Kubewarden) declares the same thing and lands in
   the same place, and the host decides where slots are. Rejected: a
   per-feature key such as `contributes: {securitySection: …}` (one key per
   host feature, nothing in common between them), and gating tabs on
   served kinds (the format has no detection; `when` over related objects
   is more precise: the tab appears on objects with results, not on every
   object of a cluster that runs the engine). `when` may read related, so
   tabs are dynamic: the UI learns them from the panel render and the tab
   bar is rebuilt when they arrive, as it already was for a module's tab
   appearing after detection.
2. **`"*"` holds more**: variables, related, metrics, panel sections and
   tabs, actions (not columns, `hideColumns`, alerts, `status`, `icon`,
   `version` or `panel.generic`: those run over whole tables or every
   object of a kind). A plugin's kind entry and its `"*"` entry render into
   one panel, the kind's first. **Security fix on the way:** objects seen
   through `"*"` are now prepared by their own kind, so a Secret's values
   are blanked there too (before, only an entry keyed `/Secret` blanked
   them, so a `"*"` action's `when` could have read a Secret's data).
3. **`related.filter`** (CEL bool over `item`) and **`related.limit`**
   (default 200, at most 2,000). DRA's Node section needs the
   ResourceSlices whose `spec.nodeName` is the node (no label to select
   on); a Kyverno policy needs the reports that mention it; External
   Secrets' "ExternalSecrets using this store" used a selector no object
   fails and filtered in CEL *after* the 200 cap (pilot gap 3). The host
   now filters before the cap, and `limit` lets a panel that summarises
   (a policy's results across the cluster) read more.
4. **`summary`** on sections: the modules put counts and states in section
   headers (requests, devices, slices, results); pilot gap 7 was the same.
   Text only.
5. **`detail`** on table columns: messages, CEL selectors, device
   attributes and rule definitions are too wide for a cell in the
   inspector; the modules drew them under the row.
6. **`code` values that aren't strings are YAML** (the `code` block, and
   `type: code` fields and cells): a Kyverno rule's definition. CEL can't
   serialise, and the host already had the object.
7. **`flatten()` and `distinct()`**: results of several reports,
   requests with `firstAvailable` alternatives, the distinct device classes
   and nodes the module's jq columns computed with `unique`. Custom
   functions, like `sort()`, not cel-go's `ext.Lists()` (Milestone 2
   measured it slowing every cell).
8. **`hideColumns: ["*"]`**, and column names matched in any case. Kyverno
   CRDs have upper-case printer columns (ADMISSION, BACKGROUND, READY,
   MESSAGE, …) that the module's built-in columns replaced wholesale; the
   plugin says "my columns are the table's" without guessing names.
9. Behaviour, not vocabulary: a panel that shows nothing re-renders every
   30 s instead of every 5 (a `"*"` tab on objects without results);
   notes about what couldn't be read show only beside a plugin's sections
   or in its tab (a `"*"` relation's "PolicyReports aren't served" stays
   quiet elsewhere); a bundled plugin's Integrations row counts its sidebar
   kinds as its own (DRA's `/Pod` and `/Node` entries don't make it look
   installed everywhere); `status` values colour `pass`, `warn` and `fail`
   (the policy-report results) like Ready, Pending and Failed.

**DRA: what moved, and the differences.** Columns, panels (claims,
templates, device classes, slices; DeviceTaintRule keeps the generic
panel), the sidebar section and icons are the plugin's; it adds a status
line ("ResourceClaims: 4 · pending: 1"). The **Pod and Node sections moved
too**: `/Pod` and `/Node` entries add them cleanly (a pod's claims come
from the pod alone; a node's slices through a `filter` relation), and
turning the plugin off now removes them as well. Differences from the
module:

1. Placement: plugin sections follow a compiled-in panel's own, so
   Resource claims is the Pod's last section (the module put it after
   Configuration) and DRA devices the Node's last (it was second). There
   is no placement field (added for the freeze: see *v1 freeze* below).
2. A node's slices come from the warm cluster-wide ResourceSlice stream,
   filtered (about 1.3 ms per 1,000 slices), not a LIST with a field
   selector on every open.
3. The claim's state is a badge block, not a badge in the header; counts
   are header summaries (text).
4. Requests are table rows: a `firstAvailable` alternative is a row named
   `gpu/large (first available)` rather than an indented list; CEL
   selectors are monospace detail lines rather than boxed blocks.
5. A slice's devices: capacity and taints are text (taints were amber
   chips), attributes a detail line rather than chips; a claim's device
   conditions are text (`Ready=True (Configured)`) rather than a
   conditions table; driver config parameters are YAML rather than a
   collapsed JSON tree.
6. An allocation on several nodes lists them as text (one node is a link).
7. The claim's template is read through a `name` relation on Pods (list
   rights on Pods in the namespace), not a GET.

**Kyverno: what moved, and the differences.** Columns (with
`hideColumns: ["*"]`), the ClusterPolicy/Policy and PolicyReport/
ClusterPolicyReport panels, the sidebar section and icons (1.14+
`policies.kyverno.io` kinds have icon-only entries), a status line
("ClusterPolicies: 12 · not ready: 1 · Policies: 3", where the module said
"15 policies"), and the any-kind **Policy results**: a `"*"` tab with
`into: security`, from the PolicyReports (ClusterPolicyReports for
cluster-scoped objects) the object owns. `ObjectPolicyResults` is gone;
the Security tab draws the slot's sections (`PluginSlotSections`) and no
core widget had to move. Differences:

1. The tab (and the Security tab's section) appears only on objects that
   have results; the module showed it on every kind once Kyverno was
   detected, saying "No policy reports mention this object".
2. Only reports the object **owns** are read: Kyverno 1.10+ writes one per
   resource, owned by it (and other engines that write per-resource
   reports, such as Kubewarden's audit scanner, show too). The module also
   matched entries of the older aggregated reports (`results[].resources`)
   by uid or kind and name. Doing that for every inspected object would be
   a CEL scan of every report in the namespace on each inspection, so it
   was dropped; the policy and report panels still read the aggregated
   shape.
3. A policy's Results read up to 2,000 reports that mention it (with a
   note beyond); the module read all of them.
4. The report panel has no per-result filter chips: results are failures
   first, 50 then "Show all".
5. A rule is its name, type, the kinds it matches, its message and its
   definition as YAML, rather than formatted match, exclude and
   preconditions lines.
6. No Refresh button: open panels re-render every 5 s from the watch
   cache (the module cached reports for 30 s).
7. The Policy section isn't drawn as a card; result rows are table rows.

**Cost of the any-kind tab.** Every inspected object now asks for its
plugin panel (before, only kinds a plugin contributed to). With the
Kyverno plugin, the `"*"` entry looks up the object's reports with an
`owner` relation over the namespace's PolicyReports in the watch cache:
`BenchmarkPluginData` (M1 Pro), 2,000 reports in the namespace, **0.21 ms**
for a pod that owns one (the tab rendered) and **0.12 ms** for an object
that owns none. It runs again every 5 s while the tab shows and every 30 s
otherwise. Without Kyverno the relation stops at discovery (the kind isn't
served). The namespace's PolicyReport stream stays warm for 90 s after the
last read, as the module's list was cached for 30 s. Kyverno's own kinds
and reports skip the lookup (`when`); Events are `exceptKinds`, so the app
doesn't fetch the panel for them at all. The DRA Node filter over
1,000 slices is 1.3 ms.

**Tables.** `BenchmarkTableSnapshot` (1,500 pods) is unchanged: before,
33.8–49.8 ms cold and 2.09–2.13 ms warm for the defaults, 39.0–39.4 ms /
2.28–2.48 ms with three plugin columns; after, 32.9–36.0 / 2.11–2.40 ms
and 39.1–39.5 / 2.30–2.49 ms. The DRA and Kyverno jq columns became CEL
columns of their plugins; their tables are small and memoised like any.

**Removed.** `lib/modules/dra_module.dart`, `lib/panels/dra/` (with the
Pod and Node sections in `dra_sections.dart`), `lib/modules/kyverno_module.dart`,
`lib/panels/kyverno/` (with `ObjectPolicyResults`), the DRA columns of
`internal/columns/builtin.go` and `internal/columns/kyverno.go`.

### Freeze changes (host slots, tab ids, `"*"` cost, `item`)

- `into` stays a one-value enum (`security`); the schema says more may come.
- `Tab.id` (`TabID()` falls back to a slug of the title, with a `tab-`
  prefix when it would not start with a letter) is in `TabOut.id`. The
  frontend's `PanelTab.id` is `plugin:<plugin>:<tab id>` for plugin tabs,
  and the sidebar remembers the open tab by it instead of by label.
- `Kind.Scope` / `Kind.ExceptKinds` are checked on `"*"` only and applied
  by `Kind.applies` to panels, actions and tables alike; `KindInfo` carries
  them to the UI, whose `PluginHost.contributesTo` skips the fetch. The
  bundled Kyverno `"*"` entry uses `exceptKinds` for Events.
- The budget is `starMaxLookups` / `starDeadline` in `related.go`; going
  over sets `renderer.overBudget`, which records one `budget` count in the
  plugin's stats.
- Table column environments declare `item` and `row` (the same value);
  `compile.go` warns when a column reads `row`. The bundled plugins and
  `plugin new` (which has no table) use `item`.

### v1 freeze: placement, header badges, severities

Items 1–3 of [Resolved before the freeze](#resolved-before-the-freeze), all additions (no v1 plugin breaks).

1. **Placement.** Every compiled-in panel's top-level sections are wrapped
   in `CoreSection(id, …)` (core and module panels, ~50 kinds; the ids are
   in §4). A section takes `placement: top|bottom` or `after: <id>`.
   `PluginComposedPanel` puts a slot before the base's sections, one after
   each `CoreSection` and one at the end; each slot is a `PluginSections`
   showing the sections that resolve to it, from the one shared panel
   fetch. The ids the UI draws decide at runtime, so an `after` the panel
   doesn't show (conditional, module off, unknown) goes to the bottom,
   never lost. For lint the backend keeps a static copy of the ids
   (`coreSections` in `internal/plugins/sections.go`): simplest, and
   `plugin validate` runs without the app; the cost is keeping three lists
   (Dart, Go, this doc) in step, which the `CoreSection` doc comment says.
   Ids are per top-level widget: a panel that draws one view of several
   sections (Node's status, pods and usage; Service; Ingress; Gateway and
   routes) is one `overview`, and plugins can't go between its parts.
   Placement applies only to compiled-in panels' Overview; a kind with the
   generic panel keeps plugin sections first, and tabs keep their order
   (validate warns in both cases).
2. **Header badges.** `badge` on a section, the badges block's item shape
   (`text`, `severity`, `when`; `text` rather than `value`, so the two
   badges read the same), drawn before the summary in the header
   (`DetailSection` and, in host tabs, `InspectorSection`). Chosen over a
   `summarySeverity`, which would have coloured the summary text and left
   no room for a count beside a state.
3. **Severities.** `severity` (CEL) on fields and table columns (it sees
   `item`, and warns on `row` as `value` does), as badges had. A `status`
   value takes it for its badge; other values are drawn in its colour (`neutral` quiet). The five names
   (`error`, `warning`, `ok`, `info`, `neutral`) are `$defs/Severity` in
   the schema, and every severity field offers them as completions. The
   backend normalises what it sends (aliases mapped, unknown names
   dropped), so the UI knows only the five. `plugin validate` warns about
   `critical`, `warn`, `success` and unknown names among an expression's
   possible results (string literals, through `?:`), at the literal; a
   name computed some other way isn't checked.

**Bundled plugins.** External Secrets: the Ready badge is the header badge
of Sync status (ExternalSecret), Cluster external secret and Provider
(stores), with a severity (green Ready, amber pending, red failed) rather
than the app's word list guessing from the reason; the Store status
field and the "ExternalSecrets using this store" Status column have
severities too. DRA: the claim state is the Claim section's
header badge (amber Pending, green Allocated/Reserved); Resource claims
goes after the Pod's Configuration (where the module had it) and DRA
devices after the Node's `overview` (second, as in the module), which
resolves DRA differences 1 and 3 above. Kyverno: result cells (pass, warn,
fail, error, skip) carry a severity rather than relying on the word list.

**Where.** Backend: `manifest.go` (`Section.Badge`, `.Placement`,
`.After`; `FieldItem.Severity`; `TableColumn.Severity`; `severities`,
`severityAliases`, `placements`), `sections.go` (`coreSections`,
placement and severity lint, `severityName`), `compile.go`, `eval.go`
(`SectionOut.Badge`, `.Placement`, `.After`; `severity` on items and
cells), `schema.go`. Frontend: `panels/panel.dart` (`CoreSection`), every
compiled-in panel, `plugins/plugin_panel.dart` (slots,
`pluginSectionSlot`), `plugins/blocks.dart` (header badge, `pluginValue`'s
severity).

### v1 freeze: audit

A last pass over the whole format before the freeze. Fixed:

- `nav.after` warns as deprecated (it was ignored silently); the example
  plugin no longer sets it, and the schema marks it `deprecated`.
- The schema checks the items of `fields` and `badges` blocks
  (`$defs/FieldItem`, `$defs/BadgeItem`, with `additionalProperties:
  false`) and that `chips` and `links` items are a CEL string; before, any
  object passed.
- The schema no longer offers `"*"` where the loader refuses it
  (`related.kind`, `permissions.patch`, `nav.kinds`), and checks `version`
  (strict semver) and `homepage` (a URI).
- §3 documents `nav`, `icon`, `exceptKinds`/`scope` and the `bytes` column
  type, and what `dangerous` and `confirm` do (every action is confirmed,
  and hidden on read-only contexts); §6 uses `ns`, not `namespace`.

Kept as they are, frozen (each could be eased later by an additive alias):

- Table columns take `type: string` where panel values take `text`
  (columns share the app's own column types).
- Alerts and status counts take `critical`, `warning`, `info` (the
  overview's issue levels) and, since the freeze, `error` as a synonym of
  `critical` (resolved; `critical` stays valid, not deprecated), while
  severity expressions take `error`, `warning`, `ok`, `info`, `neutral` and
  warn on `critical`.
- The `message` block's `severity` is a fixed name, not CEL like every
  other `severity`.
- **Resolved:** a `"*"` kind entry now requires `"*"` in
  `permissions.read` (a deliberate tightening before v1 went public; the
  schema can't express it, so `plugin validate` and the loader check it),
  and the consent screen says "Reads every object you inspect".

The guard: `schema/plugin.v1.frozen.json` is the schema at the freeze, and
`TestSchemaV1Frozen` (`internal/plugins/data_test.go`) walks it beside the
generated schema, failing on a removed property or definition, a newly
required property, a removed enum value, a new enum on an open field, a
changed `const`, a narrowed `type` or `additionalProperties` closed.

### DRA: attached devices (no format changes)

The bundled `dra` plugin (1.1.0) puts a pod's, a workload's and a node's
devices where they are seen; see its
[README](../backend/internal/plugins/bundled/dra/README.md) for what each
kind shows. Everything is v1 as frozen: no field was added.

- **The joins are related lookups plus CEL.** A Pod reads its claims (a
  `filter` on the claim names its spec and status give, in its namespace)
  and the ResourceSlices of its node (a `filter` on `spec.nodeName`), and
  matches each allocation result to its slice device by driver, pool and
  name. A workload reads its pods (`selector: object.spec.selector`) and
  the claims reserved for pods named after it (a `filter` on
  `reservedFor[].name` prefixes, in the namespace), then keeps those of its
  pods. A Node reads the claims whose allocation's node selector names it.
  One shared variable (`allocRows`, a YAML anchor) turns a list of claims
  into device rows for every kind; `[x].map(v, …)[0]` binds a value once.
- **Header badges** are section badges: "2 GPUs" on the Pod's Attached
  devices section, which is placed `after: status` so it is the second
  thing on the panel. The format has no badge for the inspector's own
  header; a section near the top carries it instead.
- **No Devices column on Pods.** Plugin columns are always shown (no
  hidden-by-default column in the format or the column editor), and a
  claim count in every Pods table wasn't worth a column most clusters
  leave empty.
- **Cost.** Workloads without `resourceClaims` in their pod template, and
  pods without claims, look nothing up (`when`). The Node's claim filter
  reads the scheduler's node-local selector by index
  (`nodeSelectorTerms[?0].?matchFields[?0].?values[?0]`) rather than with
  comprehensions: it runs for every claim in the cluster, and the
  comprehension form cost 9 ms per render against 3.9 ms.
  `BenchmarkPluginData` (`filter-1000/node-slices`, M1 Pro) now has
  1,000 slices and 1,000 claims cluster-wide: 3.9 ms, within the 5 ms
  panel budget (1.3 ms before, with the slices alone).

### Installing from the directory

`internal/plugins/directory.go` implements §10's install path. The index
is fetched from `https://matty234.github.io/k8sman-plugins/index.json`
(+ `.sig`; 30 s timeout, 4 MiB cap), its signature checked with the
built-in `IndexPublicKey` before it is parsed; an expired index is shown
as such, and a failed fetch falls back to the last good one held in
memory. `K8SMAN_PLUGIN_INDEX_URL` and `K8SMAN_PLUGIN_INDEX_KEY` point a
build at another directory. Install picks the newest version that isn't
revoked and whose `minAppVersion` fits (the app passes its version in
`K8SMAN_APP_VERSION`), downloads it (≤ `size` ≤ 1 MiB), checks the sha256,
unpacks into `<plugins dir>/.staging-*` (regular `.yaml`/`.md`/`.png`/`.svg`
files and folders only; no absolute paths, `..` or links), validates it
and checks its id, version and permissions against the index. The UI shows
the consent; on consent the folder is renamed to `<plugins dir>/<id>` and
`plugins.installed[id]` in settings.json records version, sha256 and
permissions hash (consent is stored as for any plugin).

A folder in the plugins dir with an `installed` record loads always
(source `directory`); one without is unpacked and loads only in dev mode,
like dev folders. Updates: same permissions hash, one click; a new hash,
consent again. Each successful index check turns off installed versions
the index revokes (`revoked` on the record and in `GET /api/plugins`); the
backend checks daily while any directory plugin is installed, and the
Plugins page on open. Endpoints: `GET /api/plugins/directory[?refresh]`,
`GET /api/plugins/directory/updates`, `POST
/api/plugins/directory/install {id, permissionsHash?}` (answers `{consent}`
until the hash agreed to is sent), `POST /api/plugins/directory/uninstall
{id}`. `k8sman://plugins/install?id=<id>` opens Settings ▸ Integrations ▸
Marketplace at that plugin's consent.

Suggestions match each plugin's index `kinds` (group/Kind, core `/Kind`)
against the current context's cached discovery, in the backend:
`suggested` (with `matched` kinds) in `GET /api/plugins/directory` and
in `GET /api/plugins/directory/updates`, the app's notice feed. The app
asks that on start, after connecting to each context, daily and after a
plugin change; it reuses an index up to a day old (`NoticeFresh`) and
doesn't retry a failed fetch for 10 minutes, so a context switch doesn't
fetch. It answers `{status, context, updates, suggested,
unseenSuggestions, unseenUpdates}`; the notices show only with status
`ok`. Review or Dismiss posts `POST /api/plugins/directory/seen
{context, suggestions, updates}`, kept in settings.json as
`plugins.seenSuggestions[context]` (plugin ids) and `plugins.seenUpdates`
(id@version): a notice comes back only for a plugin or version not seen.
`plugins.autoUpdate` (Settings ▸ Integrations ▸ Installed, off by default; `PUT
/api/plugins/settings {autoUpdate}`) makes the daily check, and turning
it on, install the updates whose permissions hash equals the installed
one, then reload; updates with new permissions wait for consent.

### Subresource and create actions (0.2.20)

An addition after the freeze, for a KubeVirt plugin (restart, pause,
migrate, snapshot): optional `subresource` and `create` on an action, and
`permissions.subresources` and `permissions.create`. Older apps reject the
unknown fields, so such a plugin sets `minAppVersion: 0.2.20` (validate
warns when it doesn't).

- Both are `plugin.<id>.<action>` actions on the plugins module's
  `ActionSource`, like patch actions: `Host.BuildAction` (was
  `PatchAction`) checks consent, `when`, the inputs and the permissions
  again and returns a `Change`; `RunAction` sends it.
- Subresource: the path is built from the object's resource, namespace
  and name, with `group`/`version` defaulting to the object's, and sent
  through the clientset's REST client (the user's credentials). No dry
  run: the dry-run step answers a preview with `patchType: subresource`
  and `patch: {method, path, body}`, sending nothing.
- Create: `create.kind` is declared on the action, not read from the
  body, so permissions are checked both ways at load; at run the body's
  `apiVersion`/`kind` must match it. The type comes from discovery
  (`create` verb required), the namespace is the object's (a body naming
  another is refused; cluster-scoped kinds get none). The dry run is a
  `dryRun=All` create; the preview has `patchType: create`, `patch` the
  object sent and `after` the server's answer as YAML; the result's
  `created` names the object.
- The new permission lists are in the permissions hash only when
  non-empty (`omitempty`), so existing plugins keep their hash and
  consent; a plugin that adds one is asked again.
- Deny lists (`deniedSubresources`, `deniedCreateKinds`,
  `deniedCreateGroups` in `manifest.go`) are load errors and are checked
  again when an action is built.

### Chart blocks (0.2.26)

An addition after the freeze, for the KubeVirt plugin's graphs: the
`chart` block (`label`, `series`, `max`, `format`, `events`), the
`ChartSeries` type and the `rateWindow` variable; `Block.format`'s enum
gains `bytesPerSecond` and `cores` (the bar block still refuses them).
Validate warns without `minAppVersion: 0.2.26` and refuses a chart
without `permissions.prometheus` or naming a metric the kind lacks.

- The panel render resolves only `label`, `format`, `max` and `events`,
  and names the block with a ref (`<kind key>#<n>`, the n-th chart of the
  entry). Series queries are compiled with `rateWindow` added to the
  environment and restricted like metric queries; they are not panel
  dependencies, so a chart doesn't make the panel refresh.
- `GET /api/plugins/chart` re-reads the object, finds the chart by ref
  (`Host.Chart`), picks the step (`ChartStep`: range/240, the frontend's
  `stepFor`), ends the window on a step and runs the series in parallel
  through `RangeLookup` (the server's `pluginLookup` over
  `prom.QueryRangeAt`, cached 15 s; fixtures over `ranges`).
- The UI draws it with `MetricHistoryChart` (a `MetricChartSpec` may now
  `load` series and guides instead of building a query): data series as
  the core charts draw theirs, `line`/`dashed` series and `max` as faint
  guides (held to the core rule: a guide above 4× the data's peak is
  labelled at the top instead of squashing the data). A section with
  charts gets the `RangePicker` in its header (`PluginChartScope`);
  `events: true` marks the object's events (`eventMarker`, split out of
  `podMarkers`).

## The v1 freeze

### Resolved before the freeze

1. **Section placement on compiled-in panels.** Core sections have stable
   ids (§4), and a section takes `placement: top|bottom` or `after: <id>`;
   an id the panel doesn't show goes to the bottom, and validate warns
   about unknown ones (§13, *v1 freeze*).
2. **Header badges.** A section's `badge` (`text`, `severity`, `when`) is
   drawn in the header before the summary; the ESO Ready badge and the DRA
   claim state use it.
3. **Severity of table and field values.** `severity` (CEL) on fields and
   table columns; the names are `error`, `warning`, `ok`, `info`, `neutral`
   (`$defs/Severity`); `critical`, `warn` and `success` still load, and
   validate warns.
4. **Host tab slots.** `into` is a schema enum holding only `security`; an
   unknown value is a load error. New slots are additive.
5. **Tab identity.** Tabs take an optional `id` (`^[a-z][a-z0-9-]*$`,
   unique per entry, default a slug of the title); the UI remembers and
   selects plugin tabs by it.
6. **The `"*"` cost model.** A `"*"` entry takes `exceptKinds` and `scope`,
   which the plugin list exposes so the UI skips the panel fetch; each
   plugin's `"*"` entry has a per-inspection budget (4 related lookups,
   300 ms), noted in the panel and counted in the stats.
7. **Naming.** `ns` stays (`namespace` is a CEL reserved word; §5 said
   otherwise), table columns see `item` (`row` is a deprecated alias with a
   lint warning), and `input` is final.
8. **Audit and guard.** The format as a whole, and a test that keeps v1
   from breaking (*v1 freeze: audit*, above; [Compatibility](#compatibility)).

### After v1

All additive, so none needs v2:

- **Interactive tables.** No filter chips or per-column sorting in the UI;
  a `filterBy: <column>` on tables would cover the Kyverno report panel.
- **Aggregated policy reports.** Matching results by resource across a
  namespace's reports, on every object, needs an indexed lookup in the host
  (by uid), not a CEL filter.
- **Distribution** (Milestone 3: index, signing, install, consent
  upgrades). `minAppVersion` is the only versioning a plugin has.
