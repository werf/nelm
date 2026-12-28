package spec

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/itchyny/gojq"
	"github.com/samber/lo"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	helmchart "github.com/werf/nelm/v2/pkg/helm/pkg/chart"
	"github.com/werf/nelm/v2/pkg/log"
)

const (
	PatchTypeJQ PatchType = "jq"

	jqDebugContextVariable = "$__nelm_debug_context"
	jqDebugFunction        = "_nelm_debug"
	// patchesFileName is the conventional name of a chart-shipped patches file.
	patchesFileName   = "patches.yaml"
	resourcesVariable = "$Resources"
)

var (
	undefinedVariableRegexp = regexp.MustCompile(`variable not defined: (\$\w+)`)
	jqDebugDefinition       = lo.Must(gojq.Parse(`def debug: ` + jqDebugFunction + `(` + jqDebugContextVariable + `); .`)).FuncDefs[0]
)

// PatchType is the transform kind of patch.
type PatchType string

// PatchesFile is the on-disk format of a patches file.
type PatchesFile struct {
	DiffPatches   []Patch `json:"diffPatches,omitempty"`
	RenderPatches []Patch `json:"renderPatches,omitempty"`
}

// Patches are patch rules grouped by the point at which they are applied.
type Patches struct {
	// Diff rules affect ONLY drift detection: the transform is applied identically
	// to the live and the dry-apply object before they are compared, so
	// normalized-away fields never produce a diff. They never change what is
	// rendered or applied.
	Diff []Patch
	// Render rules are applied to the rendered resources, so they do change what is
	// released and applied to the cluster.
	Render []Patch
}

// CompiledPatches are Patches with their jq programs compiled.
type CompiledPatches struct {
	Diff   []*CompiledPatch
	Render []*CompiledPatch
}

// Patch is a jq transform applied to every resource its matcher matches.
type Patch struct {
	// Match chooses which resources this rule applies to. An empty matcher
	// matches every resource.
	Match ResourceMatcher `json:"match,omitempty"`
	// Type is the transform kind. Only "jq" is supported; empty defaults to "jq".
	Type PatchType `json:"type,omitempty"`
	// Patch is the jq program: it receives the whole raw resource object and must
	// return exactly one object.
	Patch string `json:"patch,omitempty"`
	// chartScope, when set, constrains this rule to resources originating in the
	// given chart subtree (a FilePath prefix). Set internally for chart-shipped rules
	// only: rules from anywhere else scope themselves through Match.Charts.
	chartScope string
}

// RenderContext is what the chart's templates saw, exposed to render patches as
// the jq variables $Values, $Release, $Chart and $Capabilities. A rule shipped by
// a subchart gets that subchart's own Values and Chart, matching what its
// templates saw; Subcharts is keyed by chart path. $Resources is not part of it:
// the resources are only known when the rules are applied.
type RenderContext struct {
	Capabilities interface{}
	Chart        interface{}
	Release      interface{}
	Subcharts    map[string]SubchartContext
	Values       interface{}
}

// jqVariables returns the jq variable names and their values in matching order,
// from one place so the two cannot drift apart. chartScope selects a subchart's
// own Values and Chart, so a rule shipped by a subchart sees what that
// subchart's templates saw. Values are normalized because Helm types hold Go
// values such as int64 and structs, which gojq rejects.
func (c RenderContext) jqVariables(chartScope string) ([]string, []interface{}, error) {
	chart, chartValues := c.Chart, c.Values
	if subchart, ok := c.Subcharts[chartScope]; ok {
		chart, chartValues = subchart.Chart, subchart.Values
	}

	sources := []interface{}{chartValues, c.Release, chart, c.Capabilities}
	names := renderContextVariableNames()

	values := make([]interface{}, 0, len(sources))
	for i, source := range sources {
		value, err := toJQValue(source)
		if err != nil {
			return nil, nil, fmt.Errorf("normalize %s: %w", names[i], err)
		}

		values = append(values, value)
	}

	return names, values, nil
}

// SubchartContext is the part of the render context that differs per subchart.
type SubchartContext struct {
	Chart  interface{}
	Values interface{}
}

// CompiledPatch is a Patch with its jq program compiled once, ready to match and
// transform many resources.
type CompiledPatch struct {
	chartScope string
	code       *gojq.Code
	matcher    ResourceMatcher
	// readsResources is set when the program text mentions $Resources: only such a rule is bound the
	// resources snapshot, so it is the only one worth building it for. In jq a variable name can
	// only be spelled literally, so a rule that reads $Resources is never missed; one that merely
	// mentions it in a string or a comment just costs a snapshot nobody reads.
	readsResources bool
	variables      []interface{}
}

// Match reports whether the rule matches the resource. namespace is the
// resource's true namespace (empty only for cluster-scoped resources), passed in
// because ResourceMeta.Namespace is blanked for release-namespace resources.
func (c *CompiledPatch) Match(resMeta *ResourceMeta, namespace string) bool {
	if !resourceInChartScope(c.chartScope, resMeta.FilePath) {
		return false
	}

	// Match against the resource's true namespace, not the blanked meta value.
	scoped := *resMeta
	scoped.Namespace = namespace

	return c.matcher.Match(&scoped)
}

// transform runs the compiled jq program over a deep copy of the object and
// returns the single object output. Zero, multiple, or non-object output is an
// error, and a jq panic is recovered into an error; the input is never mutated.
func (c *CompiledPatch) transform(ctx context.Context, unstruct *unstructured.Unstructured, debugPrefix string) (result *unstructured.Unstructured, err error) {
	// Unstructured stores integers as int64, which gojq rejects; round-trip
	// through JSON with UseNumber so numbers reach gojq as json.Number.
	input, err := toJQValue(unstruct.Object)
	if err != nil {
		return nil, fmt.Errorf("normalize resource for jq: %w", err)
	}

	defer func() {
		if r := recover(); r != nil {
			result = nil
			err = fmt.Errorf("jq program panicked: %v", r)
		}
	}()

	debug := func(value interface{}) {
		if !log.FromContext(ctx).AcceptLevel(ctx, log.DebugLevel) {
			return
		}

		var message string

		separator := " "
		if text, ok := value.(string); ok {
			message = text
		} else {
			data := lo.Must(gojq.Marshal(value))
			switch value.(type) {
			case map[string]interface{}, []interface{}:
				message, separator = string(data), "\n"

				var indented bytes.Buffer
				if err := json.Indent(&indented, data, "", "  "); err != nil {
					log.FromContext(ctx).Warn(ctx, "%s: cannot pretty-print debug value: %v; using compact JSON", debugPrefix, err)
				} else {
					message = indented.String()
				}
			default:
				message = string(data)
			}
		}

		log.FromContext(ctx).Debug(ctx, "%s:%s%s", debugPrefix, separator, message)
	}
	variables := append([]interface{}{debug}, c.variables...)
	iter := c.code.RunWithContext(ctx, input, variables...)

	first, ok := iter.Next()
	if !ok {
		return nil, fmt.Errorf("jq program produced no output, want exactly one object")
	}

	if err, ok := first.(error); ok {
		return nil, fmt.Errorf("run jq program: %w", err)
	}

	if _, ok := iter.Next(); ok {
		return nil, fmt.Errorf("jq program produced more than one output, want exactly one object")
	}

	if _, ok := first.(map[string]interface{}); !ok {
		return nil, fmt.Errorf("jq program output is %T, want an object", first)
	}

	obj, err := fromJQOutput(first)
	if err != nil {
		return nil, fmt.Errorf("convert jq output for resource: %w", err)
	}

	return &unstructured.Unstructured{Object: obj}, nil
}

// The last variable of a render rule is the $Resources slot, see compilePatches.
func (c *CompiledPatch) withResources(resources interface{}) *CompiledPatch {
	if !c.readsResources {
		return c
	}

	bound := *c
	bound.variables = slices.Clone(c.variables)
	bound.variables[len(bound.variables)-1] = resources

	return &bound
}

type ApplyPatchesOptions struct {
	// DiffSide labels the live or dry-apply resource in debug output; empty omits the qualifier.
	DiffSide string
}

// ApplyPatches runs matching diff rules in order and returns a transformed deep
// copy; the input is never mutated. namespace is the resource's true namespace.
// Use BuildRenderPatchedResourceSpecs for render rules.
func ApplyPatches(ctx context.Context, patches []*CompiledPatch, resMeta *ResourceMeta, namespace string, unstruct *unstructured.Unstructured, opts ApplyPatchesOptions) (*unstructured.Unstructured, error) {
	subject := "resource"
	if opts.DiffSide != "" {
		subject = opts.DiffSide + " version of resource"
	}

	result := unstruct
	transformed := false

	for i, patch := range patches {
		if !patch.Match(resMeta, namespace) {
			continue
		}

		debugPrefix := fmt.Sprintf("Applying diff patch #%d to %s %q", i+1, subject, resMeta.IDHuman())

		out, err := patch.transform(ctx, result, debugPrefix)
		if err != nil {
			return nil, fmt.Errorf("apply patch #%d: %w", i+1, err)
		}

		result = out
		transformed = true
	}

	if !transformed {
		return unstruct.DeepCopy(), nil
	}

	return result, nil
}

// CollectChartPatches returns every chart-shipped patches.yaml rule in the chart
// tree, ordered leaf-first and each constrained to its own chart subtree.
func CollectChartPatches(chart helmchart.Accessor) (Patches, error) {
	if chart == nil {
		return Patches{}, nil
	}

	chartPath := chart.ChartFullPath()

	var patches Patches

	for _, dep := range chart.Dependencies() {
		depAccessor, err := helmchart.NewAccessor(dep)
		if err != nil {
			return Patches{}, fmt.Errorf("access subchart of %q: %w", chartPath, err)
		}

		depPatches, err := CollectChartPatches(depAccessor)
		if err != nil {
			return Patches{}, fmt.Errorf("collect subchart patches: %w", err)
		}

		patches.Diff = append(patches.Diff, depPatches.Diff...)
		patches.Render = append(patches.Render, depPatches.Render...)
	}

	var own Patches
	for _, f := range chart.Files() {
		if f.Name != patchesFileName {
			continue
		}

		ownPatches, err := parsePatchesFile(f.Data)
		if err != nil {
			return Patches{}, fmt.Errorf("read %s of chart %q: %w", patchesFileName, chartPath, err)
		}

		own = ownPatches

		break
	}

	for i := range own.Diff {
		own.Diff[i].chartScope = chartPath
	}

	for i := range own.Render {
		own.Render[i].chartScope = chartPath
	}

	patches.Diff = append(patches.Diff, own.Diff...)
	patches.Render = append(patches.Render, own.Render...)

	return patches, nil
}

// CompilePatches compiles patch rules, returning an error on the first invalid
// regexp, unsupported type, empty patch body, or invalid jq program.
func CompilePatches(patches []Patch) ([]*CompiledPatch, error) {
	return compilePatches(patches, nil)
}

// CompileRenderPatches compiles render patches, additionally exposing the render
// context as the jq variables $Values, $Release, $Chart and $Capabilities, and
// $Resources, which the caller binds to the rendered resources when applying
// the rules. Diff patches are compiled without them, so a diff patch
// referencing one fails to compile.
func CompileRenderPatches(patches []Patch, renderContext RenderContext) ([]*CompiledPatch, error) {
	return compilePatches(patches, &renderContext)
}

// LoadPatchesFiles reads and parses the given patches file paths, returning their
// rules concatenated in order.
func LoadPatchesFiles(paths []string) (Patches, error) {
	var patches Patches
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return Patches{}, fmt.Errorf("read patches file %q: %w", path, err)
		}

		filePatches, err := parsePatchesFile(data)
		if err != nil {
			return Patches{}, fmt.Errorf("patches file %q: %w", path, err)
		}

		patches.Diff = append(patches.Diff, filePatches.Diff...)
		patches.Render = append(patches.Render, filePatches.Render...)
	}

	return patches, nil
}

func compilePatches(patches []Patch, renderContext *RenderContext) ([]*CompiledPatch, error) {
	if len(patches) == 0 {
		return nil, nil
	}

	compiled := make([]*CompiledPatch, 0, len(patches))
	for i, patch := range patches {
		var (
			names          []string
			values         []interface{}
			readsResources bool
		)

		if renderContext != nil {
			var err error
			if names, values, err = renderContext.jqVariables(patch.chartScope); err != nil {
				return nil, fmt.Errorf("compile patch #%d: %w", i+1, err)
			}

			names = append(names, resourcesVariable)
			values = append(values, nil) // $Resources is bound when the rule is applied, see withResources
			readsResources = strings.Contains(patch.Patch, resourcesVariable)
		}

		c, err := compilePatch(patch, names, values)
		if err != nil {
			return nil, fmt.Errorf("compile patch #%d: %w", i+1, err)
		}

		c.readsResources = readsResources
		compiled = append(compiled, c)
	}

	return compiled, nil
}

func compilePatch(patch Patch, variableNames []string, variableValues []interface{}) (*CompiledPatch, error) {
	patchType := patch.Type
	if patchType == "" {
		patchType = PatchTypeJQ
	}

	if patchType != PatchTypeJQ {
		return nil, fmt.Errorf("unsupported patch type %q, only %q is supported", patch.Type, PatchTypeJQ)
	}

	if strings.TrimSpace(patch.Patch) == "" {
		return nil, fmt.Errorf("patch program is empty")
	}

	if err := patch.Match.Validate(); err != nil {
		return nil, fmt.Errorf("invalid matcher: %w", err)
	}

	query, err := gojq.Parse(patch.Patch)
	if err != nil {
		return nil, fmt.Errorf("parse jq program: %w", err)
	}

	// gojq callbacks do not receive RunWithContext's context. A lexical binding
	// carries an execution-local callback without exposing ctx to jq programs.
	query.FuncDefs = append([]*gojq.FuncDef{jqDebugDefinition}, query.FuncDefs...)

	code, err := gojq.Compile(query,
		gojq.WithVariables(append([]string{jqDebugContextVariable}, variableNames...)),
		gojq.WithFunction(jqDebugFunction, 1, 1, jqDebug),
	)
	if err != nil {
		if len(variableNames) == 0 {
			if name, found := undefinedRenderOnlyVariable(err); found {
				return nil, fmt.Errorf("compile jq program: %s is only available in renderPatches, because diff patches also run on rollback and uninstall, where nothing is rendered: %w", name, err)
			}
		}

		return nil, fmt.Errorf("compile jq program: %w", err)
	}

	return &CompiledPatch{chartScope: patch.chartScope, code: code, matcher: patch.Match, variables: variableValues}, nil
}

// undefinedRenderOnlyVariable reports which variable only render patches get a jq program
// referenced, when that is why compiling it failed. The name is matched whole, so an unrelated
// $ValuesFoo is not mistaken for $Values.
func undefinedRenderOnlyVariable(compileErr error) (string, bool) {
	match := undefinedVariableRegexp.FindStringSubmatch(compileErr.Error())
	if match == nil || !lo.Contains(renderOnlyVariables(), match[1]) {
		return "", false
	}

	return match[1], true
}

func fromJQOutput(value interface{}) (map[string]interface{}, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("marshal: %w", err)
	}

	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()

	var decoded interface{}
	if err := dec.Decode(&decoded); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}

	result, err := normalizeNumbers(decoded)
	if err != nil {
		return nil, fmt.Errorf("normalize jq output numbers: %w", err)
	}

	normalized, ok := result.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("jq program output is not an object")
	}

	return normalized, nil
}

func renderOnlyVariables() []string {
	return append(renderContextVariableNames(), resourcesVariable)
}

func jqDebug(value interface{}, args []interface{}) interface{} {
	if debug, ok := args[0].(func(interface{})); ok {
		debug(value)
	}

	return value
}

func normalizeNumbers(value interface{}) (interface{}, error) {
	switch v := value.(type) {
	case map[string]interface{}:
		for key, elem := range v {
			normalized, err := normalizeNumbers(elem)
			if err != nil {
				return nil, err
			}

			v[key] = normalized
		}

		return v, nil
	case []interface{}:
		for i, elem := range v {
			normalized, err := normalizeNumbers(elem)
			if err != nil {
				return nil, err
			}

			v[i] = normalized
		}

		return v, nil
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return i, nil
		}

		if s := v.String(); !strings.ContainsAny(s, ".eE") {
			return nil, fmt.Errorf("integer %s overflows int64 and cannot be represented exactly", s)
		}

		if f, err := v.Float64(); err == nil {
			return f, nil
		}

		return nil, fmt.Errorf("number %s cannot be represented as int64 or float64", v.String())
	default:
		return value, nil
	}
}

// parsePatchesFile parses a patches file into its patch rules. Unknown top-level
// keys are rejected so typos and unsupported kinds fail loudly.
func parsePatchesFile(data []byte) (Patches, error) {
	var file PatchesFile
	if err := yaml.UnmarshalStrict(data, &file); err != nil {
		return Patches{}, fmt.Errorf("parse patches file: %w", err)
	}

	return Patches{Diff: file.DiffPatches, Render: file.RenderPatches}, nil
}

func renderContextVariableNames() []string {
	return []string{"$Values", "$Release", "$Chart", "$Capabilities"}
}

func resourceInChartScope(chartPath, filePath string) bool {
	if chartPath == "" {
		return true
	}

	return filePath == chartPath || strings.HasPrefix(filePath, chartPath+"/")
}

func toJQValue(value interface{}) (interface{}, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("marshal: %w", err)
	}

	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()

	var out interface{}
	if err := dec.Decode(&out); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}

	return out, nil
}
