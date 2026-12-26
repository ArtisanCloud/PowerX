package openai

import (
	"bytes"
	"fmt"
	"mime/multipart"
	"net/textproto"
	"strings"
)

// multipartImageEdit 只接收经过完整解码和限额检查的图片，沿用输入顺序和原始字节。
func multipartImageEdit(imageField string, fields map[string]any, references []validatedImageReference) (*bytes.Buffer, string, error) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for key, value := range fields {
		if err := form.WriteField(key, fmt.Sprint(value)); err != nil {
			return nil, "", err
		}
	}
	for i, ref := range references {
		h := make(textproto.MIMEHeader)
		h.Set("Content-Type", ref.mime)
		h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="reference-%d.%s"`, imageField, i+1, strings.TrimPrefix(ref.mime, "image/")))
		part, err := form.CreatePart(h)
		if err != nil {
			return nil, "", err
		}
		if _, err := part.Write(ref.data); err != nil {
			return nil, "", err
		}
	}
	if err := form.Close(); err != nil {
		return nil, "", err
	}
	return &body, form.FormDataContentType(), nil
}
