package openai

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ArtisanCloud/PowerX/internal/server/agent/contract"
	"github.com/ArtisanCloud/PowerX/internal/server/ai/drivers/config"
	"github.com/ArtisanCloud/PowerX/internal/server/ai/protocol"
)

type speechClient struct{}

func NewTTSClient() *speechClient { return &speechClient{} }

func speechRequest(ctx context.Context, in contract.TTSRequest) (*http.Request, *config.ModelConfig, error) {
	mc, err := modelConfigFromRuntime(in.Runtime)
	if err != nil {
		return nil, nil, err
	}
	if mc == nil || mc.Execution == nil || mc.Execution.Modality != "audio_tts" {
		return nil, nil, imageInputError("AI_MODEL_CONFIGURATION_INVALID", "speech")
	}
	if strings.TrimSpace(in.Text) == "" || utf8.RuneCountInString(in.Text) > 4096 {
		return nil, nil, imageInputError("AI_INPUT_LIMIT_EXCEEDED", "input")
	}
	if !protocol.ValidVoice(in.Voice) {
		return nil, nil, imageParameterError("voice")
	}
	if in.Speed != 0 && (in.Speed < 0.25 || in.Speed > 4) {
		return nil, nil, imageParameterError("speed")
	}
	if in.Format == "" {
		in.Format = "mp3"
	}
	if !slices.Contains([]string{"mp3", "wav", "flac", "aac", "opus"}, in.Format) {
		return nil, nil, imageParameterError("format")
	}
	tpl, ok := protocol.Lookup(mc.Execution.Policy.Protocol)
	if !ok || tpl.ID != protocol.Speech {
		return nil, nil, imageInputError("AI_MODEL_CONFIGURATION_INVALID", "speech")
	}
	f := tpl.Fields
	wire := map[string]any{f.Model: mc.Model, f.Prompt: in.Text, f.Voice: in.Voice, f.Format: in.Format}
	if in.Speed != 0 {
		wire[f.Speed] = in.Speed
	}
	req, err := buildTemplateRequest(ctx, mc, "speech", wire)
	return req, mc, err
}
func (c *speechClient) Validate(in contract.TTSRequest) error {
	_, _, err := speechRequest(context.Background(), in)
	return err
}
func (c *speechClient) Synthesize(ctx context.Context, in contract.TTSRequest) (*contract.TTSResponse, error) {
	req, mc, err := speechRequest(ctx, in)
	if err != nil {
		return nil, err
	}
	start := time.Now()
	res, err := sendTemplateRequest(req, mc)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	data, err := readTemplateResponse(res, 64<<20)
	if err != nil {
		return nil, err
	}
	typ := contract.AudioMIME(data)
	if typ == "" {
		return nil, templateResponseError("AI_OUTPUT_TYPE_MISMATCH", res, "audio")
	}
	return &contract.TTSResponse{HTTPStatus: res.StatusCode, Audio: data, TraceID: res.Header.Get("X-Request-ID"), Model: mc.Model, Provider: mc.Provider, LatencyMS: int(time.Since(start).Milliseconds())}, nil
}
