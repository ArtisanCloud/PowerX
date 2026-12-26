package openai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ArtisanCloud/PowerX/internal/server/agent/contract"
	"github.com/ArtisanCloud/PowerX/internal/server/ai/drivers/config"
	"github.com/ArtisanCloud/PowerX/internal/server/ai/drivers/core"
	"github.com/ArtisanCloud/PowerX/internal/server/ai/protocol"
	"github.com/ArtisanCloud/PowerX/pkg/utils/logger"
)

const defaultOpenAIImagePath = "/v1/images/generations"

type imageClient struct {
	rawProvider string
}

func NewImageClient(rawProvider string) *imageClient {
	return &imageClient{rawProvider: strings.TrimSpace(rawProvider)}
}

func (c *imageClient) Cap() contract.ModelCapabilities {
	return contract.ModelCapabilities{}
}

func (c *imageClient) Health(ctx context.Context) error {
	return nil
}

type openAIImageResp struct {
	Data []struct {
		B64JSON string `json:"b64_json"`
		URL     string `json:"url"`
	} `json:"data"`
	Usage map[string]json.RawMessage `json:"usage"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type,omitempty"`
		Code    any    `json:"code,omitempty"`
		Param   any    `json:"param,omitempty"`
	} `json:"error,omitempty"`
}

func (c *imageClient) buildRequest(ctx context.Context, in contract.ImageRequest) (*http.Request, *config.ModelConfig, error) {
	mc, err := modelConfigFromRuntime(in.Runtime)
	if err != nil {
		return nil, nil, err
	}
	if mc == nil {
		return nil, nil, errors.New("openai image: missing model config")
	}
	if strings.TrimSpace(mc.AzureDeployment) != "" {
		return nil, nil, errors.New("openai image: azure deployment not supported yet")
	}
	prompt := strings.TrimSpace(in.Prompt)
	if prompt == "" {
		return nil, nil, errors.New("openai image: prompt required")
	}
	references, err := prepareImageReferences(in, mc)
	if err != nil {
		return nil, nil, err
	}

	templateID := protocol.Generate
	if mc.Execution != nil {
		templateID = mc.Execution.Policy.Select(len(references) > 0)
	}
	tpl, ok := protocol.Lookup(templateID)
	if !ok || (len(references) == 0 && tpl.Operation != "text_to_image") || (len(references) > 0 && tpl.Operation != "image_edit") {
		return nil, nil, imageInputError("AI_MODEL_CONFIGURATION_INVALID", "image_protocol")
	}
	f := tpl.Fields
	fields := map[string]any{f.Model: strings.TrimSpace(mc.Model), f.Prompt: prompt}
	optional := func(key, value string) {
		if value = strings.TrimSpace(value); value != "" {
			fields[key] = value
		}
	}
	optional(f.Size, in.Size)
	optional(f.Quality, normalizeImageQuality(in.Quality, mc))
	optional(f.Format, normalizeImageFormat(in.Format))
	if n := intFromRuntime(in.Runtime["n"]); n > 0 {
		fields[f.Count] = n
	}
	if v, ok := in.Runtime["background"].(string); ok {
		optional(f.Background, v)
	}
	// Legacy direct callers may set these options. Bound Media v2 requests
	// must pass their operation's strict parameter schema before reaching us.
	if v, ok := in.Runtime["response_format"].(string); ok {
		optional("response_format", v)
	}
	if v, ok := in.Runtime["output_compression"]; ok && intFromRuntime(v) >= 0 {
		fields["output_compression"] = intFromRuntime(v)
	}

	endpoint, headers, err := buildImageEndpointAndHeaders(mc)
	if err != nil {
		return nil, nil, err
	}
	if len(references) > 0 {
		path, pathErr := imageEditPath(mc)
		if pathErr != nil {
			return nil, nil, pathErr
		}
		base := strings.TrimRight(mc.Endpoint, "/")
		if base == "" {
			base = "https://api.openai.com"
		}
		endpoint = joinEndpoint(base, path)
	}

	var body io.Reader
	if tpl.ID == protocol.EditMultipart {
		var contentType string
		body, contentType, err = multipartImageEdit(tpl.ImageField, fields, references)
		if err != nil {
			return nil, nil, err
		}
		headers.Set("Content-Type", contentType)
	} else {
		headers.Set("Content-Type", tpl.ContentType)
		if len(references) > 0 {
			images := make([]map[string]string, 0, len(references))
			for _, ref := range references {
				images = append(images, map[string]string{tpl.ItemField: "data:" + ref.mime + ";base64," + base64.StdEncoding.EncodeToString(ref.data)})
			}
			fields[tpl.ImageField] = images
		}
		payload, err := json.Marshal(fields)
		if err != nil {
			return nil, nil, err
		}
		body = bytes.NewReader(payload)
	}
	httpReq, err := http.NewRequestWithContext(ctx, tpl.Method, endpoint, body)
	if err != nil {
		return nil, nil, err
	}
	httpReq.Header = headers

	limit := int64(protocol.MaxRequestBytes)
	if mc.Execution != nil && mc.Execution.MaxRequestBytes > 0 {
		limit = min(limit, mc.Execution.MaxRequestBytes)
	}
	if httpReq.ContentLength > limit {
		return nil, nil, imageInputError("AI_INPUT_LIMIT_EXCEEDED", "provider_request_bytes_exceeded")
	}
	return httpReq, mc, nil
}

func (c *imageClient) Generate(ctx context.Context, in contract.ImageRequest) (*contract.ImageResponse, error) {
	httpReq, mc, err := c.buildRequest(ctx, in)
	if err != nil {
		return nil, err
	}
	httpClient := templateHTTPClient(mc)
	start := time.Now()
	resp, err := httpClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	logger.InfoF(ctx, "[ai-image] openai http_call provider=%s model=%s status=%d latency_ms=%d", strings.TrimSpace(c.rawProvider), strings.TrimSpace(mc.Model), resp.StatusCode, time.Since(start).Milliseconds())

	// Base64 PNG 结果可大于 8 MiB；显式检测上限与读失败，不能截断后继续解析。
	limit := int64(128 << 20)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		limit = 1 << 20
	}
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, core.MediaHTTPError(resp.StatusCode, resp.Header, raw)
	}
	if readErr != nil {
		return nil, templateResponseError("AI_PROVIDER_RESPONSE_INVALID", resp, "read_failed")
	}
	if int64(len(raw)) > limit {
		return nil, templateResponseError("AI_OUTPUT_LIMIT_EXCEEDED", resp, "response_too_large")
	}

	var out openAIImageResp
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, templateResponseError("AI_PROVIDER_RESPONSE_INVALID", resp, "invalid_json")
	}
	if out.Error != nil {
		return nil, core.MediaHTTPError(resp.StatusCode, resp.Header, raw)
	}
	if len(out.Data) == 0 {
		return nil, templateResponseError("AI_OUTPUT_INVALID", resp, "empty_images")
	}
	// GPT Image 的 usage 还包含 input_tokens_details 等嵌套对象；仅转换公共计数。
	usage := map[string]int{}
	for key, raw := range out.Usage {
		var count int
		if json.Unmarshal(raw, &count) == nil {
			usage[key] = count
		}
	}

	imgs := make([][]byte, 0, len(out.Data))
	urls := make([]string, 0, len(out.Data))
	for _, item := range out.Data {
		if strings.TrimSpace(item.B64JSON) != "" {
			decoded, err := base64.StdEncoding.DecodeString(item.B64JSON)
			if err != nil {
				return nil, templateResponseError("AI_OUTPUT_INVALID", resp, "invalid_image_base64")
			}
			imgs = append(imgs, decoded)
		} else if strings.TrimSpace(item.URL) != "" {
			urls = append(urls, strings.TrimSpace(item.URL))
		}
	}
	return &contract.ImageResponse{
		HTTPStatus: resp.StatusCode,
		Images:     imgs,
		ImageURLs:  urls,
		Provider:   strings.TrimSpace(c.rawProvider),
		Model:      strings.TrimSpace(mc.Model),
		Usage:      usage,
		LatencyMS:  int(time.Since(start).Milliseconds()),
		TraceID:    strings.TrimSpace(resp.Header.Get("X-Request-Id")),
	}, nil
}

func intFromRuntime(val any) int {
	switch v := val.(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	case float32:
		return int(v)
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return int(n)
		}
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return n
		}
	}
	return 0
}

func modelConfigFromRuntime(runtime map[string]any) (*config.ModelConfig, error) {
	if runtime == nil {
		return nil, errors.New("image runtime config missing")
	}
	if raw, ok := runtime["config"]; ok {
		switch v := raw.(type) {
		case *config.ModelConfig:
			return v, nil
		case config.ModelConfig:
			return &v, nil
		}
	}
	if raw, ok := runtime["model_config"]; ok {
		switch v := raw.(type) {
		case *config.ModelConfig:
			return v, nil
		case config.ModelConfig:
			return &v, nil
		}
	}
	return nil, errors.New("image runtime config invalid")
}

func buildImageEndpointAndHeaders(mc *config.ModelConfig) (string, http.Header, error) {
	base := strings.TrimRight(mc.Endpoint, "/")
	if base == "" {
		base = "https://api.openai.com"
	}
	if strings.TrimSpace(mc.APIKey) == "" && (mc.Execution == nil || mc.Execution.Provider != "openai_compatible") {
		return "", nil, errors.New("openai image: missing api_key")
	}
	h := http.Header{}
	if key := strings.TrimSpace(mc.APIKey); key != "" {
		h.Set("Authorization", "Bearer "+key)
	}
	if strings.TrimSpace(mc.Organization) != "" {
		h.Set("OpenAI-Organization", strings.TrimSpace(mc.Organization))
	}
	path := resolveImageAPIPath(mc)
	return joinEndpoint(base, path), h, nil
}

func resolveImageAPIPath(mc *config.ModelConfig) string {
	if mc != nil && (mc.Execution == nil || mc.Execution.BindingUUID == "") && mc.Extra != nil {
		if raw, ok := mc.Extra["api_path"]; ok {
			if s, ok2 := raw.(string); ok2 {
				s = strings.TrimSpace(s)
				if s != "" {
					if !strings.HasPrefix(s, "/") {
						s = "/" + s
					}
					return s
				}
			}
		}
	}
	template, _ := protocol.Lookup(protocol.Generate)
	return "/v1" + template.Path
}

func templateHTTPClient(mc *config.ModelConfig) *http.Client {
	to := mc.Timeout
	if to <= 0 {
		to = 5 * time.Minute
	}
	return &http.Client{Timeout: to, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func normalizeImageQuality(q string, mc *config.ModelConfig) string {
	value := strings.ToLower(strings.TrimSpace(q))
	// 旧直调调用者的别名只根据目标参数集合转换。正式请求已通过严格 Schema 校验。
	if mc.Execution != nil && (len(mc.Execution.Policy.Qualities) == 0 || slices.Contains(mc.Execution.Policy.Qualities, value)) {
		return value
	}
	if value == "standard" {
		return "medium"
	}
	if value == "hd" {
		return "high"
	}
	return value
}

func normalizeImageFormat(format string) string {
	if format == "" {
		return ""
	}
	lower := strings.ToLower(strings.TrimSpace(format))
	switch lower {
	case "png", "jpeg", "jpg", "webp":
		if lower == "jpg" {
			return "jpeg"
		}
		return lower
	default:
		return lower
	}
}
