package starlark

import (
	"errors"
	"fmt"
	"hash/fnv"
	go_path "path"

	"bonanza.build/pkg/encoding/protorecord"
	pg_label "bonanza.build/pkg/label"
	model_core "bonanza.build/pkg/model/core"
	model_core_pb "bonanza.build/pkg/proto/model/core"
	model_starlark_pb "bonanza.build/pkg/proto/model/starlark"
	"bonanza.build/pkg/starlark/eval"
	"bonanza.build/pkg/starlark/syntax"
	"bonanza.build/pkg/storage/object"

	bb_path "github.com/buildbarn/bb-storage/pkg/filesystem/path"
)

// Names of commonly used pathname components of source and output files.
const (
	ComponentStrBazelOut = "bazel-out"
	ComponentStrBin      = "bin"
	ComponentStrExternal = "external"
)

// Typed instances of the names specified above.
var (
	ComponentBazelOut = bb_path.MustNewComponent(ComponentStrBazelOut)
	ComponentBin      = bb_path.MustNewComponent(ComponentStrBin)
	ComponentExternal = bb_path.MustNewComponent(ComponentStrExternal)

	componentNone = bb_path.MustNewComponent("none")
)

// RunfilesDirectorySuffix is the suffix that is added to the name of an
// executable to obtain the name of its runfiles directory.
const RunfilesDirectorySuffix = ".runfiles"

// RunfilesRepoMappingSuffix is the suffix that is added to the name of
// an executable to obtain the path of the _repo_mapping file in its
// runfiles directory. Runfiles libraries use this file to convert
// apparent repo names to canonical ones.
//
// This differs from Bazel, where the output file is named
// "${executable}.repo_mapping", and is placed in the runfiles directory
// under a different name. By using the same path for both, no renaming
// is needed.
const RunfilesRepoMappingSuffix = RunfilesDirectorySuffix + "/_repo_mapping"

// File in the form of a Starlark object, either referring to a source
// input file or a target output file.
type File[TReference object.BasicReference, TMetadata model_core.ReferenceMetadata] struct {
	definition       model_core.Message[model_starlark_pb.FileView, TReference]
	treeRelativePath *bb_path.Trace
}

var (
	_ EncodableValue[object.LocalReference, model_core.ReferenceMetadata] = (*File[object.LocalReference, model_core.ReferenceMetadata])(nil)
	_ eval.Comparable                                                     = (*File[object.LocalReference, model_core.ReferenceMetadata])(nil)
	_ eval.HasAttrs                                                       = (*File[object.LocalReference, model_core.ReferenceMetadata])(nil)
)

// NewFile creates a Starlark file object using a Protobuf message as a
// definition.
func NewFile[TReference object.BasicReference, TMetadata model_core.ReferenceMetadata](definition model_core.Message[model_starlark_pb.FileView, TReference]) *File[TReference, TMetadata] {
	return &File[TReference, TMetadata]{
		definition: definition,
	}
}

// WithTreeRelativePath can be used by DirectoryExpander.expand() to
// convert a File of a directory to an instance that refers to a regular
// file contained within the directory.
func (f *File[TReference, TMetadata]) WithTreeRelativePath(treeRelativePath *bb_path.Trace) *File[TReference, TMetadata] {
	return &File[TReference, TMetadata]{
		definition:       f.definition,
		treeRelativePath: treeRelativePath,
	}
}

// Repr writes the representation of a Starlark file object.
func (f *File[TReference, TMetadata]) Repr(_ *eval.Thread, p *eval.Printer) error {
	if path, err := FileGetInputRootPath(f.definition, f.treeRelativePath); err == nil {
		p.WriteString(fmt.Sprintf("<File %s>", path.GetUNIXString()))
	} else {
		p.WriteString("<File>")
	}
	return nil
}

// Type returns the type name of a Starlark file object in string form.
func (File[TReference, TMetadata]) Type() string {
	return "File"
}

// Truth returns whether a Starlark file object is "truthy" or "falsy".
// Starlark file objects are always "truthy".
func (File[TReference, TMetadata]) Truth(*eval.Thread) (bool, error) {
	return true, nil
}

// Hash a Starlark file object, so that it can be placed in a set or be
// used as a key in a dict.
func (f *File[TReference, TMetadata]) Hash(thread *eval.Thread) (uint32, error) {
	d := f.definition.Message
	h := fnv.New32a()
	h.Write([]byte(d.GetLabel()))
	return h.Sum32(), nil
}

func (f *File[TReference, TMetadata]) equals(other *File[TReference, TMetadata]) bool {
	return f == other || model_core.ViewsEqual(f.definition, other.definition)
}

// CompareSameType returns true if both Starlark file objects represent
// the same underlying file (i.e., having the same path, owner, and
// configuration).
func (f *File[TReference, TMetadata]) CompareSameType(thread *eval.Thread, op syntax.Token, other eval.Value, depth int) (bool, error) {
	switch op {
	case syntax.EQL:
		return f.equals(other.(*File[TReference, TMetadata])), nil
	case syntax.NEQ:
		return !f.equals(other.(*File[TReference, TMetadata])), nil
	default:
		return false, errors.New("File can only be compared for equality")
	}
}

// ConfigurationReferenceToComponent determines the pathname component
// to use for a given configuration, so that it may be embedded into
// bazel-out/.../bin pathnames.
func ConfigurationReferenceToComponent[TReference object.BasicReference](configurationReference model_core.Message[model_core_pb.DecodableReferenceView, TReference]) (bb_path.Component, error) {
	if !configurationReference.Message.IsSet() {
		// The configuration is empty, meaning all build
		// settings are set to their default values. Use the
		// string "none" to denote this, akin config.none().
		return componentNone, nil
	}

	// The configuration is non-empty. Put the reference of the
	// configuration and its decoding parameters in the pathname. In
	// addition to guaranteeing there are no collisions, it makes it
	// easy to inspect the configuration that was used to build
	// these files.
	r, err := model_core.FlattenDecodableReference(configurationReference)
	if err != nil {
		return bb_path.Component{}, err
	}
	return bb_path.MustNewComponent(model_core.DecodableLocalReferenceToString(r)), nil
}

func (f *File[TReference, TMetadata]) getPathEnd() (string, error) {
	if f.treeRelativePath != nil {
		return f.treeRelativePath.GetUNIXString(), nil
	}
	labelStr := f.definition.Message.GetLabel()
	canonicalLabel, err := pg_label.NewCanonicalLabel(labelStr)
	if err != nil {
		return "", fmt.Errorf("invalid canonical label %#v: %w", labelStr, err)
	}
	return canonicalLabel.GetTargetName().String(), nil
}

// Attr computes the value of an attribute of a Starlark file object
// when it is requested.
func (f *File[TReference, TMetadata]) Attr(thread *eval.Thread, name string) (eval.Value, error) {
	d := f.definition.Message
	switch name {
	case "basename":
		pathEnd, err := f.getPathEnd()
		if err != nil {
			return nil, fmt.Errorf("invalid canonical label %#v: %w", d.GetLabel(), err)
		}
		return eval.String(go_path.Base(pathEnd)), nil
	case "dirname":
		p, err := FileGetInputRootPath(f.definition, f.treeRelativePath)
		if err != nil {
			return nil, err
		}
		return eval.String(p[:len(p)-1].GetUNIXString()), nil
	case "extension":
		p, err := f.getPathEnd()
		if err != nil {
			return nil, fmt.Errorf("invalid canonical label %#v: %w", d.GetLabel(), err)
		}
		for i := len(p) - 1; i >= 0 && p[i] != '/' && p[i] != ':'; i-- {
			if p[i] == '.' {
				return eval.String(p[i+1:]), nil
			}
		}
		return eval.String(""), nil
	case "label":
		// Bonanza specific extension.
		if f.treeRelativePath != nil {
			return nil, errors.New("files with tree relative paths cannot be identified with a label")
		}
		canonicalLabel, err := pg_label.NewCanonicalLabel(d.GetLabel())
		if err != nil {
			return nil, fmt.Errorf("invalid canonical label %#v: %w", d.GetLabel(), err)
		}
		return NewLabel[TReference, TMetadata](canonicalLabel.AsResolved()), nil
	case "is_directory":
		// For files created by DirectoryExpander, the
		// definition still refers to the directory from which
		// the files originated.
		return eval.Bool(d.GetOwner().IsSet() && d.GetOwner().GetType() == model_starlark_pb.File_Owner_DIRECTORY && f.treeRelativePath == nil), nil
	case "is_source":
		return eval.Bool(!d.GetOwner().IsSet()), nil
	case "is_symlink":
		return eval.Bool(d.GetOwner().IsSet() && d.GetOwner().GetType() == model_starlark_pb.File_Owner_SYMLINK), nil
	case "owner":
		canonicalLabel, err := pg_label.NewCanonicalLabel(d.GetLabel())
		if err != nil {
			return nil, fmt.Errorf("invalid canonical label %#v: %w", d.GetLabel(), err)
		}

		// If the file is an output file, return the label of
		// the target that generates it. If it is a source file,
		// return a label of the file itself.
		if o := d.GetOwner(); o.IsSet() {
			ownerTargetName := o.GetTargetName()
			targetName, err := pg_label.NewTargetName(ownerTargetName)
			if err != nil {
				return nil, fmt.Errorf("invalid owner target name %#v: %w", ownerTargetName, err)
			}
			canonicalLabel = canonicalLabel.GetCanonicalPackage().AppendTargetName(targetName)
		}

		return NewLabel[TReference, TMetadata](canonicalLabel.AsResolved()), nil
	case "path":
		p, err := FileGetInputRootPath(f.definition, f.treeRelativePath)
		if err != nil {
			return nil, err
		}
		return eval.String(p.GetUNIXString()), nil
	case "root":
		p, err := fileGetRootPath(f.definition)
		if err != nil {
			return nil, err
		}
		rootPath := ""
		if len(p) > 0 {
			rootPath = p.GetUNIXString()
		}
		return newStructFromLists[TReference, TMetadata](
			nil,
			[]string{"path"},
			[]any{eval.String(rootPath)},
		), nil
	case "runfiles_repo_mapping":
		// Bonanza specific extension. If the file is the
		// executable of the target that owns it, return the
		// _repo_mapping file in its runfiles directory. This is
		// used to implement
		// FilesToRunProvider.repo_mapping_manifest.
		if f.treeRelativePath != nil {
			return eval.None, nil
		}
		repoMapping, ok := FileGetRunfilesRepoMapping(f.definition)
		if !ok {
			return eval.None, nil
		}
		return NewFile[TReference, TMetadata](repoMapping), nil
	case "short_path":
		p, err := FileGetRunfilesPath(f.definition)
		if err != nil {
			return nil, err
		}
		return eval.String(
			bb_path.NewRelativePath(
				1,
				append(p, f.treeRelativePath.ToComponentPath()...).ToForwardPath(),
			).GetUNIXString(),
		), nil
	case "tree_relative_path":
		if f.treeRelativePath == nil {
			return nil, errors.New("File.tree_relative_path is only available during Args.add_*() directory expansion ")
		}
		return eval.String(f.treeRelativePath.GetUNIXString()), nil
	default:
		return nil, eval.NoSuchAttrError{Value: f, Name: name}
	}
}

var fileAttrNames = []string{
	"basename",
	"dirname",
	"extension",
	"label",
	"is_directory",
	"is_source",
	"is_symlink",
	"owner",
	"path",
	"root",
	"runfiles_repo_mapping",
	"short_path",
	"tree_relative_path",
}

// AttrNames returns the names of the set of attributes of a Starlark
// file object.
func (File[TReference, TMetadata]) AttrNames(*eval.Thread) ([]string, error) {
	return fileAttrNames, nil
}

// EncodeValue encodes the value to a Value message.
func (f *File[TReference, TMetadata]) EncodeValue(thread *eval.Thread, currentIdentifier *pg_label.CanonicalStarlarkIdentifier, ec *ValueEncodingContext[TReference, TMetadata]) (EncodedValue[TMetadata], error) {
	if f.treeRelativePath != nil {
		panic("files with tree relative paths should not be encoded, as they only exist during target action command computation")
	}
	patcher := model_core.NewReferencePatcher[TMetadata]()
	return newEncodedValue(
		(&model_starlark_pb.ValueBuilder{}).SetFile(
			model_core.EmbedView(patcher, f.definition, model_core.NewExistingObjectMetadataCreator(f.definition.OutgoingReferences, ec.options.ObjectManager)),
		),
		patcher,
	), nil
}

// GetDefinition returns the properties of a Starlark file object in the
// form of a Protobuf message which is already backed by storage.
func (f *File[TReference, TMetadata]) GetDefinition() model_core.Message[model_starlark_pb.FileView, TReference] {
	return f.definition
}

// GetTreeRelativePath returns the tree relative path of a file. The
// Starlark API does not permit manual construction of Starlark file
// objects. However, files containing tree relative paths may be
// encountered when directory expansion is performed using
// Args.add_*(expand_directories=True).
func (f *File[TReference, TMetadata]) GetTreeRelativePath() *bb_path.Trace {
	return f.treeRelativePath
}

// FileGetRunfilesRepoMapping returns the output file corresponding to
// the _repo_mapping file in the runfiles directory of an executable. The
// executable must be the one that is provided by the target that
// owns it. As source files don't have a runfiles directory, false is
// returned for those.
func FileGetRunfilesRepoMapping[TReference any](executable model_core.Message[model_starlark_pb.FileView, TReference]) (model_core.Message[model_starlark_pb.FileView, TReference], bool) {
	owner := executable.Message.GetOwner()
	if !owner.IsSet() {
		return model_core.Message[model_starlark_pb.FileView, TReference]{}, false
	}
	ownerBuilder := (&model_starlark_pb.File_OwnerBuilder{}).
		SetTargetName(owner.GetTargetName()).
		SetType(model_starlark_pb.File_Owner_FILE)
	if variant := owner.GetVariant(); variant.IsSet() {
		// The resulting file uses the same table of references
		// as the executable.
		ownerBuilder.SetVariant(protorecord.NewEmbedded(variant, func(oldIndex int) *int { return &oldIndex }))
	}
	return model_core.Nested(
		executable,
		protorecord.ToView(
			(&model_starlark_pb.FileBuilder{}).
				SetOwner(ownerBuilder.Build()).
				SetLabel(executable.Message.GetLabel()+RunfilesRepoMappingSuffix).
				Build(),
		),
	), true
}

// FileGetInputRootPath returns the full input root path corresponding
// to a File object, similar to accessing the "path" attribute of a File
// from within Starlark code.
func FileGetInputRootPath[TReference object.BasicReference](f model_core.Message[model_starlark_pb.FileView, TReference], treeRelativePath *bb_path.Trace) (bb_path.ComponentPath, error) {
	canonicalLabel, err := pg_label.NewCanonicalLabel(f.Message.GetLabel())
	if err != nil {
		return nil, fmt.Errorf("invalid canonical label %#v: %w", f.Message.GetLabel(), err)
	}
	p, err := fileGetRootPath(f)
	if err != nil {
		return nil, err
	}
	p = append(p, ComponentExternal)
	p = append(p, canonicalLabel.GetExternalRelativePath()...)
	p = append(p, treeRelativePath.ToComponentPath()...)
	return p, nil
}

// FileGetRunfilesPath returns a runfiles root directory relative path
// corresponding to a File object.
func FileGetRunfilesPath[TReference object.BasicReference](f model_core.Message[model_starlark_pb.FileView, TReference]) (bb_path.ComponentPath, error) {
	canonicalLabel, err := pg_label.NewCanonicalLabel(f.Message.GetLabel())
	if err != nil {
		return nil, fmt.Errorf("invalid canonical label %#v: %w", f.Message.GetLabel(), err)
	}
	return canonicalLabel.GetExternalRelativePath(), nil
}

// fileGetRootPath returns the path of the root directory of a file,
// similar to accessing the "root.path" attribute of a File from within
// Starlark code. For output files this returns bazel-out/.../bin, while
// for source files the empty path is returned.
func fileGetRootPath[TReference object.BasicReference](f model_core.Message[model_starlark_pb.FileView, TReference]) (bb_path.ComponentPath, error) {
	o := f.Message.GetOwner()
	if !o.IsSet() {
		return nil, nil
	}
	configurationComponent, err := ConfigurationReferenceToComponent(model_core.Nested(f, o.GetVariant().GetConfigurationReference()))
	if err != nil {
		return nil, err
	}
	return bb_path.ComponentPath{
		ComponentBazelOut,
		configurationComponent,
		ComponentBin,
	}, nil
}
