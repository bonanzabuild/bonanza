package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"unicode"

	"bonanza.build/pkg/encoding/protorecord/reflection"
	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/core/btree"
	"bonanza.build/pkg/model/core/spill"
	model_evaluation "bonanza.build/pkg/model/evaluation"
	"bonanza.build/pkg/model/render"
	list_pb "bonanza.build/pkg/proto/encoding/protorecord/list"
	messagetype_pb "bonanza.build/pkg/proto/encoding/protorecord/messagetype"
	model_core_pb "bonanza.build/pkg/proto/model/core"
	model_evaluation_pb "bonanza.build/pkg/proto/model/evaluation"
	model_starlark_pb "bonanza.build/pkg/proto/model/starlark"
	"bonanza.build/pkg/storage/object"

	"github.com/buildbarn/bb-storage/pkg/util"

	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	g "maragu.dev/gomponents"
	h "maragu.dev/gomponents/html"
)

const (
	// diffContextLines is the number of unchanged lines to display
	// around the ones that differ.
	diffContextLines = 3

	// maximumDependencyDiffLines is the maximum number of lines that a
	// diff of the value of a dependency may have for it to be displayed
	// on the page of the key that depends on it.
	maximumDependencyDiffLines = 10

	// diffLookupConcurrency is the number of dependencies whose
	// evaluations are looked up in parallel.
	diffLookupConcurrency = 32

	// maximumConfigurationObjects is the maximum number of objects of
	// a single configuration that are read to determine how similar it
	// is to other configurations.
	maximumConfigurationObjects = 100
)

// configurationObjectType is the name of the type of objects that hold
// the configurations of targets.
var configurationObjectType = messagetype_pb.Name((list_pb.ListView[model_starlark_pb.BuildSettingOverrideListView]{}).Type())

// evaluationLocation refers to the evaluation of a key that is part of
// the outcomes of a build.
type evaluationLocation struct {
	list model_core.Decodable[object.LocalReference]
	// The final components of the URL of the page displaying the
	// evaluation. The last one is the key, while the ones before it
	// are references of keys whose graphlets contain the key.
	keyPath []string
}

// parseOtherReference parses the reference of an object with which
// another one should be compared. It is either the URL of a page
// displaying the object, or just its reference. Any components of the
// URL that follow the reference are returned as well.
func parseOtherReference(namespace object.Namespace, page, s string) (model_core.Decodable[object.LocalReference], []string, error) {
	var bad model_core.Decodable[object.LocalReference]
	reference := strings.TrimSpace(s)
	var suffix []string
	if _, components, ok := strings.Cut(reference, "/"+page+"/"); ok {
		components, _, _ = strings.Cut(components, "#")
		components, _, _ = strings.Cut(components, "?")
		fields := strings.Split(components, "/")
		if len(fields) < 4 {
			return bad, nil, status.Errorf(codes.InvalidArgument, "URL does not refer to an %s", page)
		}
		if fields[0] != namespace.InstanceName.AsURLSafeComponent() || fields[1] != namespace.ReferenceFormat.ToProto().String() {
			return bad, nil, status.Error(codes.InvalidArgument, "URL uses a different instance name or reference format")
		}
		reference = fields[2]
		suffix = fields[3:]
	}
	parsedReference, err := model_core.NewDecodableLocalReferenceFromString(namespace.ReferenceFormat, reference)
	if err != nil {
		return bad, nil, util.StatusWrapWithCode(err, codes.InvalidArgument, "Invalid reference")
	}
	return parsedReference, suffix, nil
}

// getURL returns the URL of the page displaying the evaluation,
// relative to that of a page that is stored at a given depth.
func (el *evaluationLocation) getURL(rootPath string, namespace object.Namespace) string {
	return path.Join(append(
		[]string{
			rootPath,
			"evaluation",
			namespace.InstanceName.AsURLSafeComponent(),
			namespace.ReferenceFormat.ToProto().String(),
			model_core.DecodableLocalReferenceToString(el.list),
		},
		el.keyPath...,
	)...)
}

// renderDiffForm renders a form that is displayed on the evaluation and
// object pages, which can be used to compare what is displayed with that
// of another build.
//
// The form is submitted using POST, as URLs provided by the user may
// contain encryption keys. These should not end up in access logs.
func renderDiffForm(title, action, placeholder string, hiddenInputs ...g.Node) g.Node {
	return h.Div(
		h.Class("card bg-base-200 w-full p-4 shadow"),
		h.H1(
			h.Class("card-title text-2xl mb-4"),
			g.Text(title),
		),
		h.Form(append(
			hiddenInputs,
			h.Method("post"),
			h.Action(action),
			h.Textarea(
				h.Class("font-mono textarea w-full"),
				h.Name("other"),
				h.Rows("3"),
				h.Required(),
				h.Placeholder(placeholder),
			),
			h.Div(
				h.Class("card-actions justify-end mt-4"),
				h.Button(h.Class("btn btn-primary"), g.Text("Compare")),
			),
		)...),
	)
}

func getDiffFormAction(rootPath, page string, reference model_core.Decodable[object.GlobalReference], suffix ...string) string {
	return path.Join(append(
		[]string{
			rootPath,
			page,
			reference.Value.InstanceName.AsURLSafeComponent(),
			reference.Value.GetReferenceFormat().ToProto().String(),
			model_core.DecodableLocalReferenceToString(model_core.CopyDecodable(reference, reference.Value.LocalReference)),
		},
		suffix...,
	)...)
}

func renderEvaluationDiffForm(list model_core.Decodable[object.GlobalReference], keyPath []string) g.Node {
	return renderDiffForm(
		"Compare with another build",
		getDiffFormAction(strings.Repeat("../", len(keyPath)-1)+"../../../..", "evaluation_diff", list),
		"URL of an evaluation, or reference of an evaluations list",
		h.Input(h.Type("hidden"), h.Name("key"), h.Value(strings.Join(keyPath, "/"))),
	)
}

func renderObjectDiffForm(reference model_core.Decodable[object.GlobalReference], objectType string) g.Node {
	return renderDiffForm(
		"Compare with another object",
		getDiffFormAction("../../../..", "object_diff", reference, url.PathEscape(objectType)),
		"URL or reference of an object of the same type",
	)
}

// diffQuery contains the query parameters of the page that displays the
// differences between two evaluations.
type diffQuery struct {
	key      []string
	other    string
	otherKey []string
	format   string
}

func (dq *diffQuery) encode() string {
	v := url.Values{
		"key":       {strings.Join(dq.key, "/")},
		"other":     {dq.other},
		"other_key": {strings.Join(dq.otherKey, "/")},
	}
	if dq.format != "" {
		v.Set("format", dq.format)
	}
	return v.Encode()
}

// graphletLevel is a list of evaluations that may contain the
// evaluations of a key or its dependencies.
type graphletLevel struct {
	// The references of the keys whose graphlets need to be traversed
	// to obtain the list.
	keyPath     []string
	evaluations evaluationsList
}

// graphletLevels contains the lists of evaluations in which the
// evaluation of a key or its dependencies can be found, ordered from
// outermost to innermost.
type graphletLevels []graphletLevel

// findGraphletInLevels looks up the graphlet of a key. As keys may be
// hoisted, all lists are searched, starting with the innermost one. It
// also returns the index of the list in which the key was found.
func (er *evaluationsReader) findGraphletInLevels(ctx context.Context, levels graphletLevels, keyReference object.LocalReference) (model_core.Message[model_evaluation_pb.GraphletView, object.LocalReference], int, error) {
	for i, level := range slices.Backward(levels) {
		graphlet, err := er.findGraphlet(ctx, level.evaluations, keyReference)
		if err != nil || graphlet.IsSet() {
			return graphlet, i, err
		}
	}
	return model_core.Message[model_evaluation_pb.GraphletView, object.LocalReference]{}, -1, nil
}

// diffSide holds the state of one of the two evaluations that are being
// compared.
type diffSide struct {
	list         model_core.Decodable[object.LocalReference]
	reader       *evaluationsReader
	key          model_core.TopLevelMessage[model_core_pb.TopLevelAnyView, object.LocalReference]
	keyReference object.LocalReference
	evaluation   model_core.Message[model_evaluation_pb.EvaluationView, object.LocalReference]
	// Lists of evaluations in which evaluations of dependencies can
	// be found.
	levels graphletLevels
}

func parseDiffKey(referenceFormat object.ReferenceFormat, key string) (model_core.TopLevelMessage[model_core_pb.TopLevelAnyView, object.LocalReference], error) {
	keyBytes, err := base64.RawURLEncoding.DecodeString(key)
	if err != nil {
		return model_core.TopLevelMessage[model_core_pb.TopLevelAnyView, object.LocalReference]{}, util.StatusWrapWithCode(err, codes.InvalidArgument, "Invalid key")
	}
	return model_core.UnmarshalTopLevelMessage(referenceFormat, keyBytes, model_core.NewViewUnmarshaler[model_core_pb.TopLevelAnyView]())
}

// openDiffSide looks up the evaluation of a key.
func (s *BrowserService) openDiffSide(ctx context.Context, namespace object.Namespace, location evaluationLocation, cookie *browserCookie) (*diffSide, error) {
	key, err := parseDiffKey(namespace.ReferenceFormat, location.keyPath[len(location.keyPath)-1])
	if err != nil {
		return nil, err
	}
	keyReference, err := model_core.ComputeTopLevelMessageReference(key, namespace.ReferenceFormat)
	if err != nil {
		return nil, err
	}
	reader, evaluations, err := s.openEvaluationsList(
		ctx,
		model_core.CopyDecodable(location.list, namespace.InstanceName.WithLocalReference(location.list.Value)),
		cookie,
	)
	if err != nil {
		return nil, err
	}
	side := &diffSide{
		list:         location.list,
		reader:       reader,
		key:          key,
		keyReference: keyReference,
		levels:       graphletLevels{{evaluations: evaluations}},
	}

	parents := location.keyPath[:len(location.keyPath)-1]
	for _, parent := range parents {
		parentReferenceBytes, err := base64.RawURLEncoding.DecodeString(parent)
		if err != nil {
			return nil, util.StatusWrapWithCode(err, codes.InvalidArgument, "Invalid reference of parent key")
		}
		parentReference, err := namespace.ReferenceFormat.NewLocalReference(parentReferenceBytes)
		if err != nil {
			return nil, util.StatusWrapWithCode(err, codes.InvalidArgument, "Invalid reference of parent key")
		}
		graphlet, err := reader.findGraphlet(ctx, side.levels[len(side.levels)-1].evaluations, parentReference)
		if err != nil {
			return nil, err
		}
		if !graphlet.IsSet() {
			return nil, fmt.Errorf("parent %s cannot be found in evaluations list", parent)
		}
		side.levels, err = reader.enterGraphlet(ctx, side.levels, parentReference, graphlet)
		if err != nil {
			return nil, err
		}
	}

	graphlet, levelIndex, err := reader.findGraphletInLevels(ctx, side.levels, keyReference)
	if err != nil {
		return nil, err
	}
	if !graphlet.IsSet() {
		return nil, errors.New("key is not part of the build. If it is a key that was requested, provide the URL of its evaluation instead of just the reference of the evaluations list")
	}
	side.evaluation, err = model_evaluation.GraphletGetEvaluation(ctx, reader.graphlet, graphlet)
	if err != nil {
		return nil, err
	}
	side.levels, err = reader.enterGraphlet(ctx, side.levels[:levelIndex+1], keyReference, graphlet)
	return side, err
}

// enterGraphlet returns the lists of evaluations that need to be
// searched to obtain evaluations of dependencies of a key, given the ones
// that need to be searched to obtain the evaluation of the key itself.
func (er *evaluationsReader) enterGraphlet(ctx context.Context, levels graphletLevels, keyReference object.LocalReference, graphlet model_core.Message[model_evaluation_pb.GraphletView, object.LocalReference]) (graphletLevels, error) {
	evaluations, err := er.getNestedEvaluations(ctx, graphlet)
	if err != nil {
		return nil, err
	}
	if evaluations.Message.Len() == 0 {
		return levels, nil
	}
	return append(slices.Clip(levels), graphletLevel{
		keyPath: append(
			slices.Clip(levels[len(levels)-1].keyPath),
			base64.RawURLEncoding.EncodeToString(keyReference.GetRawReference()),
		),
		evaluations: evaluations,
	}), nil
}

// getValue returns the value that is part of an evaluation. If the
// evaluation failed, false is returned.
func getValue(evaluation model_core.Message[model_evaluation_pb.EvaluationView, object.LocalReference]) (model_core.TopLevelMessage[[]byte, object.LocalReference], bool, error) {
	value := evaluation.Message.GetValue()
	if !value.IsSet() {
		return model_core.TopLevelMessage[[]byte, object.LocalReference]{}, false, nil
	}
	flattened, err := model_core.FlattenOpaque(model_core.Nested(evaluation, value))
	return flattened, true, err
}

func valuesEqual(a, b model_core.TopLevelMessage[[]byte, object.LocalReference]) bool {
	degree := a.OutgoingReferences.GetDegree()
	if degree != b.OutgoingReferences.GetDegree() || !slices.Equal(a.Message, b.Message) {
		return false
	}
	for i := range degree {
		if a.OutgoingReferences.GetOutgoingReference(i) != b.OutgoingReferences.GetOutgoingReference(i) {
			return false
		}
	}
	return true
}

// diffDependency is a dependency of the key for which an evaluation is
// displayed.
type diffDependency struct {
	key           model_core.TopLevelMessage[model_core_pb.TopLevelAnyView, object.LocalReference]
	reference     object.LocalReference
	keyPath       []string
	hasEvaluation bool
	hasValue      bool
	value         model_core.TopLevelMessage[[]byte, object.LocalReference]
}

// getDependencies returns the keys of all variable dependencies that are
// part of an evaluation.
func (er *evaluationsReader) getDependencies(ctx context.Context, evaluation model_core.Message[model_evaluation_pb.EvaluationView, object.LocalReference], referenceFormat object.ReferenceFormat) ([]*diffDependency, error) {
	keys, err := spill.GetList(ctx, er.evaluation, evaluation, model_evaluation_pb.EvaluationView.GetDirectVariableDependencyKeys)
	if err != nil {
		return nil, err
	}
	var dependencies []*diffDependency
	var errIter error
	for dependencyKey := range btree.AllLeaves(ctx, er.keys, keys, &errIter) {
		key, err := model_core.FlattenAny(dependencyKey)
		if err != nil {
			return nil, err
		}
		reference, err := model_core.ComputeTopLevelMessageReference(key, referenceFormat)
		if err != nil {
			return nil, err
		}
		dependencies = append(dependencies, &diffDependency{key: key, reference: reference})
	}
	return dependencies, errIter
}

// loadValue looks up the value of a dependency.
func (ds *diffSide) loadValue(ctx context.Context, dependency *diffDependency) error {
	graphlet, levelIndex, err := ds.reader.findGraphletInLevels(ctx, ds.levels, dependency.reference)
	if err != nil {
		return err
	}
	if !graphlet.IsSet() {
		levelIndex = 0
	}
	dependency.keyPath = append(
		slices.Clone(ds.levels[levelIndex].keyPath),
		base64.RawURLEncoding.EncodeToString(model_core.MarshalTopLevelMessage(dependency.key)),
	)
	if !graphlet.IsSet() {
		return nil
	}
	evaluation, err := model_evaluation.GraphletGetEvaluation(ctx, ds.reader.graphlet, graphlet)
	if err != nil {
		return err
	}
	dependency.hasEvaluation = true
	dependency.value, dependency.hasValue, err = getValue(evaluation)
	return err
}

// configurationFeaturesReader obtains the build settings that are part
// of configurations of targets, so that it can be determined how similar
// keys that refer to them are.
type configurationFeaturesReader struct {
	context      context.Context
	service      *BrowserService
	instanceName object.InstanceName
	cookie       *browserCookie
	cache        map[model_core.Decodable[object.LocalReference]][]string
}

func (cr *configurationFeaturesReader) getFeatures(reference model_core.Decodable[object.LocalReference]) []string {
	if features, ok := cr.cache[reference]; ok {
		return features
	}
	var features []string
	renderer := newMessageRenderer(cr.service.registry, "", new(reference.Value.GetReferenceFormat()), false)
	queue := []model_core.Decodable[object.LocalReference]{reference}
	for i := 0; i < len(queue) && i < maximumConfigurationObjects; i++ {
		doc, _, err := cr.service.loadObjectDoc(
			cr.context,
			model_core.CopyDecodable(queue[i], cr.instanceName.WithLocalReference(queue[i].Value)),
			configurationObjectType,
			renderer,
			cr.cookie,
		)
		if err != nil {
			// The encoder needed to decode the object may
			// not be known. Merely compare the reference.
			features = append(features, model_core.DecodableLocalReferenceToString(queue[i]))
			continue
		}
		lines, links := getDocFeatures(doc)
		features = append(features, lines...)
		queue = append(queue, links...)
	}
	cr.cache[reference] = features
	return features
}

// getDocFeatures returns the lines of a document, and references of any
// configurations contained in it. Lines that contain references to
// configurations are omitted, as callers should use the features of the
// configuration instead.
func getDocFeatures(doc render.Doc) ([]string, []model_core.Decodable[object.LocalReference]) {
	var lines []string
	var configurations []model_core.Decodable[object.LocalReference]
	for _, block := range render.Layout(doc, render.LayoutOptions{BreakGroups: true}) {
		isConfiguration := false
		for _, segment := range block.Segments {
			if link := segment.Link; link != nil && link.ObjectType == configurationObjectType {
				isConfiguration = true
				configurations = append(configurations, link.Reference)
			}
		}
		if !isConfiguration {
			lines = append(lines, render.PlainText([]render.Block{block}, " "))
		}
	}
	return lines, configurations
}

// loadObjectDoc downloads an object and converts the message contained
// in it to a document. It returns the index of the encoder that was used
// to decode it, or -1 if it could not be decoded.
func (s *BrowserService) loadObjectDoc(ctx context.Context, reference model_core.Decodable[object.GlobalReference], messageName string, mr *messageRenderer, cookie *browserCookie) (render.Doc, int, error) {
	contents, err := s.objectDownloader.DownloadObject(ctx, reference.Value)
	if err != nil {
		return nil, -1, fmt.Errorf("failed to download object: %w", err)
	}
	decoded, encoderIndex, err := decodeObject(model_core.CopyDecodable(reference, contents), cookie.recentlyObservedEncoders)
	if err != nil {
		return nil, -1, err
	}
	unmarshaler, err := model_core.NewDynamicMessageUnmarshalerFromName(s.registry, messageName)
	if err != nil {
		return nil, encoderIndex, fmt.Errorf("invalid message type %#v: %w", messageName, err)
	}
	message, err := unmarshaler.Unmarshal(decoded, contents.GetDegree())
	if err != nil {
		return nil, encoderIndex, fmt.Errorf("failed to unmarshal message: %w", err)
	}
	return mr.renderer.TopLevelMessage(model_core.NewTopLevelMessage(message, contents)), encoderIndex, nil
}

// getKeyDoc converts a key to a document. The type of the key is
// rendered as "@type".
func (mr *messageRenderer) getKeyDoc(key model_core.TopLevelMessage[model_core_pb.TopLevelAnyView, object.LocalReference]) render.Doc {
	message, err := mr.renderer.Registry.DynamicMessageFromView(messagetype_pb.Name(key.Message.Type()), key.Message)
	if err != nil {
		return render.Styled(render.RoleError, err.Error())
	}
	return mr.renderer.TopLevelMessage(model_core.NewTopLevelMessage(message, key.OutgoingReferences))
}

// getValueDoc converts a value to a document. Values are stored without
// type information, meaning that the type is derived from that of the
// key.
func (mr *messageRenderer) getValueDoc(key model_core.TopLevelMessage[model_core_pb.TopLevelAnyView, object.LocalReference], value model_core.TopLevelMessage[[]byte, object.LocalReference]) render.Doc {
	descriptor, err := model_evaluation.GetValueMessageDescriptor(mr.renderer.Registry, key.Message.GetType().String())
	var message reflection.DynamicMessage
	if err == nil {
		message, err = model_core.NewDynamicMessageUnmarshaler(descriptor).Unmarshal(value.Message, value.OutgoingReferences.GetDegree())
	}
	if err != nil {
		return render.Styled(render.RoleError, err.Error())
	}
	return mr.renderer.TopLevelMessage(model_core.NewTopLevelMessage(message, value.OutgoingReferences))
}

func newDocDiff(a, b render.Doc) render.Diff {
	options := render.LayoutOptions{BreakGroups: true}
	return render.NewDiff(render.Layout(a, options), render.Layout(b, options))
}

// renderDiff converts a diff to HTML. If two references to objects of
// the same type differ, a link is added to a page that displays the
// differences between these objects.
func (mr *messageRenderer) renderDiff(diff render.Diff) []g.Node {
	var nodes []g.Node
	for _, hunk := range diff.GetHunks(diffContextLines) {
		if hunk.SkippedCount > 0 {
			nodes = append(nodes, h.Div(
				h.Class("text-gray-500"),
				g.Textf("  ⋯ %d unchanged line(s)", hunk.SkippedCount),
			))
		}
		for _, line := range hunk.Lines {
			nodes = append(nodes, mr.renderDiffLine(line))
		}
	}
	return []g.Node{h.Div(append([]g.Node{h.Class("message-diff")}, nodes...)...)}
}

func (mr *messageRenderer) renderDiffLine(line render.DiffLine) g.Node {
	marker, class := "  ", ""
	switch line.Operation {
	case render.DiffRemoved:
		marker, class = "- ", "message-diff-removed"
	case render.DiffAdded:
		marker, class = "+ ", "message-diff-added"
	case render.DiffModified:
		marker, class = "~ ", "message-diff-modified"
	}
	nodes := []g.Node{
		g.If(class != "", h.Class(class)),
		// If the line is too long, indent the text that is
		// wrapped a bit further than the start of the line.
		h.Style(fmt.Sprintf("padding-left: %dch; text-indent: -%dch", 4*line.Indent+6, 4*line.Indent+6)),
		g.Text(marker + strings.Repeat("    ", line.Indent)),
	}
	for i, cell := range line.Cells {
		if i > 0 {
			nodes = append(nodes, g.Text("  "))
		}
		for _, segment := range cell {
			segmentNodes := mr.renderSegments([]render.Segment{segment.Segment})
			switch {
			case line.Operation != render.DiffModified || segment.Operation == render.DiffEqual:
				nodes = append(nodes, segmentNodes...)
			case segment.Operation == render.DiffRemoved:
				nodes = append(nodes, h.Del(segmentNodes...))
			case segment.Operation == render.DiffAdded:
				nodes = append(nodes, h.Ins(segmentNodes...))
			default:
				if segment.Text == "" {
					// Separate it from the descriptions
					// preceding it.
					nodes = append(nodes, g.Text(" "))
				}
				nodes = append(nodes, mr.renderReplacedReference(segment))
			}
		}
	}
	return h.Div(nodes...)
}

// renderReplacedReference renders a reference that was replaced by
// another one. If the objects are of the same type, it links to a page
// that displays their differences.
func (mr *messageRenderer) renderReplacedReference(segment render.DiffSegment) g.Node {
	a, b, sameType := segment.GetLinks()

	// If the reference has a description that is the same for both
	// objects (e.g., the name of a file), highlight the description.
	if segment.Text == segment.Previous.Text && strings.ContainsFunc(segment.Text, func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsDigit(r)
	}) {
		if sameType {
			class := "link link-accent message-diff-reference"
			if segment.Secret {
				class += " secret"
			}
			return h.A(
				h.Class(class),
				h.Href(mr.getObjectDiffURL(a, b)),
				g.Text(segment.Text),
			)
		}
		return h.Span(append(
			[]g.Node{h.Class("message-diff-reference")},
			mr.renderSegments([]render.Segment{segment.Segment})...,
		)...)
	}

	// As references are long and not human readable, these are only
	// displayed when hovering.
	title := g.If(
		segment.Text != segment.Previous.Text,
		h.Title(strings.Trim(segment.Previous.Text, "\"")+" → "+strings.Trim(segment.Text, "\"")),
	)
	text := g.Text("[different reference]")
	if sameType {
		return h.A(
			h.Class("link link-accent message-diff-reference"),
			h.Href(mr.getObjectDiffURL(a, b)),
			title,
			text,
		)
	}
	return h.Span(h.Class("message-diff-reference"), title, text)
}

// getObjectDiffURL returns the URL of the page that displays the
// differences between two objects.
func (mr *messageRenderer) getObjectDiffURL(a, b render.LinkTarget) string {
	return path.Join(
		mr.objectDiffPath,
		model_core.DecodableLocalReferenceToString(a.Reference),
		url.PathEscape(a.ObjectType),
	) + "?" + url.Values{
		"other":  {model_core.DecodableLocalReferenceToString(b.Reference)},
		"format": {mr.linkFormat},
	}.Encode()
}

// newDiffRenderer creates a renderer of messages for pages displaying
// differences, given the path of the root of the site.
func (s *BrowserService) newDiffRenderer(rootPath string, namespace object.Namespace, pretty bool) *messageRenderer {
	namespacePath := path.Join(namespace.InstanceName.AsURLSafeComponent(), namespace.ReferenceFormat.ToProto().String())
	mr := newMessageRenderer(s.registry, path.Join(rootPath, "object", namespacePath), &namespace.ReferenceFormat, pretty)
	mr.objectDiffPath = path.Join(rootPath, "object_diff", namespacePath)
	return mr
}

// renderDiffTotals renders the number of lines that were removed,
// modified, and added, using a format similar to "git diff --stat".
func renderDiffTotals(diff *render.Diff) g.Node {
	var totals []string
	for _, total := range []struct {
		count  int
		noun   string
		symbol string
	}{
		{diff.RemovedCount, "deletion", "-"},
		{diff.ModifiedCount, "change", "~"},
		{diff.AddedCount, "insertion", "+"},
	} {
		if total.count == 1 {
			totals = append(totals, fmt.Sprintf("1 %s(%s)", total.noun, total.symbol))
		} else if total.count > 1 {
			totals = append(totals, fmt.Sprintf("%d %ss(%s)", total.count, total.noun, total.symbol))
		}
	}
	if len(totals) == 0 {
		// The messages differ, but not in a way that is visible.
		totals = append(totals, "No visible changes")
	}
	return h.Span(h.Class("font-mono text-sm"), g.Text(strings.Join(totals, ", ")))
}

func getCurrentFormat(r *http.Request) (int, string) {
	formatParameter := r.URL.Query().Get("format")
	for i, format := range evaluationFormats {
		if format.queryParameter == formatParameter {
			return i, formatParameter
		}
	}
	return len(evaluationFormats) - 1, ""
}

// renderDiffPage renders a page that displays the differences between
// two evaluations or objects. The cards containing the properties of the
// references have buttons for navigating to pages that only display the
// first and second evaluation or object, respectively.
func (s *BrowserService) renderDiffPage(w http.ResponseWriter, title, referenceTitle, objectType string, a, b model_core.Decodable[object.GlobalReference], urlA, urlB string, encoderUsed bool, cookie *browserCookie, body []g.Node) g.Node {
	setCookie(w, cookie)
	renderViewButton := func(url string) g.Node {
		return h.A(h.Class("btn btn-primary btn-sm"), h.Href(url), g.Text("View"))
	}
	return renderPage(title, []g.Node{
		h.Div(
			h.Class("flex w-full space-x-4 p-4"),
			h.Div(append(
				[]g.Node{
					h.Class("flex flex-col w-1/3 space-y-4"),
					// Use the same colors as the ones in which
					// removed and added text is displayed.
					renderReferenceCard("First "+referenceTitle, renderViewButton(urlA), a, objectType, "message-diff-first"),
					renderReferenceCard("Second "+referenceTitle, renderViewButton(urlB), b, objectType, "message-diff-second"),
				},
				renderEncoderSelector(s.registry, a, cookie.recentlyObservedEncoders, encoderUsed)...,
			)...),
			h.Div(append(
				[]g.Node{h.Class("card bg-base-200 message-contents w-2/3 p-4 shadow")},
				body...,
			)...),
		),
	})
}

// doObjectDiff displays the differences between two objects containing a
// message of the same type.
func (s *BrowserService) doObjectDiff(w http.ResponseWriter, r *http.Request) (g.Node, error) {
	referenceA, err := getReferenceFromRequest(r)
	if err != nil {
		return nil, err
	}
	namespace := referenceA.Value.GetNamespace()
	messageName := r.PathValue("type")

	if r.Method == http.MethodPost {
		// Request originated from renderObjectDiffForm().
		other, suffix, err := parseOtherReference(namespace, "object", r.PostFormValue("other"))
		if err != nil {
			return nil, err
		}
		if len(suffix) > 0 {
			if otherType, err := url.PathUnescape(suffix[0]); err != nil || otherType != messageName {
				return nil, status.Error(codes.InvalidArgument, "Objects have different types")
			}
		}
		query := url.Values{"other": {model_core.DecodableLocalReferenceToString(other)}}
		http.Redirect(w, r, r.URL.EscapedPath()+"?"+query.Encode(), http.StatusSeeOther)
		return nil, nil
	}

	otherReference := r.URL.Query().Get("other")
	localReferenceB, err := model_core.NewDecodableLocalReferenceFromString(namespace.ReferenceFormat, otherReference)
	if err != nil {
		return nil, util.StatusWrapWithCode(err, codes.InvalidArgument, "Invalid reference of other object")
	}
	referenceB := model_core.CopyDecodable(localReferenceB, namespace.InstanceName.WithLocalReference(localReferenceB.Value))

	formatIndex, _ := getCurrentFormat(r)
	formatTabs := make([][]g.Node, 0, len(evaluationFormats))
	for _, format := range evaluationFormats {
		formatTabs = append(formatTabs, []g.Node{
			h.Href("?" + url.Values{"other": {otherReference}, "format": {format.queryParameter}}.Encode()),
			g.Text(format.name),
		})
	}

	mr := s.newDiffRenderer("../../../..", namespace, evaluationFormats[formatIndex].pretty)
	cookie := getEncodersFromRequest(r)
	encoderUsed := false
	var content []g.Node
	docA, encoderIndex, err := s.loadObjectDoc(r.Context(), referenceA, messageName, mr, cookie)
	if err == nil {
		// Place the encoder that was used at the front, so that
		// it is also the one that is tried first for the other
		// object, which was likely created the same way.
		cookie.useEncoderAtIndex(encoderIndex)
		encoderUsed = true
		var docB render.Doc
		docB, _, err = s.loadObjectDoc(r.Context(), referenceB, messageName, mr, cookie)
		if err == nil {
			content = mr.renderDocDiff(docA, docB)
		}
	}
	if err != nil {
		content = renderErrorAlert(err)
	}
	if encoderUsed {
		cookie.addObservedEncoders(mr.observedEncoders)
	}

	return s.renderDiffPage(
		w,
		"Differences between objects of type "+s.getShortTypeName(messageName),
		"object reference",
		messageName,
		referenceA,
		referenceB,
		mr.getObjectURL(model_core.CopyDecodable(referenceA, referenceA.Value.LocalReference), messageName),
		mr.getObjectURL(localReferenceB, messageName),
		encoderUsed,
		cookie,
		[]g.Node{
			h.H1(h.Class("card-title text-2xl mb-4"), g.Text("Differences between payloads")),
			renderTabsLiftWithNeutralContent(formatTabs, formatIndex, content),
		},
	), nil
}

// renderDocDiff renders the differences between two documents that were
// created from messages that are not identical.
func (mr *messageRenderer) renderDocDiff(a, b render.Doc) []g.Node {
	diff := newDocDiff(a, b)
	if !diff.HasChanges() {
		return []g.Node{g.Text("The messages differ, but not in a way that is visible in this format.")}
	}
	return mr.renderDiff(diff)
}

// dependencyDiffGroup is a group of dependencies that are displayed in
// the same section of the page.
type dependencyDiffGroup struct {
	title string
	// The class of the border of the cards. The colors are identical
	// to the ones used to display differences: red and green for
	// dependencies that are only part of the first and second build,
	// and yellow for ones that were changed.
	borderClass string
	cards       []g.Node
}

// doEvaluationDiff displays the differences between the evaluations of
// two keys. Dependencies of these keys are matched up, so that it is
// possible to track down why the values differ.
func (s *BrowserService) doEvaluationDiff(w http.ResponseWriter, r *http.Request) (g.Node, error) {
	listA, err := getReferenceFromRequest(r)
	if err != nil {
		return nil, err
	}
	namespace := listA.Value.GetNamespace()

	if r.Method == http.MethodPost {
		// Request originated from renderEvaluationDiffForm(). Redirect to
		// the URL of the page, leaving out any encryption keys
		// that are part of the URL that was provided.
		keyPath := strings.Split(r.PostFormValue("key"), "/")
		otherList, otherKeyPath, err := parseOtherReference(namespace, "evaluation", r.PostFormValue("other"))
		if err != nil {
			return nil, err
		}
		if len(otherKeyPath) == 0 {
			// Only the reference of the outcomes was
			// provided. Look up the same key.
			otherKeyPath = keyPath[len(keyPath)-1:]
		}
		query := diffQuery{
			key:      keyPath,
			other:    model_core.DecodableLocalReferenceToString(otherList),
			otherKey: otherKeyPath,
		}
		http.Redirect(w, r, r.URL.EscapedPath()+"?"+query.encode(), http.StatusSeeOther)
		return nil, nil
	}

	formatIndex, formatParameter := getCurrentFormat(r)
	values := r.URL.Query()
	query := diffQuery{
		key:      strings.Split(values.Get("key"), "/"),
		other:    values.Get("other"),
		otherKey: strings.Split(values.Get("other_key"), "/"),
		format:   formatParameter,
	}
	localListB, err := model_core.NewDecodableLocalReferenceFromString(namespace.ReferenceFormat, query.other)
	if err != nil {
		return nil, util.StatusWrapWithCode(err, codes.InvalidArgument, "Invalid reference of other evaluations list")
	}
	listB := model_core.CopyDecodable(localListB, namespace.InstanceName.WithLocalReference(localListB.Value))
	formatTabs := make([][]g.Node, 0, len(evaluationFormats))
	for _, format := range evaluationFormats {
		formatQuery := query
		formatQuery.format = format.queryParameter
		formatTabs = append(formatTabs, []g.Node{
			h.Href("?" + formatQuery.encode()),
			g.Text(format.name),
		})
	}

	const rootPath = "../../.."
	ctx := r.Context()
	cookie := getEncodersFromRequest(r)
	mr := s.newDiffRenderer(rootPath, namespace, evaluationFormats[formatIndex].pretty)
	encoderUsed := false
	locationA := evaluationLocation{list: model_core.CopyDecodable(listA, listA.Value.LocalReference), keyPath: query.key}
	locationB := evaluationLocation{list: localListB, keyPath: query.otherKey}
	formatSuffix := "?format=" + mr.linkFormat
	renderBody := func(title string, body []g.Node) g.Node {
		return s.renderDiffPage(
			w,
			title,
			"evaluations list reference",
			"",
			listA,
			listB,
			locationA.getURL(rootPath, namespace)+formatSuffix,
			locationB.getURL(rootPath, namespace)+formatSuffix,
			encoderUsed,
			cookie,
			body,
		)
	}
	renderError := func(err error) g.Node {
		return renderBody("Differences between evaluations", renderErrorAlert(err))
	}

	sideA, err := s.openDiffSide(ctx, namespace, locationA, cookie)
	if err != nil {
		return renderError(fmt.Errorf("first evaluation: %w", err)), nil
	}
	encoderUsed = true
	sideB, err := s.openDiffSide(ctx, namespace, locationB, cookie)
	if err != nil {
		return renderError(fmt.Errorf("second evaluation: %w", err)), nil
	}

	pairs, dependenciesA, dependenciesB, err := s.pairDependencies(ctx, namespace, sideA, sideB, cookie)
	if err != nil {
		return renderError(fmt.Errorf("failed to compare dependencies: %w", err)), nil
	}
	valueNodes, valuesDiffer, err := mr.renderValueDiff(sideA, sideB)
	if err != nil {
		return renderError(err), nil
	}

	changed := dependencyDiffGroup{title: "Different values", borderClass: "message-diff-changed"}
	referencesOnly := dependencyDiffGroup{title: "Values that only differ in the objects they reference", borderClass: "message-diff-changed"}
	onlyA := dependencyDiffGroup{title: "Only part of the first build", borderClass: "message-diff-first"}
	onlyB := dependencyDiffGroup{title: "Only part of the second build", borderClass: "message-diff-second"}
	differentKeys := dependencyDiffGroup{title: "Different keys, but identical values", borderClass: "message-diff-changed"}
	identical := dependencyDiffGroup{title: "Identical"}

	for _, pair := range pairs {
		if pair.A < 0 || pair.B < 0 {
			group, side, dependencies, index := &onlyA, sideA, dependenciesA, pair.A
			if pair.A < 0 {
				group, side, dependencies, index = &onlyB, sideB, dependenciesB, pair.B
			}
			location := evaluationLocation{list: side.list, keyPath: dependencies[index].keyPath}
			group.cards = append(group.cards, renderDependencyCard(
				group.borderClass,
				location.getURL(rootPath, namespace)+"?format="+evaluationFormats[formatIndex].queryParameter,
				mr.renderDoc(mr.getKeyDoc(dependencies[index].key)),
				nil,
				nil,
			))
			continue
		}

		a, b := dependenciesA[pair.A], dependenciesB[pair.B]
		dependencyQuery := diffQuery{key: a.keyPath, other: query.other, otherKey: b.keyPath, format: formatParameter}
		sameKey := a.reference == b.reference
		var keyNodes []g.Node
		if sameKey {
			keyNodes = mr.renderDoc(mr.getKeyDoc(a.key))
		} else {
			keyNodes = mr.renderDocDiff(mr.getKeyDoc(a.key), mr.getKeyDoc(b.key))
		}

		group := &changed
		var state g.Node
		var valueNodes []g.Node
		switch {
		case !a.hasEvaluation || !b.hasEvaluation:
			state = g.Text("Evaluation not available")
		case a.hasValue != b.hasValue:
			state = g.Text("Only succeeded in one build")
		case !a.hasValue:
			state = g.Text("Failed in both builds")
		case valuesEqual(a.value, b.value):
			group = &differentKeys
			if sameKey {
				group = &identical
			}
		default:
			diff := newDocDiff(mr.getValueDoc(a.key, a.value), mr.getValueDoc(b.key, b.value))
			if diff.OnlyReferencesDiffer {
				group = &referencesOnly
			}
			state = h.Span(h.Class("text-sm"), g.Text("Value: "), renderDiffTotals(&diff))
			if diff.HasChanges() {
				lineCount := 0
				for _, hunk := range diff.GetHunks(diffContextLines) {
					lineCount += len(hunk.Lines)
				}
				if lineCount <= maximumDependencyDiffLines {
					valueNodes = mr.renderDiff(diff)
				}
			}
		}
		group.cards = append(group.cards, renderDependencyCard(group.borderClass, "?"+dependencyQuery.encode(), keyNodes, state, valueNodes))
	}

	keyDocA, keyDocB := mr.getKeyDoc(sideA.key), mr.getKeyDoc(sideB.key)
	keyNodes := mr.renderDoc(keyDocA)
	if sideA.keyReference != sideB.keyReference {
		keyNodes = mr.renderDocDiff(keyDocA, keyDocB)
	}
	body := []g.Node{
		h.H1(h.Class("card-title text-2xl mb-4"), g.Text("Differences between evaluations")),
		h.H2(h.Class("text-xl my-2"), g.Text("Key")),
		h.Div(h.Class("my-2"), renderTabsLiftWithNeutralContent(formatTabs, formatIndex, keyNodes)),
		h.H2(h.Class("text-xl my-2"), g.Text("Value")),
	}
	if valuesDiffer && sideA.keyReference == sideB.keyReference && len(identical.cards) == len(pairs) {
		body = append(body, renderWarningAlert("The value differs, even though the key and all of its variable dependencies are identical. This is where a difference between the builds originates.")...)
	}
	body = append(body, h.Div(h.Class("my-2"), renderTabsLiftWithNeutralContent(formatTabs, formatIndex, valueNodes)))
	body = append(body, h.H2(h.Class("text-xl my-2"), g.Text("Dependencies")))
	if len(pairs) == 0 {
		body = append(body, renderWarningAlert("Neither of the keys has any variable dependencies.")...)
	}
	for _, group := range []*dependencyDiffGroup{&changed, &onlyA, &onlyB, &referencesOnly, &differentKeys, &identical} {
		if len(group.cards) > 0 {
			body = append(body, h.Details(append(
				[]g.Node{
					g.Attr("open"),
					h.Summary(h.Class("text-xl my-2"), g.Textf("%s (%d)", group.title, len(group.cards))),
				},
				group.cards...,
			)...))
		}
	}

	cookie.addObservedEncoders(mr.observedEncoders)
	return renderBody("Differences between evaluations of "+sideA.key.Message.GetType().ShortString(), body), nil
}

// renderValueDiff renders the differences between the values of the keys
// that are displayed on the page. It returns whether these differ.
func (mr *messageRenderer) renderValueDiff(sideA, sideB *diffSide) ([]g.Node, bool, error) {
	valueA, hasValueA, err := getValue(sideA.evaluation)
	if err != nil {
		return nil, false, fmt.Errorf("failed to obtain first value: %w", err)
	}
	valueB, hasValueB, err := getValue(sideB.evaluation)
	if err != nil {
		return nil, false, fmt.Errorf("failed to obtain second value: %w", err)
	}
	switch {
	case !hasValueA && !hasValueB:
		return []g.Node{g.Text("Failed in both builds")}, false, nil
	case !hasValueA:
		return append([]g.Node{renderDiffState(g.Text("Only succeeded in the second build"))}, mr.renderDoc(mr.getValueDoc(sideB.key, valueB))...), true, nil
	case !hasValueB:
		return append([]g.Node{renderDiffState(g.Text("Only succeeded in the first build"))}, mr.renderDoc(mr.getValueDoc(sideA.key, valueA))...), true, nil
	case valuesEqual(valueA, valueB):
		return mr.renderDoc(mr.getValueDoc(sideA.key, valueA)), false, nil
	}
	docA, docB := mr.getValueDoc(sideA.key, valueA), mr.getValueDoc(sideB.key, valueB)
	diff := newDocDiff(docA, docB)
	if !diff.HasChanges() {
		return mr.renderDocDiff(docA, docB), true, nil
	}
	return append([]g.Node{renderDiffState(renderDiffTotals(&diff))}, mr.renderDiff(diff)...), true, nil
}

// renderDiffState renders a line that is displayed above a key or value,
// describing in which way evaluations differ.
func renderDiffState(state g.Node) g.Node {
	return h.Div(h.Class("mb-4"), state)
}

// renderDependencyCard renders a card containing the key of a
// dependency, and a button for navigating to it. If provided, a
// description of how the evaluations differ is displayed below the key,
// followed by the differences between the values.
func renderDependencyCard(borderClass, href string, keyNodes []g.Node, state g.Node, valueNodes []g.Node) g.Node {
	return h.Div(slices.Concat(
		[]g.Node{
			h.Class(strings.TrimSpace("block card my-2 p-4 bg-neutral text-neutral-content font-mono h-auto! overflow-x-auto " + borderClass)),
			h.A(h.Class("btn btn-primary btn-square float-right"), h.Href(href), g.Text("↗")),
		},
		keyNodes,
		[]g.Node{
			g.Iff(state != nil, func() g.Node { return h.Div(h.Class("mt-4"), state) }),
			g.If(len(valueNodes) > 0, h.Div(append([]g.Node{h.Class("mt-4")}, valueNodes...)...)),
		},
	)...)
}

// pairDependencies matches up the dependencies of two keys, and loads
// their values.
func (s *BrowserService) pairDependencies(ctx context.Context, namespace object.Namespace, sideA, sideB *diffSide, cookie *browserCookie) ([]model_evaluation.KeyPair, []*diffDependency, []*diffDependency, error) {
	featuresReader := configurationFeaturesReader{
		context:      ctx,
		service:      s,
		instanceName: namespace.InstanceName,
		cookie:       cookie,
		cache:        map[model_core.Decodable[object.LocalReference]][]string{},
	}
	renderer := newMessageRenderer(s.registry, "", &namespace.ReferenceFormat, false)
	load := func(side *diffSide) ([]*diffDependency, []model_evaluation.PairableKey, error) {
		dependencies, err := side.reader.getDependencies(ctx, side.evaluation, namespace.ReferenceFormat)
		if err != nil {
			return nil, nil, err
		}
		keys := make([]model_evaluation.PairableKey, 0, len(dependencies))
		for _, dependency := range dependencies {
			erasedKeyReference, err := model_evaluation.GetErasedKeyReference(dependency.key, namespace.ReferenceFormat)
			if err != nil {
				return nil, nil, err
			}
			keys = append(keys, model_evaluation.PairableKey{
				KeyReference:       dependency.reference,
				ErasedKeyReference: erasedKeyReference,
				KeyType:            dependency.key.Message.GetType().String(),
				GetFeatures: func() []string {
					features, configurations := getDocFeatures(renderer.getKeyDoc(dependency.key))
					for _, configuration := range configurations {
						features = append(features, featuresReader.getFeatures(configuration)...)
					}
					return features
				},
			})
		}
		return dependencies, keys, nil
	}
	dependenciesA, keysA, err := load(sideA)
	if err != nil {
		return nil, nil, nil, err
	}
	dependenciesB, keysB, err := load(sideB)
	if err != nil {
		return nil, nil, nil, err
	}

	group, groupCtx := errgroup.WithContext(ctx)
	group.SetLimit(diffLookupConcurrency)
	for _, side := range []struct {
		side         *diffSide
		dependencies []*diffDependency
	}{{sideA, dependenciesA}, {sideB, dependenciesB}} {
		for _, dependency := range side.dependencies {
			group.Go(func() error { return side.side.loadValue(groupCtx, dependency) })
		}
	}
	if err := group.Wait(); err != nil {
		return nil, nil, nil, err
	}
	return model_evaluation.PairKeys(keysA, keysB), dependenciesA, dependenciesB, nil
}
