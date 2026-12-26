package catalog

import (
	"slices"

	"github.com/ArtisanCloud/PowerX/internal/server/ai/protocol"
)

// ImagePreset 只从显式预设提取能力，型号名称不是推断依据。
func ImagePreset(op MediaOperation) protocol.Policy {
	p := protocol.Policy{Protocol: protocol.Generate, EditProtocol: op.EditProtocol, MaxCount: 1}
	if n := op.Parameters["n"].Maximum; n != nil {
		p.MaxCount = int(*n)
	}
	for name, target := range map[string]*[]string{"size": &p.Sizes, "quality": &p.Qualities, "format": &p.Formats} {
		for _, v := range op.Parameters[name].Enum {
			if s, ok := v.(string); ok {
				*target = append(*target, s)
			}
		}
	}
	if p.EditProtocol != "" {
		p.Limits = protocol.Limits{MaxImages: op.MaxImages, MaxImageBytes: op.MaxImageBytes, MaxTotalImageBytes: op.MaxTotalImageBytes, MaxImagePixels: op.MaxImagePixels}
		p.InputFormats = protocol.ImageOptions().InputFormats
	}
	return p
}

// BoundOperation 将解析后的操作声明投影到 Media v2。每次返回新对象，避免修改全局目录。
func BoundOperation(modality string, p protocol.Policy) MediaOperation {
	op := MediaOperation{Driver: "openai", InputTypes: []string{"text"}, Parameters: map[string]ParameterSchema{}}
	enum := func(key string, values []string) {
		if len(values) == 0 {
			return
		}
		s := ParameterSchema{Type: "string"}
		for _, v := range values {
			s.Enum = append(s.Enum, v)
		}
		op.Parameters[key] = s
	}
	bounded := func(key, typ string, lo, hi float64) {
		op.Parameters[key] = ParameterSchema{Type: typ, Minimum: &lo, Maximum: &hi}
	}
	switch modality {
	case "image":
		enum("size", p.Sizes)
		enum("quality", p.Qualities)
		enum("format", p.Formats)
		bounded("n", "integer", 1, float64(p.MaxCount))
		if p.Transparent {
			enum("background", []string{"auto", "opaque", "transparent"})
		}
		if p.EditProtocol != "" {
			op.EditProtocol = p.EditProtocol
			op.InputTypes = append(op.InputTypes, "image_url", "image_base64")
			op.MaxImages, op.MaxImageBytes, op.MaxTotalImageBytes, op.MaxImagePixels = p.MaxImages, p.MaxImageBytes, p.MaxTotalImageBytes, p.MaxImagePixels
			op.InputFormats = slices.Clone(p.InputFormats)
		}
		op.RequiresImage = p.Protocol == ""
	case "audio_tts":
		bounded("speed", "number", 0.25, 4)
		op.Parameters["voice"] = ParameterSchema{Type: "string"}
		enum("format", []string{"mp3", "wav", "flac", "opus", "aac"})
	case "vlm", "llm":
		bounded("max_tokens", "integer", 1, 128000)
		bounded("temperature", "number", 0, 2)
		bounded("top_p", "number", 0, 1)
		if modality == "vlm" {
			op.InputTypes = append(op.InputTypes, "image_url", "image_base64")
			op.MaxImages = 1
			op.Parameters["json_mode"] = ParameterSchema{Type: "boolean"}
		}
	}
	return op
}
