package cquery

import (
	"bufio"
	"context"
	"fmt"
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
	list_pb "bonanza.build/pkg/proto/encoding/protorecord/list"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"
	model_core_pb "bonanza.build/pkg/proto/model/core"
	"bonanza.build/pkg/storage/object"

	"github.com/buildbarn/bb-storage/pkg/filesystem/path"
)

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

	evaluation := commands_build.Evaluate(logger, &args.CommonFlags, workspacePath, "cquery", func(currentPackage label.CanonicalPackage) model_core_pb.TopLevelAnyView {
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
				SetIncludeImplicitDeps(true),
		)
	})

	w := bufio.NewWriter(os.Stdout)
	if err := printConfiguredQueryResult(context.Background(), evaluation, args.CqueryFlags.Output, w); err != nil {
		logger.Fatal(formatted.Textf("Failed to print cquery result: %s", err))
	}
	if err := w.Flush(); err != nil {
		logger.Fatal(formatted.Textf("Failed to write cquery result: %s", err))
	}
}

func formatTargetLabel(labelStr, configuration string) string {
	if configuration == "" || configuration == "none" {
		return labelStr
	}
	if len(configuration) > 7 {
		configuration = configuration[:7]
	}
	return fmt.Sprintf("%s (%s)", labelStr, configuration)
}

// printConfiguredQueryResult writes the configured targets contained in
// the value of a ConfiguredQueryResult to a writer.
func printConfiguredQueryResult(ctx context.Context, evaluation *commands_build.Evaluation, output arguments.CqueryOutput, w *bufio.Writer) error {
	opaqueValue, err := evaluation.GetRequestedValue(ctx)
	if err != nil {
		return err
	}
	cqueryResult, err := model_core.UnmarshalOpaque(opaqueValue, model_core.NewViewUnmarshaler[model_analysis_pb.ConfiguredQueryResult_ValueView]())
	if err != nil {
		return fmt.Errorf("failed to unmarshal value: %w", err)
	}

	parsedObjectPoolIngester := evaluation.GetParsedObjectPoolIngester()
	analysisEncoder := evaluation.GetAnalysisEncoder()
	targetReader := model_parser.LookupParsedObjectReader(
		parsedObjectPoolIngester,
		model_parser.NewChainedObjectParser(
			model_parser.NewEncodedObjectParser[object.LocalReference](analysisEncoder),
			model_parser.NewProtoObjectParser[object.LocalReference, list_pb.ListView[model_analysis_pb.ConfiguredQueryTargetListView]](),
		),
	)
	fileReader := model_parser.LookupParsedObjectReader(
		parsedObjectPoolIngester,
		model_parser.NewChainedObjectParser(
			model_parser.NewEncodedObjectParser[object.LocalReference](analysisEncoder),
			model_parser.NewProtoObjectParser[object.LocalReference, list_pb.ListView[model_analysis_pb.ConfiguredQueryFilePathListView]](),
		),
	)

	var errIter error
	switch output {
	case arguments.CqueryOutput_Label, arguments.CqueryOutput_LabelKind:
		for target := range btree.AllLeaves(ctx, targetReader, model_core.Nested(cqueryResult.Decay(), cqueryResult.Message.GetTargets()), &errIter) {
			formattedLabel := formatTargetLabel(target.Message.GetLabel(), target.Message.GetConfiguration())
			if output == arguments.CqueryOutput_LabelKind {
				_, err = fmt.Fprintln(w, target.Message.GetKind(), formattedLabel)
			} else {
				_, err = fmt.Fprintln(w, formattedLabel)
			}
			if err != nil {
				return err
			}
		}
	case arguments.CqueryOutput_Files:
		for file := range btree.AllLeaves(ctx, fileReader, model_core.Nested(cqueryResult.Decay(), cqueryResult.Message.GetFiles()), &errIter) {
			if _, err := fmt.Fprintln(w, file.Message.GetValue()); err != nil {
				return err
			}
		}
	default:
		panic("unknown cquery output format")
	}
	return errIter
}
