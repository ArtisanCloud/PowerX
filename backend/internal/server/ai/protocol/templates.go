// Package protocol 管理底座允许的请求格式。管理员只能绑定模板 ID，不能提供 HTTP 代理字段。
package protocol

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
)

const (
	Generate        = "openai.images.generations.json.v1"
	EditJSON        = "openai.images.edits.json.v1"
	EditMultipart   = "openai.images.edits.multipart.v1"
	Chat            = "openai.chat.completions.v1"
	Responses       = "openai.responses.v1"
	Speech          = "openai.audio.speech.v1"
	MaxImages       = 16
	MaxImageBytes   = 5 << 20
	MaxTotalBytes   = 20 << 20
	MaxPixels       = 36000000
	MaxRequestBytes = 32 << 20
)

// Fields maps business inputs to fixed upstream field names. Value types keep
// template copies immutable without sharing mutable maps with callers.
type Fields struct {
	Model       string `json:"model"`
	Prompt      string `json:"prompt,omitempty"`
	Size        string `json:"size,omitempty"`
	Quality     string `json:"quality,omitempty"`
	Format      string `json:"format,omitempty"`
	Count       string `json:"n,omitempty"`
	Background  string `json:"background,omitempty"`
	Messages    string `json:"messages,omitempty"`
	Temperature string `json:"temperature,omitempty"`
	TopP        string `json:"top_p,omitempty"`
	MaxTokens   string `json:"max_tokens,omitempty"`
	Stream      string `json:"stream,omitempty"`
	Voice       string `json:"voice,omitempty"`
	Speed       string `json:"speed,omitempty"`
}

type Template struct {
	ID            string `json:"id"`
	Operation     string `json:"operation"`
	Method        string `json:"method"`
	Path          string `json:"path"`
	ContentType   string `json:"content_type"`
	Fields        Fields `json:"fields"`
	ImageField    string `json:"image_field,omitempty"`
	ItemField     string `json:"item_field,omitempty"`
	Encoding      string `json:"encoding,omitempty"`
	PreserveOrder bool   `json:"preserve_order,omitempty"`
}

// 模板版本固定字段、序列化器和返回值解析。路径相对于 API 根地址。
var imageFields = Fields{Model: "model", Prompt: "prompt", Size: "size", Quality: "quality", Format: "output_format", Count: "n", Background: "background"}

var templates = []Template{
	{ID: Generate, Operation: "text_to_image", Method: "POST", Path: "/images/generations", ContentType: "application/json", Fields: imageFields},
	{ID: EditJSON, Operation: "image_edit", Method: "POST", Path: "/images/edits", ContentType: "application/json", Fields: imageFields,
		ImageField: "images", ItemField: "image_url", Encoding: "data_url", PreserveOrder: true},
	{ID: EditMultipart, Operation: "image_edit", Method: "POST", Path: "/images/edits", ContentType: "multipart/form-data", Fields: imageFields,
		ImageField: "image[]", Encoding: "binary", PreserveOrder: true},
	{ID: Chat, Operation: "chat", Method: "POST", Path: "/chat/completions", ContentType: "application/json",
		Fields: Fields{Model: "model", Messages: "messages", Temperature: "temperature", TopP: "top_p", MaxTokens: "max_tokens", Stream: "stream"}},
	{ID: Responses, Operation: "chat", Method: "POST", Path: "/responses", ContentType: "application/json",
		Fields: Fields{Model: "model", Messages: "input", Temperature: "temperature", TopP: "top_p", MaxTokens: "max_output_tokens", Stream: "stream"}},
	{ID: Speech, Operation: "speech", Method: "POST", Path: "/audio/speech", ContentType: "application/json",
		Fields: Fields{Model: "model", Prompt: "input", Voice: "voice", Speed: "speed", Format: "response_format"}},
}

func Templates() []Template { return slices.Clone(templates) }
func Lookup(id string) (Template, bool) {
	for _, t := range templates {
		if t.ID == id {
			return t, true
		}
	}
	return Template{}, false
}

func Digest(value any) string {
	raw, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

type Limits struct {
	MaxImages          int   `json:"max_images"`
	MaxImageBytes      int64 `json:"max_image_bytes"`
	MaxTotalImageBytes int64 `json:"max_total_image_bytes"`
	MaxImagePixels     int64 `json:"max_image_pixels"`
}

func Ceiling() Limits { return Limits{MaxImages, MaxImageBytes, MaxTotalBytes, MaxPixels} }

type Connection struct {
	QuotaProfileID  string   `json:"quota_profile_id,omitempty"`
	Name            string   `json:"name"`
	Gateway         string   `json:"gateway_type"`
	TimeoutSeconds  int      `json:"timeout_seconds"`
	MaxRequestBytes int64    `json:"max_request_bytes"`
	Allowed         []string `json:"allowed_protocols"`
	Enabled         bool     `json:"enabled"`
	Limits
}

func DefaultConnection(name string) Connection {
	c := Connection{Name: name, Gateway: "openai", TimeoutSeconds: 300, MaxRequestBytes: MaxRequestBytes, Enabled: true, Limits: Ceiling()}
	for _, t := range templates {
		c.Allowed = append(c.Allowed, t.ID)
	}
	return c
}

// Policy 只有选择了对应模板才开放该操作。编辑与参考图生图共享图像编辑语义。
type Policy struct {
	Protocol     string `json:"protocol"`
	EditProtocol string `json:"edit_protocol,omitempty"`
	Limits
	InputFormats []string `json:"input_formats,omitempty"`
	Sizes        []string `json:"sizes,omitempty"`
	Qualities    []string `json:"qualities,omitempty"`
	Formats      []string `json:"formats,omitempty"`
	MaxCount     int      `json:"max_count,omitempty"`
	Transparent  bool     `json:"transparent,omitempty"`
}

type Options struct {
	Limits
	InputFormats []string `json:"input_formats"`
	Sizes        []string `json:"sizes"`
	Qualities    []string `json:"qualities"`
	Formats      []string `json:"formats"`
	MaxCount     int      `json:"max_count"`
}

func ValidVoice(voice string) bool {
	return voice != "" && len(voice) <= 128 && strings.TrimSpace(voice) == voice && !strings.ContainsAny(voice, "\x00\r\n")
}

func ImageOptions() Options {
	return Options{Ceiling(), []string{"png", "jpeg", "webp"}, []string{"1024x1024", "1536x1024", "1024x1536", "auto", "1792x1024", "1024x1792", "512x512", "256x256"}, []string{"auto", "low", "medium", "high", "standard", "hd"}, []string{"png", "jpeg", "webp"}, 10}
}

type FieldError string

func (e FieldError) Error() string { return "invalid protocol field: " + string(e) }
func Invalid(field string) error   { return FieldError(field) }

func subset(values, allowed []string) bool {
	for i, v := range values {
		if !slices.Contains(allowed, v) || slices.Contains(values[:i], v) {
			return false
		}
	}
	return true
}

func (l Limits) Validate() error {
	switch {
	case l.MaxImages < 0 || l.MaxImages > MaxImages:
		return Invalid("max_images")
	case l.MaxImageBytes < 1 || l.MaxImageBytes > MaxImageBytes:
		return Invalid("max_image_bytes")
	case l.MaxTotalImageBytes < 1 || l.MaxTotalImageBytes > MaxTotalBytes:
		return Invalid("max_total_image_bytes")
	case l.MaxImagePixels < 1 || l.MaxImagePixels > MaxPixels:
		return Invalid("max_image_pixels")
	}
	return nil
}

func (c Connection) Validate() error {
	if c.TimeoutSeconds < 1 || c.TimeoutSeconds > 300 {
		return Invalid("timeout_seconds")
	}
	if c.MaxRequestBytes < 65536 || c.MaxRequestBytes > MaxRequestBytes {
		return Invalid("max_request_bytes")
	}
	if len(c.Allowed) == 0 || !subset(c.Allowed, DefaultConnection("").Allowed) {
		return Invalid("allowed_protocols")
	}
	return c.Limits.Validate()
}

// Resolve 对模型声明和连接上限取交集。无效声明必须报错，不能通过忽略配置获得额外能力。
func Resolve(modality string, p Policy, c Connection) (Policy, error) {
	if err := c.Validate(); err != nil {
		return Policy{}, err
	}
	if !c.Enabled {
		return Policy{}, Invalid("connection_disabled")
	}
	if p.Protocol != "" && !slices.Contains(c.Allowed, p.Protocol) {
		return Policy{}, Invalid("protocol")
	}
	if modality != "image" {
		if p.EditProtocol != "" || p.Limits != (Limits{}) || p.Transparent || len(p.InputFormats)+len(p.Sizes)+len(p.Formats)+len(p.Qualities) != 0 || p.MaxCount != 0 {
			return Policy{}, Invalid("modality")
		}
		if (modality == "audio_tts" && p.Protocol == Speech) || ((modality == "llm" || modality == "vlm") && (p.Protocol == Chat || p.Protocol == Responses)) {
			return p, nil
		}
		return Policy{}, Invalid("protocol")
	}
	if (p.Protocol != "" && p.Protocol != Generate) || (p.Protocol == "" && p.EditProtocol == "") {
		return Policy{}, Invalid("protocol")
	}
	if p.EditProtocol != "" && ((p.EditProtocol != EditJSON && p.EditProtocol != EditMultipart) || !slices.Contains(c.Allowed, p.EditProtocol)) {
		return Policy{}, Invalid("edit_protocol")
	}
	opts := ImageOptions()
	if !subset(p.Sizes, opts.Sizes) {
		return Policy{}, Invalid("sizes")
	}
	if !subset(p.Formats, opts.Formats) {
		return Policy{}, Invalid("formats")
	}
	if !subset(p.Qualities, opts.Qualities) {
		return Policy{}, Invalid("qualities")
	}
	if !subset(p.InputFormats, opts.InputFormats) {
		return Policy{}, Invalid("input_formats")
	}
	if p.MaxCount < 0 || p.MaxCount > opts.MaxCount {
		return Policy{}, Invalid("max_count")
	}
	if p.MaxCount == 0 {
		p.MaxCount = 1
	}
	if p.Transparent && !slices.Contains(p.Formats, "png") && !slices.Contains(p.Formats, "webp") {
		return Policy{}, Invalid("transparent")
	}
	if p.EditProtocol == "" {
		if p.Limits != (Limits{}) || len(p.InputFormats) > 0 {
			return Policy{}, Invalid("edit_protocol")
		}
		return p, nil
	}
	if err := p.Limits.Validate(); err != nil {
		return Policy{}, err
	}
	if p.MaxImages == 0 || len(p.InputFormats) == 0 {
		return Policy{}, Invalid("reference_images")
	}
	p.MaxImages = min(p.MaxImages, c.MaxImages)
	if p.MaxImages == 0 {
		if p.Protocol == "" {
			return Policy{}, Invalid("max_images")
		}
		p.EditProtocol = ""
		p.Limits = Limits{}
		p.InputFormats = nil
		return p, nil
	}
	// 编码后再按实际字节数检查。为提示词和固定请求字段留出 16 KiB。
	bytes := c.MaxRequestBytes - 16384
	if p.EditProtocol == EditJSON {
		bytes = bytes / 4 * 3
	}
	p.MaxTotalImageBytes = min(p.MaxTotalImageBytes, c.MaxTotalImageBytes, bytes)
	p.MaxImageBytes = min(p.MaxImageBytes, c.MaxImageBytes, p.MaxTotalImageBytes)
	p.MaxImagePixels = min(p.MaxImagePixels, c.MaxImagePixels)
	return p, nil
}

// Execution 只含可序列化的非敏感值。Key/Endpoint 必须从作用域内的连接重新取得。
type Execution struct {
	QuotaProfileID    string `json:"quota_profile_id,omitempty"`
	ConnectionUUID    string `json:"connection_uuid"`
	ConnectionVersion string `json:"connection_version"`
	BindingUUID       string `json:"binding_uuid,omitempty"`
	Version           int64  `json:"version"`
	ConfigDigest      string `json:"config_digest"`
	Provider          string `json:"provider"`
	Model             string `json:"model"`
	App               string `json:"app,omitempty"`
	Modality          string `json:"modality"`
	Policy            Policy `json:"policy"`
	MaxRequestBytes   int64  `json:"max_request_bytes"`
}

func (p Policy) Select(hasImages bool) string {
	if hasImages {
		return p.EditProtocol
	}
	return p.Protocol
}
