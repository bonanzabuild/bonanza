package analysis

import (
	"context"
	"sort"
	"strings"

	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/evaluation"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"
)

func (baseComputer[TReference, TMetadata]) ComputeModuleWithLocalOverrideValue(ctx context.Context, key model_analysis_pb.ModuleWithLocalOverride_KeyView, e ModuleWithLocalOverrideEnvironment[TReference, TMetadata]) (PatchedModuleWithLocalOverrideValue[TMetadata], error) {
	modulesWithLocalOverrides := e.GetModulesWithLocalOverridesValue(&model_analysis_pb.ModulesWithLocalOverrides_KeyBuilder{})
	if !modulesWithLocalOverrides.IsSet() {
		return PatchedModuleWithLocalOverrideValue[TMetadata]{}, evaluation.ErrMissingDependency
	}

	// The names of the modules are stored in sorted order.
	moduleNames := modulesWithLocalOverrides.Message.GetModuleNames()
	_, ok := sort.Find(
		moduleNames.Len(),
		func(i int) int { return strings.Compare(key.GetModuleName(), moduleNames.At(i)) },
	)
	return model_core.NewSimplePatchedMessage[TMetadata]((&model_analysis_pb.ModuleWithLocalOverride_ValueBuilder{}).
		SetHasLocalOverride(ok)), nil
}
