package command

import (
	"errors"

	"bonanza.build/pkg/encoding/protorecord"
	model_command_pb "bonanza.build/pkg/proto/model/command"
)

// NewPlainStringTemplate creates a StringTemplate message that does not
// contain any directives, meaning that it expands to the provided
// string.
func NewPlainStringTemplate(value string) protorecord.Built[model_command_pb.StringTemplateView] {
	return (&model_command_pb.StringTemplateBuilder{}).SetPrefix(value).Build()
}

// GetPlainStringTemplateValue returns the string that a StringTemplate
// message expands to, if the template does not contain any directives.
// This is the inverse of NewPlainStringTemplate.
func GetPlainStringTemplateValue(template model_command_pb.StringTemplateView) (string, error) {
	if !template.GetParts().IsEmpty() {
		return "", errors.New("string template contains directives")
	}
	return template.GetPrefix(), nil
}
