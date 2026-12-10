package analysis

import (
	"maps"
	"slices"

	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/evaluation"
	"bonanza.build/pkg/starlark/eval"
	"bonanza.build/pkg/storage/object"
)

// repositoryOS is the repository_os object that is exposed as
// module_ctx.os and repository_ctx.os. Properties of the repo platform
// are only requested when its attributes are read. The operating system
// is kept in the module or repository context, as repository_ctx.os
// yields a new repositoryOS each time it is accessed.
type repositoryOS[TReference object.BasicReference, TMetadata model_core.ReferenceMetadata] struct {
	moduleOrRepositoryContext *moduleOrRepositoryContext[TReference, TMetadata]
}

var (
	_ eval.Value    = (*repositoryOS[object.LocalReference, model_core.ReferenceMetadata])(nil)
	_ eval.HasAttrs = (*repositoryOS[object.LocalReference, model_core.ReferenceMetadata])(nil)
)

// Repr writes the representation of the value.
func (repositoryOS[TReference, TMetadata]) Repr(_ *eval.Thread, p *eval.Printer) error {
	p.WriteString("<repository_os>")
	return nil
}

func (repositoryOS[TReference, TMetadata]) Type() string {
	return "repository_os"
}

func (repositoryOS[TReference, TMetadata]) Truth(*eval.Thread) (bool, error) {
	return true, nil
}

func (ro *repositoryOS[TReference, TMetadata]) Attr(thread *eval.Thread, name string) (eval.Value, error) {
	mrc := ro.moduleOrRepositoryContext
	switch name {
	case "arch", "name":
		mrc.maybeGetRepoPlatformOperatingSystem()
		v := mrc.repoPlatformOperatingSystem
		if !v.IsSet() {
			return nil, evaluation.ErrMissingDependency
		}
		operatingSystem := v.Message.GetOperatingSystem()
		if name == "arch" {
			return eval.String(operatingSystem.GetArch()), nil
		}
		return eval.String(operatingSystem.GetName()), nil
	case "environ":
		// TODO: Looking up a single variable in this dict causes
		// the module extension or repository rule to depend on
		// all environment variables. Request variables
		// individually, like getenv() does.
		if err := mrc.maybeGetRepoEnvironmentVariables(); err != nil {
			return nil, err
		}
		repoEnvironmentVariables := mrc.repoEnvironmentVariables
		environEntries := make([][2]eval.Value, 0, len(repoEnvironmentVariables))
		for _, variableName := range slices.Sorted(maps.Keys(repoEnvironmentVariables)) {
			environEntries = append(environEntries, [2]eval.Value{eval.String(variableName), eval.String(repoEnvironmentVariables[variableName])})
		}
		return eval.NewImmutableDict(thread, environEntries)
	default:
		return nil, eval.NoSuchAttrError{Value: ro, Name: name}
	}
}

func (repositoryOS[TReference, TMetadata]) AttrNames(*eval.Thread) ([]string, error) {
	return []string{
		"arch",
		"environ",
		"name",
	}, nil
}
