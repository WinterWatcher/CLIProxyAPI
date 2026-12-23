package pluginhost

import (
	"bytes"
	"encoding/base64"
	"testing"

	"github.com/MoeForge/moego/ojson"
)

func TestNormalizePayloadImageMIMEs(t *testing.T) {
	jpegB64 := base64.StdEncoding.EncodeToString([]byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01})
	pngB64 := base64.StdEncoding.EncodeToString([]byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D})

	t.Run("openai chat image_url jpeg declared as png", func(t *testing.T) {
		in := []byte(`{"model":"agy/gemini-4-carbon-low","messages":[{"role":"user","content":[{"type":"text","text":"hi"},{"type":"image_url","image_url":{"url":"data:image/png;base64,` + jpegB64 + `"}}]}]}`)
		out := normalizePayloadImageMIMEs(in)
		got := ojson.GetBytesNoCopy(out, "messages.0.content.1.image_url.url").String()
		want := "data:image/jpeg;base64," + jpegB64
		if got != want {
			t.Fatalf("url = %q, want %q", got, want)
		}
	})

	t.Run("gemini inlineData and inline_data jpeg declared as png", func(t *testing.T) {
		in := []byte(`{"request":{"contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"image/png","data":"` + jpegB64 + `"}},{"inline_data":{"mime_type":"image/png","data":"` + jpegB64 + `"}}]}]}}`)
		out := normalizePayloadImageMIMEs(in)
		if got := ojson.GetBytesNoCopy(out, "request.contents.0.parts.0.inlineData.mimeType").String(); got != "image/jpeg" {
			t.Fatalf("inlineData.mimeType = %q, want image/jpeg", got)
		}
		if got := ojson.GetBytesNoCopy(out, "request.contents.0.parts.1.inline_data.mime_type").String(); got != "image/jpeg" {
			t.Fatalf("inline_data.mime_type = %q, want image/jpeg", got)
		}
	})

	t.Run("claude base64 media_type png declared as jpeg", func(t *testing.T) {
		in := []byte(`{"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/jpeg","data":"` + pngB64 + `"}}]}]}`)
		out := normalizePayloadImageMIMEs(in)
		if got := ojson.GetBytesNoCopy(out, "messages.0.content.0.source.media_type").String(); got != "image/png" {
			t.Fatalf("media_type = %q, want image/png", got)
		}
	})

	t.Run("matching mime and dummy text payload untouched", func(t *testing.T) {
		in := []byte(`{"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,` + pngB64 + `"}},{"type":"image_url","image_url":{"url":"data:image/png;base64,aGVsbG8="}}]}]}`)
		out := normalizePayloadImageMIMEs(in)
		if !bytes.Equal(out, in) {
			t.Fatalf("expected payload untouched, got %s", out)
		}
	})
}
