package protocol

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestControlledTemplates(t *testing.T) {
	list := Templates()
	require.Len(t, list, 6)
	seen := map[string]bool{}
	for _, v := range list {
		require.False(t, seen[v.ID])
		seen[v.ID] = true
		require.Equal(t, "POST", v.Method)
		require.Equal(t, "model", v.Fields.Model)
		switch v.ID {
		case Generate, EditJSON, EditMultipart:
			require.Equal(t, "output_format", v.Fields.Format)
			require.Equal(t, "n", v.Fields.Count)
			require.Equal(t, "prompt", v.Fields.Prompt)
			require.Equal(t, v.ID != Generate, v.PreserveOrder)
			if v.ID == EditJSON {
				require.Equal(t, "images", v.ImageField)
				require.Equal(t, "image_url", v.ItemField)
			} else if v.ID == EditMultipart {
				require.Equal(t, "image[]", v.ImageField)
				require.Empty(t, v.ItemField)
			}
		case Chat:
			require.Equal(t, "messages", v.Fields.Messages)
			require.Equal(t, "max_tokens", v.Fields.MaxTokens)
		case Responses:
			require.Equal(t, "input", v.Fields.Messages)
			require.Equal(t, "max_output_tokens", v.Fields.MaxTokens)
		case Speech:
			require.Equal(t, "input", v.Fields.Prompt)
			require.Equal(t, "response_format", v.Fields.Format)
		}
		require.True(t, strings.HasPrefix(v.Path, "/"))
		require.NotContains(t, v.Path, "//")
		got, ok := Lookup(v.ID)
		require.True(t, ok)
		require.Equal(t, v, got)
	}
	list[0].Path = "other"
	list[0].Fields.Format = "overridden"
	tpl, ok := Lookup(Generate)
	require.True(t, ok)
	require.Equal(t, "/images/generations", tpl.Path)
	require.Equal(t, "output_format", tpl.Fields.Format)
	_, ok = Lookup("https://example.invalid")
	require.False(t, ok)
}

func TestResolverRejectsInvalidDeclarationsAndDriverOverrides(t *testing.T) {
	connection := DefaultConnection("example")
	for _, tc := range []struct {
		modality string
		policy   Policy
		field    string
	}{
		{"image", Policy{}, "protocol"},
		{"image", Policy{Protocol: Chat}, "protocol"},
		{"image", Policy{Protocol: "POST /images/generations"}, "protocol"},
		{"image", Policy{EditProtocol: Generate}, "edit_protocol"},
		{"image", Policy{EditProtocol: EditJSON, Limits: Ceiling()}, "reference_images"},
		{"image", Policy{Protocol: Generate, InputFormats: []string{"png"}}, "edit_protocol"},
		{"image", Policy{Protocol: Generate, MaxCount: 11}, "max_count"},
		{"image", Policy{Protocol: Generate, Transparent: true, Formats: []string{"jpeg"}}, "transparent"},
		{"image", Policy{Protocol: Generate, Sizes: []string{"4096x4096"}}, "sizes"},
		{"image", Policy{Protocol: Generate, Formats: []string{"png", "png"}}, "formats"},
		{"image", Policy{Protocol: Generate, Qualities: []string{"custom"}}, "qualities"},
		{"image", Policy{Protocol: Generate, InputFormats: []string{"svg"}}, "input_formats"},
		{"llm", Policy{Protocol: Chat, MaxCount: 1}, "modality"},
		{"vlm", Policy{Protocol: Responses, EditProtocol: EditMultipart}, "modality"},
		{"audio_tts", Policy{Protocol: Chat}, "protocol"},
		{"video", Policy{Protocol: Speech}, "protocol"},
	} {
		_, err := Resolve(tc.modality, tc.policy, connection)
		require.ErrorIs(t, err, Invalid(tc.field))
	}
	for _, tc := range []struct {
		change func(*Connection)
		field  string
	}{
		{func(c *Connection) { c.TimeoutSeconds = 301 }, "timeout_seconds"},
		{func(c *Connection) { c.Enabled = false }, "connection_disabled"},
		{func(c *Connection) { c.MaxRequestBytes = MaxRequestBytes + 1 }, "max_request_bytes"},
		{func(c *Connection) { c.MaxRequestBytes = 0 }, "max_request_bytes"},
		{func(c *Connection) { c.MaxImages = MaxImages + 1 }, "max_images"},
		{func(c *Connection) { c.MaxImagePixels = MaxPixels + 1 }, "max_image_pixels"},
		{func(c *Connection) { c.MaxImageBytes = MaxImageBytes + 1 }, "max_image_bytes"},
		{func(c *Connection) { c.MaxTotalImageBytes = MaxTotalBytes + 1 }, "max_total_image_bytes"},
		{func(c *Connection) { c.Allowed = []string{Generate, Generate} }, "allowed_protocols"},
		{func(c *Connection) { c.Allowed = []string{Generate, "file:///test"} }, "allowed_protocols"},
		{func(c *Connection) { c.Allowed = []string{EditJSON} }, "protocol"},
	} {
		c := connection
		tc.change(&c)
		_, err := Resolve("image", Policy{Protocol: Generate}, c)
		require.ErrorIs(t, err, Invalid(tc.field))
	}
	for _, voice := range []string{"", " ", strings.Repeat("a", 129), "a\nb", " name", "name\x00"} {
		require.False(t, ValidVoice(voice))
	}
	require.True(t, ValidVoice("v-1"))
}

func TestEffectiveLimitsMatchEncodingAndEditOnly(t *testing.T) {
	c := DefaultConnection("example")
	c.MaxImages = 3
	c.MaxRequestBytes = 1 << 20
	c.MaxImagePixels = 5000
	p := Policy{EditProtocol: EditJSON, Limits: Ceiling(), InputFormats: []string{"png"}}
	for _, tpl := range []string{EditJSON, EditMultipart} {
		p.EditProtocol = tpl
		actual, err := Resolve("image", p, c)
		require.NoError(t, err)
		require.Empty(t, actual.Select(false))
		require.Equal(t, tpl, actual.Select(true))
		require.Equal(t, 3, actual.MaxImages)
		require.EqualValues(t, 5000, actual.MaxImagePixels)
		capacity := c.MaxRequestBytes - 16384
		if tpl == EditJSON {
			capacity = capacity / 4 * 3
		}
		require.Equal(t, capacity, actual.MaxTotalImageBytes)
		require.Equal(t, capacity, actual.MaxImageBytes)
	}
	c.MaxImages = 0
	_, err := Resolve("image", p, c)
	require.ErrorIs(t, err, Invalid("max_images"))
	p.Protocol = Generate
	actual, err := Resolve("image", p, c)
	require.NoError(t, err)
	require.Empty(t, actual.EditProtocol)
	require.Empty(t, actual.InputFormats)
	require.Zero(t, actual.Limits)
	require.Equal(t, Generate, actual.Select(false))
	c.Allowed = []string{Generate}
	_, err = Resolve("image", p, c)
	require.ErrorIs(t, err, Invalid("edit_protocol"))
}
