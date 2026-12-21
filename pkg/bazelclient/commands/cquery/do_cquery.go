package cquery

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"bonanza.build/pkg/bazelclient/arguments"
	"bonanza.build/pkg/bazelclient/commands"
	commands_build "bonanza.build/pkg/bazelclient/commands/build"
	"bonanza.build/pkg/bazelclient/formatted"
	"bonanza.build/pkg/bazelclient/logging"
	"bonanza.build/pkg/encoding/protorecord"
	"bonanza.build/pkg/label"
	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/core/btree"
	model_parser "bonanza.build/pkg/model/parser"
	"bonanza.build/pkg/model/render"
	model_starlark "bonanza.build/pkg/model/starlark"
	list_pb "bonanza.build/pkg/proto/encoding/protorecord/list"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"
	model_core_pb "bonanza.build/pkg/proto/model/core"
	model_starlark_pb "bonanza.build/pkg/proto/model/starlark"
	"bonanza.build/pkg/storage/object"

	"github.com/buildbarn/bb-storage/pkg/filesystem/path"

	"golang.org/x/term"
)

// defaultBuildOutputWidth is the maximum width of lines written when
// displaying targets using --output=build, if output is not written to
// a terminal.
const defaultBuildOutputWidth = 80

// DoCquery implements the "bazel cquery" command, which evaluates a
// query expression against configured targets, without executing build
// actions.
func DoCquery(args *arguments.CqueryCommand, workspacePath path.Parser) {
	logger := logging.NewLoggerFromFlags(&args.CommonFlags)
	commands.ValidateInsideWorkspace(logger, "cquery", workspacePath)

	// Like Bazel, accept cquery expressions that are spread across
	// multiple arguments.
	queryString := strings.Join(args.Arguments, " ")
	if queryString == "" {
		logger.Fatal(formatted.Text("Missing cquery expression"))
	}

	// Only request the target detail and files needed for the
	// selected output format.
	output := args.CqueryFlags.Output
	var definitionDetail model_analysis_pb.QueryTarget_DefinitionDetail
	includeFiles := false
	switch output {
	case arguments.CqueryOutput_Label:
		definitionDetail = model_analysis_pb.QueryTarget_NONE
	case arguments.CqueryOutput_LabelKind:
		definitionDetail = model_analysis_pb.QueryTarget_KIND
	case arguments.CqueryOutput_Build:
		definitionDetail = model_analysis_pb.QueryTarget_FULL
	case arguments.CqueryOutput_Files:
		definitionDetail = model_analysis_pb.QueryTarget_NONE
		includeFiles = true
	default:
		panic("unknown cquery output format")
	}

	evaluation := commands_build.Evaluate(logger, &args.CommonFlags, workspacePath, "cquery", commands_build.DefaultWorkspaceStatus, func(currentPackage label.CanonicalPackage) model_core_pb.TopLevelAnyView {
		query, err := label.NewQuery(queryString, currentPackage.AppendTargetPattern)
		if err != nil {
			logger.Fatal(formatted.Textf("Invalid cquery expression: %s", err))
		}
		configurations := commands_build.GetConfigurations(
			currentPackage,
			args.BuildSettingOverrides,
			args.BuildFlags.HostPlatform,
			args.BuildFlags.Platforms,
		)
		return model_core.PackAny(
			(model_analysis_pb.ConfiguredQueryResult_KeyView{}).Type(),
			(&model_analysis_pb.ConfiguredQueryResult_KeyBuilder{}).
				SetQuery(label.QueryToString(query)).
				SetConfigurations(protorecord.BuildRepeatedMessage(configurations...)).
				SetIncludeImplicitDeps(args.CqueryFlags.ImplicitDeps).
				SetDefinitionDetail(definitionDetail).
				SetIncludeFiles(includeFiles),
		)
	})

	// Apply syntax highlighting to targets printed using
	// --output=build, using the same rules as for log messages.
	writeFormatted := formatted.WritePlainText
	switch args.CommonFlags.Color {
	case arguments.Color_Yes:
		writeFormatted = formatted.WriteVT100
	case arguments.Color_Auto:
		if term.IsTerminal(int(os.Stdout.Fd())) {
			writeFormatted = formatted.WriteVT100
		}
	}

	width := defaultBuildOutputWidth
	if terminalWidth, _, err := term.GetSize(int(os.Stdout.Fd())); err == nil && terminalWidth > 0 {
		width = terminalWidth
	}

	w := bufio.NewWriter(os.Stdout)
	count, err := printConfiguredQueryResult(context.Background(), evaluation, output, w, writeFormatted, width)
	if err != nil {
		logger.Fatal(formatted.Textf("Failed to print cquery result: %s", err))
	}
	if err := w.Flush(); err != nil {
		logger.Fatal(formatted.Textf("Failed to write cquery result: %s", err))
	}
	if count == 0 {
		logger.Info(formatted.Text("Empty results"))
	}
}

func formatConfiguredTargetLabel(labelStr, configuration string) string {
	if configuration == "" || configuration == "none" {
		return fmt.Sprintf("%s (null)", labelStr)
	}
	return fmt.Sprintf("%s (%s)", labelStr, configuration)
}

// printConfiguredQueryResult writes the configured targets contained in
// the value of a ConfiguredQueryResult to a writer, using the requested
// output format. It returns the number of targets processed.
func printConfiguredQueryResult(ctx context.Context, evaluation *commands_build.Evaluation, output arguments.CqueryOutput, w *bufio.Writer, writeFormatted func(formatted.Node, io.StringWriter) (int, error), width int) (int, error) {
	opaqueValue, err := evaluation.GetRequestedValue(ctx)
	if err != nil {
		return 0, err
	}
	cqueryResult, err := model_core.UnmarshalOpaque(opaqueValue, model_core.NewViewUnmarshaler[model_analysis_pb.ConfiguredQueryResult_ValueView]())
	if err != nil {
		return 0, fmt.Errorf("failed to unmarshal value: %w", err)
	}

	parsedObjectPoolIngester := evaluation.GetParsedObjectPoolIngester()
	analysisEncoder := evaluation.GetAnalysisEncoder()
	starlarkValueEncoder := evaluation.GetStarlarkValueEncoder()
	targetReader := model_parser.LookupParsedObjectReader(
		parsedObjectPoolIngester,
		model_parser.NewChainedObjectParser(
			model_parser.NewEncodedObjectParser[object.LocalReference](analysisEncoder),
			model_parser.NewProtoObjectParser[object.LocalReference, list_pb.ListView[model_analysis_pb.ConfiguredQueryTargetListView]](),
		),
	)
	listReader := model_parser.LookupParsedObjectReader(
		parsedObjectPoolIngester,
		model_parser.NewChainedObjectParser(
			model_parser.NewEncodedObjectParser[object.LocalReference](starlarkValueEncoder),
			model_parser.NewProtoObjectParser[object.LocalReference, list_pb.ListView[model_starlark_pb.ValueListView]](),
		),
	)
	starlarkRenderer := render.StarlarkRenderer{
		Context: ctx,
		DictReader: model_parser.LookupParsedObjectReader(
			parsedObjectPoolIngester,
			model_parser.NewChainedObjectParser(
				model_parser.NewEncodedObjectParser[object.LocalReference](starlarkValueEncoder),
				model_parser.NewProtoObjectParser[object.LocalReference, list_pb.ListView[model_starlark_pb.Dict_EntryNodeView]](),
			),
		),
		ListReader: listReader,
		TestSuiteTestReader: model_parser.LookupParsedObjectReader(
			parsedObjectPoolIngester,
			model_parser.NewChainedObjectParser(
				model_parser.NewEncodedObjectParser[object.LocalReference](analysisEncoder),
				model_parser.NewProtoObjectParser[object.LocalReference, list_pb.ListView[model_starlark_pb.TestSuite_TestNodeView]](),
			),
		),
		PackageGroupPackageReader: model_parser.LookupParsedObjectReader(
			parsedObjectPoolIngester,
			model_parser.NewChainedObjectParser(
				model_parser.NewEncodedObjectParser[object.LocalReference](starlarkValueEncoder),
				model_parser.NewProtoObjectParser[object.LocalReference, list_pb.ListView[model_starlark_pb.PackageGroup_PackageNodeView]](),
			),
		),
		PackageGroupSubpackagesReader: model_parser.LookupParsedObjectReader(
			parsedObjectPoolIngester,
			model_parser.NewChainedObjectParser(
				model_parser.NewEncodedObjectParser[object.LocalReference](starlarkValueEncoder),
				model_parser.NewProtoObjectParser[object.LocalReference, model_starlark_pb.PackageGroup_SubpackagesView](),
			),
		),
	}

	count := 0
	printedFiles := map[string]struct{}{}
	var errIter error
	for entry := range btree.AllLeaves(ctx, targetReader, model_core.Nested(cqueryResult.Decay(), cqueryResult.Message.GetTargets()), &errIter) {
		target := entry.Message.GetTarget()
		labelStr := target.GetLabel()
		targetLabel, err := label.NewCanonicalLabel(labelStr)
		if err != nil {
			return count, fmt.Errorf("invalid label %#v: %w", labelStr, err)
		}
		configurationComponent, err := model_starlark.ConfigurationReferenceToComponent(
			model_core.Nested(entry, entry.Message.GetConfigurationReference()),
		)
		if err != nil {
			return count, fmt.Errorf("target %#v: failed to format configuration reference: %w", labelStr, err)
		}

		switch output {
		case arguments.CqueryOutput_Label:
			_, err = fmt.Fprintln(w, formatConfiguredTargetLabel(targetLabel.String(), configurationComponent))
		case arguments.CqueryOutput_LabelKind:
			kind, errKind := model_starlark.GetTargetKind(target.GetDefinition())
			if errKind != nil {
				return count, fmt.Errorf("failed to obtain kind of target %#v: %w", labelStr, errKind)
			}
			_, err = fmt.Fprintln(w, kind, formatConfiguredTargetLabel(targetLabel.String(), configurationComponent))
		case arguments.CqueryOutput_Build:
			doc := starlarkRenderer.TargetView(
				targetLabel,
				model_core.Nested(entry, target.GetDefinition()),
				target.GetPublicAttrNames().ToSlice(),
			)
			if _, err = writeFormatted(commands_build.FormatDoc(doc, width, "    "), w); err == nil {
				_, err = w.WriteString("\n")
			}
		case arguments.CqueryOutput_Files:
			depset := entry.Message.GetDefaultInfoFiles()
			if depset.IsSet() {
				var fileErrIter error
				for element := range model_starlark.AllListLeafElementsSkippingDuplicateParents(
					ctx,
					listReader,
					model_core.Nested(entry, depset.GetElements()),
					map[model_core.Decodable[object.LocalReference]]struct{}{},
					&fileErrIter,
				) {
					fileView := element.Message.GetFile()
					if !fileView.IsSet() {
						return count, fmt.Errorf("target %#v: %w", labelStr, errors.New("field \"files\" of DefaultInfo contains an element that is not a File"))
					}
					filePath, errPath := model_starlark.FileGetInputRootPath(model_core.Nested(element, fileView), nil)
					if errPath != nil {
						return count, fmt.Errorf("target %#v: %w", labelStr, errPath)
					}
					if _, ok := printedFiles[filePath]; ok {
						continue
					}
					printedFiles[filePath] = struct{}{}
					if _, err = fmt.Fprintln(w, filePath); err != nil {
						return count, err
					}
				}
				if fileErrIter != nil {
					return count, fmt.Errorf("target %#v: failed to iterate DefaultInfo.files: %w", labelStr, fileErrIter)
				}
			}
		default:
			panic("unknown cquery output format")
		}
		if err != nil {
			return count, err
		}
		count++
	}
	return count, errIter
}
