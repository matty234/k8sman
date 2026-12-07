package plugins

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
)

// The JSON Schema of plugin.yaml (v1) is generated from the manifest types
// above and the loader's own lists (column and value types, block fields,
// icons, …), so the two can't disagree: schema/plugin.v1.json is this
// output (`k8sman-server plugin schema`), and a test fails when it is stale.
// The schema gives editors completion and hover docs; it can't check CEL,
// permissions or references, which `plugin validate` does.
//
// v1 is frozen: schema/plugin.v1.frozen.json is the schema at the freeze,
// and TestSchemaV1Frozen fails when this one drops or narrows anything in
// it. Only additive changes belong in v1 (docs/PLUGINS.md, Compatibility).

// SchemaURL is where the schema is published; plugin.yaml files name it
// in their yaml-language-server comment.
const SchemaURL = "https://raw.githubusercontent.com/matty234/k8sman/main/schema/plugin.v1.json"

// SchemaComment is the first line of a plugin.yaml, for editors.
const SchemaComment = "# yaml-language-server: $schema=" + SchemaURL

// schemaRequired are the fields each type must have.
var schemaRequired = map[string][]string{
	"Manifest":    {"apiVersion", "id", "name", "version", "kinds"},
	"Nav":         {"title"},
	"Related":     {"kind"},
	"Metric":      {"query"},
	"Alert":       {"id", "label", "when"},
	"Column":      {"name", "value"},
	"Section":     {"title"},
	"Tab":         {"title", "sections"},
	"Block":       {"type"},
	"FieldItem":   {"label", "value"},
	"BadgeItem":   {"text"},
	"TableColumn": {"name", "value"},
	"Action":      {"id", "label"},
	"Shell":       {"command"},
	"Patch":       {"type", "body"},
	"Subresource": {"name"},
	"Create":      {"kind", "body"},
	"Input":       {"name"},
	"Status":      {"label"},
	"StatusCount": {"label", "when"},
	"Template":    {"name", "yaml"},
	// Since 0.2.22.
	"SubresourceRead": {"name"},
}

// severitySchema is a severity expression's: CEL returning a name of
// $defs/Severity, its literals offered as completions.
var severitySchema = map[string]any{
	"description": "string: one of " + strings.Join(severities, ", ") + " ($defs/Severity), e.g. '\"error\"' or 'item.ready ? \"ok\" : \"error\"'. Without one the app colours a status value from its text.",
	"examples": func() []string {
		var out []string
		for _, s := range severities {
			out = append(out, `"`+s+`"`)
		}
		return out
	}(),
}

var kindKeyPattern = `^(\*|[a-z0-9.-]*/[A-Z][A-Za-z0-9]*)$`

// semverPattern is a strict semantic version (as semver.StrictNewVersion).
var semverPattern = `^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`

// schemaField is extra schema for one field ("Type.field").
func schemaField() map[string]map[string]any {
	enum := func(l []string) map[string]any { return map[string]any{"enum": l} }
	blockTypes := slices.Sorted(func(yield func(string) bool) {
		for t := range blockFields {
			if !yield(t) {
				return
			}
		}
	})
	return map[string]map[string]any{
		"Manifest.apiVersion":    {"const": APIVersion},
		"Manifest.id":            {"pattern": idRe.String(), "description": "Lower-case letters, digits and dashes; unique in the index."},
		"Manifest.version":       {"pattern": semverPattern, "description": "Semantic version, e.g. 1.0.0."},
		"Manifest.homepage":      {"format": "uri"},
		"Manifest.description":   {"maxLength": 200},
		"Manifest.minAppVersion": {"description": "The oldest k8sman that can load this plugin; older apps say so instead of failing."},
		"Manifest.kinds":         {"propertyNames": map[string]any{"pattern": kindKeyPattern}, "description": `Kind key (group/Kind, e.g. cert-manager.io/Certificate or /Pod; "*" for any kind: variables, related, metrics, panel sections and tabs, actions) → what the plugin adds to it.`},
		"Permissions.read":       {"items": map[string]any{"type": "string", "pattern": kindKeyPattern}, "description": "Kinds the plugin reads: its own and related ones. Secrets: names and keys only."},
		"Permissions.patch":      {"items": map[string]any{"type": "string", "pattern": kindKeyRe.String(), "not": map[string]any{"const": secretKind}}, "description": "Kinds patch actions may change (never Secrets)."},
		"Permissions.commands":   {"description": "Executables shell actions may run on this computer."},
		"Permissions.prometheus": {"description": "PromQL queries through the Prometheus integration (metrics)."},
		"Permissions.subresources": {"items": map[string]any{"type": "string", "pattern": subresourcePermRe.String()},
			"description": `Subresources subresource actions may call: kind key + "/" + subresource, e.g. kubevirt.io/VirtualMachine/restart. Since 0.2.20 (set minAppVersion).`},
		"Permissions.create": {"items": map[string]any{"type": "string", "pattern": kindKeyRe.String()},
			"description": "Kinds create actions may create (never Secrets, ServiceAccounts, RBAC or admission kinds). Since 0.2.20 (set minAppVersion)."},
		"Nav.kinds":            {"items": map[string]any{"type": "string", "pattern": kindKeyRe.String()}},
		"Nav.after":            {"deprecated": true, "description": "Deprecated and ignored: plugin sections follow the core ones, and users reorder them in Settings."},
		"Nav.icon":             {"enum": Icons, "description": "The section's sidebar glyph (default: the plugin's icon.png, else its first kind's API group logo). Since 0.2.27."},
		"Kind.version":         {"description": "Pin the API version the entry applies to (default: any)."},
		"Kind.icon":            {"enum": append(slices.Clone(Icons), "icon.png")},
		"Kind.variables":       {"propertyNames": map[string]any{"pattern": identRe.String()}, "description": "Named CEL values, read as variables.<name>."},
		"Kind.related":         {"propertyNames": map[string]any{"pattern": identRe.String()}, "description": "Related objects for panels and actions, read as related.<name>."},
		"Kind.metrics":         {"propertyNames": map[string]any{"pattern": identRe.String()}, "description": "Instant PromQL queries for panels, read as metrics.<name>."},
		"Kind.exceptKinds":     {"items": map[string]any{"type": "string", "pattern": kindKeyRe.String()}, "description": `Only for "*": kind keys (group/Kind) the entry doesn't apply to; the app doesn't fetch the plugin's panel for them.`},
		"Kind.scope":           map[string]any{"enum": kindScopes, "description": `Only for "*": namespaced or cluster limits the entry to namespaced or cluster-scoped kinds (default any).`},
		"Kind.hideColumns":     {"description": "Default columns to drop, by name (any case); \"*\" drops every default but Name, Namespace and Age."},
		"Related.kind":         {"pattern": kindKeyRe.String(), "description": "Kind key; must be in permissions.read."},
		"Related.owner":        {"description": "Objects whose ownerReferences include this object (at most 200)."},
		"Related.filter":       {"description": "bool, sees each candidate as item: keep those for which it is true, before the list is capped at 200. Alone, the candidates are every object of the kind in the namespace."},
		"Related.limit":        {"minimum": 0, "maximum": relatedMaxLimit, "description": "How many objects a list relation keeps (default 200, at most 2000); the panel notes what it left out."},
		"Related.namespace":    {"description": "string: where to look (default: the object's namespace; \"\" = every namespace)."},
		"Section.summary":      {"description": "string: a short text at the right of the section's header (a count, a state)."},
		"Tab.id":               {"pattern": tabIDRe.String(), "description": "Identifies the tab (the app remembers the open tab by it, so the title can change): unique among the entry's tabs. Default: a slug of the title."},
		"Section.badge":        {"description": "A coloured badge in the section's header, beside the summary (text and severity, as a badges block's items)."},
		"Section.placement":    {"enum": placements, "description": "On a kind with a compiled-in panel: the section goes at the top or the bottom (default) of the panel's sections."},
		"Section.after":        {"description": "On a kind with a compiled-in panel: the id of the core section this one follows (docs/PLUGINS.md §4); at the bottom when the panel doesn't show it."},
		"BadgeItem.severity":   severitySchema,
		"FieldItem.severity":   severitySchema,
		"TableColumn.severity": severitySchema,
		"Tab.icon":             enum(Icons),
		"Tab.when":             {"description": "bool: whether the tab shows for this object (may read related)."},
		"Tab.into":             map[string]any{"enum": hostTabs, "description": "A tab of the app's own that these sections join on kinds that have it (security: the Security tab of Pods and workloads); elsewhere the tab is a tab of its own. More host tabs may be added in later versions."},
		"Panel.tabs":           {"description": "Inspector tabs of the plugin's own, after the kind's tabs."},
		"TableColumn.detail":   {"description": "Draw the column on a line of its own under the row, across the table (a message, a description)."},
		"Alert.id":             {"pattern": actionIDRe.String()},
		"Alert.severity":       enum(alertSeverities),
		"Alert.section":        enum(alertSections),
		"Column.type":          enum(columnTypes),
		"Section.icon":         enum(Icons),
		"Block.type":           enum(blockTypes),
		"Block.format":         enum(unionOf(barFormats, chartFormats)),
		"Block.language":       enum(codeLanguages),
		"Block.severity":       enum(messageSeverity),
		"Block.title":          {"description": "message: a heading; a warning or error with one is a callout titled with it."},
		"Block.limit":          {"description": "table: rows shown before \"Show all\" (default 20); settings: rows (default 14, at most 50)."},
		"Block.value":          {"description": "bar: a number; code: a string, or any value (shown as YAML, or JSON with language json); json: any value; settings: a map, flattened into path → value rows (references become links)."},
		"FieldItem.type":       enum(valueTypes),
		"FieldItem.mono":       {"description": "Draw the value in the monospace font."},
		"TableColumn.type":     enum(valueTypes),
		"TableColumn.mono":     {"description": "Draw the cells in the monospace font."},
		"Panel.generic":        map[string]any{"enum": genericModes, "description": "For a kind without a compiled-in panel: keep the generic panel's sections after the plugin's (default), collapse them, or replace them with the plugin's."},
		"Kind.templates":       {"maxItems": templateMaxPerKind, "description": `Starting points for the resource editor's create mode (not for "*"). Need no permissions.`},
		"Template.name":        {"description": "Shown in the editor's template list; unique within the kind."},
		"Template.yaml":        {"maxLength": templateMaxBytes, "description": "One or more YAML documents; the first creates this kind, the others may be any kind. ${namespace} is the editor's namespace; ${name} and ${name:default} are placeholders the user fills."},
		"Kind.status":          {"description": "The kind's part of the plugin's status line in Settings ▸ Integrations: its object count and counts of objects matching CEL predicates."},
		"StatusCount.severity": map[string]any{"enum": alertSeverities, "description": "Colours the status line when the count isn't zero (default warning)."},
		"Action.id":            {"pattern": actionIDRe.String()},
		"Action.icon":          enum(Icons),
		"Action.dangerous":     {"description": "Default true. Dangerous actions are styled as such; every plugin action is hidden on read-only contexts."},
		"Action.confirm":       {"description": "Shell actions are always confirmed in this version."},
		"Action.inputs":        {"description": "Form fields of a patch, subresource or create action, read as input.<name>."},
		"Action.subresource":   {"description": "Call a subresource of the object (e.g. KubeVirt's restart). Since 0.2.20 (set minAppVersion)."},
		"Action.create":        {"description": "Create an object that refers to this one (e.g. a migration or a snapshot). Since 0.2.20 (set minAppVersion)."},
		"Subresource.name":     {"pattern": subresourceNameRe.String(), "description": `The subresource; kind key + "/" + name must be in permissions.subresources.`},
		"Subresource.method":   enum(subMethods),
		"Subresource.group":    {"description": "The API group serving it (default: the object's), e.g. subresources.kubevirt.io."},
		"Subresource.version":  {"description": "Its API version (default: the object's)."},
		"Subresource.body":     {"description": "A map sent as JSON (default {}); sees input."},
		"Create.kind":          {"pattern": kindKeyRe.String(), "description": "Kind key of the object created; must be in permissions.create."},
		"Create.body":          {"description": "The object: a map with apiVersion, kind (matching create.kind) and metadata.name or metadata.generateName; its namespace is the object's. Sees input."},
		"Shell.command":        {"description": "Must be in permissions.commands. Runs without a shell."},
		"Shell.args":           {"description": "Arguments; $NAME, $NAMESPACE, $CONTEXT, $COL-<NAME>, … are expanded per argument."},
		"Shell.background":     {"description": "Run without a dock tab and report the exit status and the last lines of output."},
		"Patch.type":           enum(patchTypes),
		"Input.name":           {"pattern": identRe.String()},
		"Input.type":           enum(inputTypes),
		"Input.options":        {"description": "The choices of an enum input."},
		// The subresources data source, since 0.2.22.
		"Permissions.readSubresources": {"items": map[string]any{"type": "string", "pattern": subresourcePermRe.String()},
			"description": `GET subresources a kind's subresources may read: kind key + "/" + subresource, e.g. kubevirt.io/VirtualMachineInstance/guestosinfo. Since 0.2.22 (set minAppVersion).`},
		"Kind.subresources":       {"propertyNames": map[string]any{"pattern": identRe.String()}, "description": "GET subresources of the object for panels, read as subresources.<name> (absent when the call fails). Since 0.2.22 (set minAppVersion)."},
		"SubresourceRead.name":    {"pattern": subresourceNameRe.String(), "description": `The subresource, e.g. guestosinfo; kind key + "/" + name must be in permissions.readSubresources.`},
		"SubresourceRead.group":   {"description": "The API group serving it (default: the object's), e.g. subresources.kubevirt.io."},
		"SubresourceRead.version": {"description": "Its API version (default: the object's)."},
		"SubresourceRead.when":    {"description": "bool: make the call only when true (e.g. the VMI is running). Can't read now, related, metrics or subresources."},
		// The chart block, since 0.2.26.
		"Block.label": {"description": "bar: the text beside the bar; chart: the chart's title."},
		"Block.series": {"maxItems": chartSeriesLimit, "description": "chart: the PromQL range queries it draws (since 0.2.26: needs permissions.prometheus and minAppVersion 0.2.26). " +
			"format: number (default), percent (a 0–1 ratio), bytes, bytesPerSecond or cores."},
		"Block.events":          {"description": "chart: mark the object's events on the time axis."},
		"Block.max":             {"description": "bar: a number, the bar's full length; chart: a number, drawn as a faint ceiling line (e.g. a VM's memory)."},
		"ChartSeries.label":     {"description": "Names the series (legend, \"now\" readout); default the chart's label."},
		"ChartSeries.labelFrom": {"pattern": identRe.String(), "description": "A label of the result whose value names each series (after label, when both are set), for a query returning several."},
		"ChartSeries.query":     {"description": "string: the PromQL range query. May read rateWindow (\"2m\" for a 1h window: at least 4 steps and 2m), object, ns, context and variables; not now, related or metrics."},
		"ChartSeries.metric":    {"pattern": identRe.String(), "description": "One of the kind's metrics: its query (and instance), run as a range query."},
		"ChartSeries.instance":  {"description": "The Prometheus instance (namespace/name or name; default: the default one)."},
		"ChartSeries.style":     map[string]any{"enum": chartStyles, "description": "data (default): a series of the chart; line or dashed: a reference line (a limit, a request), drawn faint and left out of the readout."},
	}
}

// unionOf is a's values, then b's that a lacks.
func unionOf(a, b []string) []string {
	out := slices.Clone(a)
	for _, x := range b {
		if !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}

// JSONSchema is plugin.yaml's JSON Schema (draft 2020-12).
func JSONSchema() []byte {
	g := &schemaGen{defs: map[string]any{}, extra: schemaField()}
	root := g.object(reflect.TypeFor[Manifest]())
	root["$schema"] = "https://json-schema.org/draft/2020-12/schema"
	root["$id"] = SchemaURL
	root["title"] = "k8sman plugin (plugin.yaml, " + APIVersion + ")"
	root["description"] = "A k8sman runtime plugin. See docs/PLUGINS.md. CEL fields are strings; `k8sman-server plugin validate` checks them."
	g.defs["Severity"] = map[string]any{"enum": severities, "description": "The names a severity expression returns."}
	root["$defs"] = g.defs
	b, _ := json.MarshalIndent(root, "", "  ")
	return append(b, '\n')
}

type schemaGen struct {
	defs  map[string]any
	extra map[string]map[string]any
}

var (
	itemsType = reflect.TypeFor[items]()
	celDesc   = "CEL expression."
)

// typeSchema is the schema of a field of type t.
func (g *schemaGen) typeSchema(t reflect.Type) map[string]any {
	switch {
	case t == exprType:
		return map[string]any{"type": "string", "description": celDesc}
	case t == itemsType:
		return map[string]any{
			"description": "fields and badges: a list of items; chips and links: a CEL expression.",
			"oneOf": []any{
				map[string]any{"type": "array"}, // of FieldItem or BadgeItem: see the block type rules
				map[string]any{"type": "string", "description": celDesc},
			},
		}
	}
	switch t.Kind() {
	case reflect.Pointer:
		return g.typeSchema(t.Elem())
	case reflect.String:
		return map[string]any{"type": "string"}
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Int:
		return map[string]any{"type": "integer"}
	case reflect.Slice:
		return map[string]any{"type": "array", "items": g.typeSchema(t.Elem())}
	case reflect.Map:
		return map[string]any{"type": "object", "additionalProperties": g.typeSchema(t.Elem())}
	case reflect.Struct:
		name := t.Name()
		if _, ok := g.defs[name]; !ok {
			g.defs[name] = nil // placeholder against recursion
			g.defs[name] = g.object(t)
		}
		return map[string]any{"$ref": "#/$defs/" + name}
	}
	return map[string]any{}
}

// object is the schema of struct t: its yaml fields, nothing else.
func (g *schemaGen) object(t reflect.Type) map[string]any {
	props := map[string]any{}
	for i := range t.NumField() {
		f := t.Field(i)
		tag, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
		if tag == "" || tag == "-" {
			continue
		}
		s := g.typeSchema(f.Type)
		for k, v := range g.extra[t.Name()+"."+tag] {
			if k == "description" && s["description"] == celDesc {
				v = celDesc + " " + v.(string)
			}
			s[k] = v
		}
		if _, isRef := s["$ref"]; isRef && len(s) > 1 {
			s = map[string]any{"allOf": []any{map[string]any{"$ref": s["$ref"]}}, "description": s["description"]}
		}
		props[tag] = s
	}
	out := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if req := schemaRequired[t.Name()]; req != nil {
		out["required"] = req
	}
	switch t.Name() {
	case "ChartSeries":
		out["oneOf"] = []any{map[string]any{"required": []string{"query"}}, map[string]any{"required": []string{"metric"}}}
	case "Action":
		var one []any
		for _, k := range []string{"shell", "patch", "subresource", "create"} {
			one = append(one, map[string]any{"required": []string{k}})
		}
		out["oneOf"] = one
	case "Block":
		var rules []any
		for _, typ := range slices.Sorted(func(yield func(string) bool) {
			for k := range blockFields {
				if !yield(k) {
					return
				}
			}
		}) {
			then := map[string]any{"propertyNames": map[string]any{"enum": append([]string{"type", "when"}, blockFields[typ]...)}}
			// items: a list of FieldItem or BadgeItem, or a CEL expression.
			switch typ {
			case "fields":
				then["properties"] = map[string]any{"items": g.typeSchema(reflect.TypeFor[[]FieldItem]())}
			case "badges":
				then["properties"] = map[string]any{"items": g.typeSchema(reflect.TypeFor[[]BadgeItem]())}
			case "chips", "links":
				then["properties"] = map[string]any{"items": map[string]any{"type": "string"}}
			}
			rules = append(rules, map[string]any{
				"if":   map[string]any{"properties": map[string]any{"type": map[string]any{"const": typ}}, "required": []string{"type"}},
				"then": then,
			})
		}
		out["allOf"] = rules
	}
	return out
}
