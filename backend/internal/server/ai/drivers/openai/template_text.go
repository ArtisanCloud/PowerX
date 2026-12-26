package openai

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/ArtisanCloud/PowerX/internal/server/agent/contract"
	"github.com/ArtisanCloud/PowerX/internal/server/ai/drivers/config"
	"github.com/ArtisanCloud/PowerX/internal/server/ai/protocol"
)

// Bound Chat and Responses share the typed business input. Each template has its
// own wire fields and completion condition. The model ID is an opaque value.
func templateTextBody(mc *config.ModelConfig, prompt string, vision *contract.VLMRequest, stream bool) (map[string]any, error) {
	isResponses := mc.Execution.Policy.Protocol == protocol.Responses
	if !isResponses && mc.Execution.Policy.Protocol != protocol.Chat {
		return nil, imageInputError("AI_MODEL_CONFIGURATION_INVALID", "protocol")
	}
	if (vision == nil && mc.Execution.Modality != "llm") || (vision != nil && mc.Execution.Modality != "vlm") {
		return nil, imageInputError("AI_MODEL_CONFIGURATION_INVALID", "modality")
	}
	tpl, _ := protocol.Lookup(mc.Execution.Policy.Protocol)
	f := tpl.Fields
	body := map[string]any{f.Model: mc.Model, f.Stream: stream}
	var messages []map[string]any
	if vision != nil {
		messages = buildVLMMessages(vision.Messages)
		if isResponses {
			for _, message := range messages {
				for _, part := range message["content"].([]map[string]any) {
					if part["type"] == "image_url" {
						part["type"] = "input_image"
						part["image_url"] = part["image_url"].(map[string]any)["url"]
					} else {
						part["type"] = "input_text"
					}
				}
			}
		}
	} else {
		messages = []map[string]any{{"role": "user", "content": prompt}}
	}
	if isResponses {
		body["store"] = false
		if mc.SystemPrompt != "" {
			body["instructions"] = mc.SystemPrompt
		}
	} else {
		if mc.SystemPrompt != "" {
			messages = append([]map[string]any{{"role": "system", "content": mc.SystemPrompt}}, messages...)
		}
	}
	body[f.Messages] = messages
	if mc.TemperatureSet {
		body[f.Temperature] = mc.Temperature
	}
	if mc.TopPSet {
		body[f.TopP] = mc.TopP
	}
	if mc.MaxTokens > 0 {
		body[f.MaxTokens] = mc.MaxTokens
	}
	if mc.ResponseFormat != "" && mc.ResponseFormat != "json_object" {
		return nil, imageParameterError("response_format")
	}
	if mc.ResponseFormat != "" && len(mc.ResponseSchema) > 0 {
		return nil, imageParameterError("response_schema")
	}
	var format map[string]any
	if mc.ResponseFormat == "json_object" {
		format = map[string]any{"type": "json_object"}
	}
	if len(mc.ResponseSchema) > 0 {
		schema := map[string]any{"name": "powerx_response", "schema": mc.ResponseSchema, "strict": true}
		if isResponses {
			schema["type"] = "json_schema"
			format = schema
		} else {
			format = map[string]any{"type": "json_schema", "json_schema": schema}
		}
	}
	if format != nil {
		if isResponses {
			body["text"] = map[string]any{"format": format}
		} else {
			body["response_format"] = format
		}
	}
	return body, nil
}

func invokeTemplateText(ctx context.Context, mc *config.ModelConfig, prompt string, vision *contract.VLMRequest, stream bool, delta func(string)) (*config.InvokeResult, error) {
	body, err := templateTextBody(mc, prompt, vision, stream)
	if err != nil {
		return nil, err
	}
	req, err := buildTemplateRequest(ctx, mc, "chat", body)
	if err != nil {
		return nil, err
	}
	if stream {
		req.Header.Set("Accept", "text/event-stream")
	}
	res, err := sendTemplateRequest(req, mc)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	responses := mc.Execution.Policy.Protocol == protocol.Responses
	if stream {
		return templateTextStream(res, responses, delta)
	}
	raw, err := readTemplateResponse(res, 32<<20)
	if err != nil {
		return nil, err
	}
	var reply struct {
		Status string         `json:"status"`
		Error  any            `json:"error"`
		Usage  map[string]any `json:"usage"`
		Output []struct {
			Type    string `json:"type"`
			Content []struct {
				Type string
				Text string
			} `json:"content"`
		} `json:"output"`
		Choices []struct {
			Message struct {
				Content any `json:"content"`
			} `json:"message"`
			Reason string `json:"finish_reason"`
		} `json:"choices"`
	}
	if json.Unmarshal(raw, &reply) != nil || reply.Error != nil {
		return nil, templateResponseError("AI_PROVIDER_RESPONSE_INVALID", res, "text_response")
	}
	result := &config.InvokeResult{Usage: reply.Usage}
	if responses {
		if reply.Status != "" && reply.Status != "completed" {
			return nil, templateResponseError("AI_PROVIDER_RESPONSE_INVALID", res, "response_incomplete")
		}
		var text strings.Builder
		for _, item := range reply.Output {
			if item.Type != "message" {
				continue
			}
			for _, part := range item.Content {
				if part.Type == "output_text" {
					text.WriteString(part.Text)
				}
			}
		}
		result.Text = text.String()
		result.FinishReason = "stop"
	} else if len(reply.Choices) > 0 {
		result.Text = contentToText(reply.Choices[0].Message.Content)
		result.FinishReason = reply.Choices[0].Reason
	}
	if result.Text == "" {
		return nil, templateResponseError("AI_PROVIDER_RESPONSE_INVALID", res, "missing_text")
	}
	return result, nil
}

func templateTextStream(res *http.Response, responses bool, onDelta func(string)) (*config.InvokeResult, error) {
	bad := func(reason string) error { return templateResponseError("AI_PROVIDER_RESPONSE_INVALID", res, reason) }
	if !strings.HasPrefix(strings.ToLower(res.Header.Get("Content-Type")), "text/event-stream") {
		return nil, bad("expected_sse")
	}
	var output strings.Builder
	result := &config.InvokeResult{}
	scan := bufio.NewScanner(io.LimitReader(res.Body, 32<<20))
	scan.Buffer(make([]byte, 4096), 4<<20)
	completed := false
	for scan.Scan() {
		line, ok := strings.CutPrefix(scan.Text(), "data:")
		if !ok {
			continue
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if line == "[DONE]" {
			completed = !responses
			break
		}
		var event struct {
			Type     string `json:"type"`
			Delta    string `json:"delta"`
			Error    any    `json:"error"`
			Response struct {
				Status string
				Usage  map[string]any
			} `json:"response"`
			Choices []struct {
				Delta  struct{ Content string } `json:"delta"`
				Reason string                   `json:"finish_reason"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(line), &event) != nil || event.Error != nil || event.Type == "error" {
			return nil, bad("stream_error")
		}
		fragment := ""
		if responses {
			switch event.Type {
			case "response.output_text.delta":
				fragment = event.Delta
			case "response.completed":
				if event.Response.Status != "" && event.Response.Status != "completed" {
					return nil, bad("response_incomplete")
				}
				completed = true
				result.FinishReason = "stop"
				result.Usage = event.Response.Usage
			case "response.failed", "response.incomplete", "response.refusal.delta":
				return nil, bad("response_incomplete")
			}
		} else if len(event.Choices) > 0 {
			fragment = event.Choices[0].Delta.Content
			if event.Choices[0].Reason != "" {
				result.FinishReason = event.Choices[0].Reason
			}
		}
		if fragment != "" {
			output.WriteString(fragment)
			if onDelta != nil {
				onDelta(fragment)
			}
		}
		if completed {
			break
		}
	}
	if !completed || scan.Err() != nil || output.Len() == 0 {
		return nil, bad("stream_incomplete")
	}
	result.Text = output.String()
	return result, nil
}

func invokeTemplateVision(ctx context.Context, mc *config.ModelConfig, in contract.VLMRequest, stream bool, onDelta func(string)) (*contract.VLMResponse, error) {
	local := *mc
	local.MaxTokens = in.MaxTokens
	local.Temperature, local.TopP = in.Temperature, float32(in.TopP)
	local.TemperatureSet = in.Runtime["temperature_set"] == true || in.Temperature != 0
	local.TopPSet = in.Runtime["top_p_set"] == true || in.TopP != 0
	if in.JSONMode {
		local.ResponseFormat = "json_object"
	}
	text, err := invokeTemplateText(ctx, &local, "", &in, stream, onDelta)
	if err != nil {
		return nil, err
	}
	out := &contract.VLMResponse{Text: text.Text, Provider: mc.Provider, Model: mc.Model, Usage: map[string]int{}}
	for k, v := range text.Usage {
		if n, ok := v.(float64); ok {
			out.Usage[k] = int(n)
		}
	}
	return out, nil
}
