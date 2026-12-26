package contract

import (
	"bytes"
	"net/http"
	"strings"
)

// AudioMIME checks the returned bytes, independent of a provider's Content-Type.
func AudioMIME(head []byte) string {
	if len(head) < 4 {
		return ""
	}
	switch {
	case bytes.HasPrefix(head, []byte("fLaC")):
		return "audio/flac"
	case bytes.HasPrefix(head, []byte("OggS")) && bytes.Contains(head[:min(len(head), 512)], []byte("OpusHead")):
		return "audio/ogg"
	case head[0] == 0xff && head[1]&0xf6 == 0xf0 && len(head) >= 7:
		return "audio/aac"
	case head[0] == 0xff && head[1]&0xe6 == 0xe2 && head[2]&0xf0 != 0xf0 && head[2]&0xc != 0xc:
		return "audio/mpeg"
	}
	if mime := http.DetectContentType(head); strings.HasPrefix(mime, "audio/") {
		return mime
	}
	return ""
}
