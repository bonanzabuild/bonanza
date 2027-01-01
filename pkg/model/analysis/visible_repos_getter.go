package analysis

import (
	"context"
	"fmt"
	"maps"

	"bonanza.build/pkg/label"
	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/core/btree"
	"bonanza.build/pkg/model/evaluation"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"
	"bonanza.build/pkg/storage/object"
)

type visibleReposGetterEnvironment[TReference any] interface {
	ModuleExtensionRepoMappingValueGetter[TReference]
	ModuleRepoMappingValueGetter[TReference]
}

// visibleReposGetter obtains the repos that are visible to a given repo.
//
// All repos that are created by the same module extension share the same
// repo mapping, as do all other repos belonging to the same module
// instance. Mappings are therefore only loaded once for each module
// extension and module instance.
type visibleReposGetter[TReference object.BasicReference] struct {
	context         context.Context
	environment     visibleReposGetterEnvironment[TReference]
	analysisReaders *Readers[TReference]

	moduleInstances  map[label.ModuleInstance]map[string]string
	moduleExtensions map[label.ModuleExtension]map[string]string
}

// getForModuleInstance returns the canonical names of repos that are
// visible to the repo of a module instance, keyed by apparent name.
func (g *visibleReposGetter[TReference]) getForModuleInstance(moduleInstance label.ModuleInstance) (map[string]string, error) {
	if repos, ok := g.moduleInstances[moduleInstance]; ok {
		return repos, nil
	}
	value := g.environment.GetModuleRepoMappingValue((&model_analysis_pb.ModuleRepoMapping_KeyBuilder{}).
		SetModuleInstance(moduleInstance.String()))
	if !value.IsSet() {
		return nil, evaluation.ErrMissingDependency
	}
	repos := make(map[string]string, value.Message.GetMappings().Len())
	for mapping := range value.Message.GetMappings().Values() {
		fromApparentRepo := mapping.GetFromApparentRepo()
		repos[fromApparentRepo] = getRepoMappingCanonicalRepo(mapping, getModuleRepoMappingDefault(fromApparentRepo))
	}
	g.moduleInstances[moduleInstance] = repos
	return repos, nil
}

// getForModuleExtension returns the canonical names of repos that are
// visible to repos created by a module extension, keyed by apparent
// name. In addition to being able to access each other, these repos can
// access all repos that are visible to the module declaring the module
// extension.
func (g *visibleReposGetter[TReference]) getForModuleExtension(moduleExtension label.ModuleExtension, moduleInstance label.ModuleInstance) (map[string]string, error) {
	if repos, ok := g.moduleExtensions[moduleExtension]; ok {
		return repos, nil
	}
	value := g.environment.GetModuleExtensionRepoMappingValue((&model_analysis_pb.ModuleExtensionRepoMapping_KeyBuilder{}).
		SetModuleExtension(moduleExtension.String()))
	moduleInstanceRepos, err := g.getForModuleInstance(moduleInstance)
	if err != nil {
		return nil, err
	}
	if !value.IsSet() {
		return nil, evaluation.ErrMissingDependency
	}
	repos := maps.Clone(moduleInstanceRepos)
	var errIter error
	for mapping := range btree.AllLeaves(
		g.context,
		g.analysisReaders.ModuleExtensionRepoMappingValueMapping,
		model_core.Nested(value, value.Message.GetMappings()),
		&errIter,
	) {
		fromApparentRepo := mapping.Message.GetFromApparentRepo()
		repos[fromApparentRepo] = getRepoMappingCanonicalRepo(
			mapping.Message,
			getModuleExtensionRepoMappingDefault(moduleExtension, fromApparentRepo),
		)
	}
	if errIter != nil {
		return nil, fmt.Errorf("failed to iterate repo mappings of module extension %#v: %w", moduleExtension.String(), errIter)
	}
	g.moduleExtensions[moduleExtension] = repos
	return repos, nil
}

// get the canonical names of repos that are visible to a given repo,
// keyed by apparent name.
func (g *visibleReposGetter[TReference]) get(canonicalRepo label.CanonicalRepo) (map[string]string, error) {
	moduleInstance := canonicalRepo.GetModuleInstance()
	if moduleExtension, _, ok := canonicalRepo.GetModuleExtension(); ok {
		return g.getForModuleExtension(moduleExtension, moduleInstance)
	}
	return g.getForModuleInstance(moduleInstance)
}
