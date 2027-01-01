package analysis

import (
	"fmt"
	"slices"
	"strings"

	"bonanza.build/pkg/encoding/protorecord"
	"bonanza.build/pkg/label"
	model_core "bonanza.build/pkg/model/core"
	model_starlark "bonanza.build/pkg/model/starlark"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"
	model_starlark_pb "bonanza.build/pkg/proto/model/starlark"
	"bonanza.build/pkg/starlark/eval"
	"bonanza.build/pkg/starlark/unpack"
	"bonanza.build/pkg/storage/object"
)

// actionTools keeps track of the tools that are used by an action.
type actionTools[TReference object.BasicReference, TMetadata model_core.ReferenceMetadata] struct {
	// Executables having runfiles. As executables are always created
	// by the target that provides them, their owners identify the
	// targets from which the runfiles can be obtained.
	executables []model_core.Message[model_starlark_pb.FileView, TReference]
	// Files without runfiles, which can be treated as regular
	// inputs.
	inputs []eval.Value
}

// add a File or FilesToRunProvider that was provided to
// ctx.actions.run() in the form of a tool, and return the File that
// corresponds to its executable.
func (at *actionTools[TReference, TMetadata]) add(rc *targetContext[TReference, TMetadata], thread *eval.Thread, value any) (*model_starlark.File[TReference, TMetadata], error) {
	file, filesToRun, err := rc.getFileOrFilesToRunProvider(thread, value)
	if err != nil {
		return nil, err
	}
	if filesToRun != nil {
		var runfilesFiles, runfilesSymlinks, runfilesRootSymlinks *model_starlark.Depset[TReference, TMetadata]
		if err := unpack.Attrs(
			func(thread *eval.Thread, file **model_starlark.File[TReference, TMetadata]) []unpack.AttrUnpacker {
				return []unpack.AttrUnpacker{
					{Name: "executable", Unpacker: unpack.Bind(file, unpack.Type[*model_starlark.File[TReference, TMetadata]]("File"))},
					{Name: "_runfiles_files", Unpacker: unpack.Bind(&runfilesFiles, unpack.Type[*model_starlark.Depset[TReference, TMetadata]]("depset"))},
					{Name: "_runfiles_symlinks", Unpacker: unpack.Bind(&runfilesSymlinks, unpack.Type[*model_starlark.Depset[TReference, TMetadata]]("depset"))},
					{Name: "_runfiles_root_symlinks", Unpacker: unpack.Bind(&runfilesRootSymlinks, unpack.Type[*model_starlark.Depset[TReference, TMetadata]]("depset"))},
				}
			},
		).UnpackInto(thread, filesToRun, &file); err != nil {
			return nil, err
		}

		for _, runfiles := range []*model_starlark.Depset[TReference, TMetadata]{
			runfilesFiles,
			runfilesSymlinks,
			runfilesRootSymlinks,
		} {
			if hasRunfiles, err := runfiles.Truth(thread); err != nil {
				return nil, err
			} else if hasRunfiles {
				executable := file.GetDefinition()
				if !executable.Message.GetOwner().IsSet() {
					return nil, fmt.Errorf("executable %#v has runfiles, even though it is a source file", executable.Message.GetLabel())
				}
				if !slices.ContainsFunc(
					at.executables,
					func(other model_core.Message[model_starlark_pb.FileView, TReference]) bool {
						return model_core.ViewsEqual(executable, other)
					},
				) {
					at.executables = append(at.executables, executable)
				}
				return file, nil
			}
		}
	}

	// Source files and predeclared output files don't have any
	// runfiles. The same holds for Files that are not provided by a
	// label attribute marked executable=True. Demote these to regular
	// inputs.
	at.inputs = append(at.inputs, file)
	return file, nil
}

// getTargets returns the identifiers of the targets that provide the
// tools having runfiles, sorted by label.
func (at *actionTools[TReference, TMetadata]) getTargets(
	capturer model_core.ExistingObjectCapturer[TReference, TMetadata],
	patcher *model_core.ReferencePatcher[TMetadata],
) ([]protorecord.Built[model_analysis_pb.TargetIdView], error) {
	type toolTarget struct {
		label   string
		variant model_core.Message[model_starlark_pb.TargetVariantView, TReference]
	}
	targets := make([]toolTarget, 0, len(at.executables))
	for _, executable := range at.executables {
		executableLabel, err := label.NewCanonicalLabel(executable.Message.GetLabel())
		if err != nil {
			return nil, fmt.Errorf("invalid executable label %#v: %w", executable.Message.GetLabel(), err)
		}
		owner := executable.Message.GetOwner()
		ownerTargetName, err := label.NewTargetName(owner.GetTargetName())
		if err != nil {
			return nil, fmt.Errorf("invalid owner target name %#v of executable %#v: %w", owner.GetTargetName(), executable.Message.GetLabel(), err)
		}
		targets = append(targets, toolTarget{
			label:   executableLabel.GetCanonicalPackage().AppendTargetName(ownerTargetName).String(),
			variant: model_core.Nested(executable, owner.GetVariant()),
		})
	}
	slices.SortStableFunc(targets, func(a, b toolTarget) int {
		return strings.Compare(a.label, b.label)
	})

	targetIDs := make([]protorecord.Built[model_analysis_pb.TargetIdView], 0, len(targets))
	for _, target := range targets {
		targetIDs = append(
			targetIDs,
			(&model_analysis_pb.TargetIdBuilder{}).
				SetLabel(target.label).
				SetVariant(model_core.Patch(capturer, target.variant).Merge(patcher)).
				Build(),
		)
	}
	return targetIDs, nil
}
