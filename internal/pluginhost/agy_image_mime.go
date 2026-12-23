package pluginhost

import (
	"bytes"
	"encoding/base64"
	"net/http"
	"strconv"
	"strings"

	"github.com/MoeForge/moego/ojson"
)

type imageMIMEPatch struct {
	path  string
	value string
}

var imageMIMEMetaKeys = []string{"mimeType", "mime_type", "media_type", "mediaType"}

func hasImageMIMEHint(payload []byte) bool {
	return bytes.Contains(payload, []byte("image/")) ||
		bytes.Contains(payload, []byte("IMAGE/")) ||
		bytes.Contains(payload, []byte("Image/"))
}

// normalizePayloadImageMIMEs inspects JSON request payloads for base64-encoded
// images whose declared image/* MIME type does not match their actual magic bytes
// (for example, a JPEG payload declared as image/png) and rewrites only the
// mismatched MIME declarations. Payloads without mismatches are returned untouched.
func normalizePayloadImageMIMEs(payload []byte) []byte {
	if len(payload) == 0 || !hasImageMIMEHint(payload) || !ojson.ValidBytes(payload) {
		return payload
	}
	root := ojson.ParseBytes(payload)
	var patches []imageMIMEPatch
	collectImageMIMEPatches(root, "", &patches)
	if len(patches) == 0 {
		return payload
	}
	doc := ojson.NewDoc(payload)
	for _, p := range patches {
		_ = doc.Set(p.path, p.value)
	}
	return doc.Bytes()
}

func collectImageMIMEPatches(res ojson.Result, path string, patches *[]imageMIMEPatch) {
	if res.IsObject() {
		dataRes := res.Get("data")
		if dataRes.Type == ojson.String && dataRes.Str != "" {
			for _, key := range imageMIMEMetaKeys {
				mimeRes := res.Get(key)
				if mimeRes.Type != ojson.String {
					continue
				}
				declared := strings.TrimSpace(mimeRes.Str)
				if !isDeclaredImageMIME(declared) {
					continue
				}
				if detected := detectImageMIMEFromBase64(dataRes.Str); detected != "" && !strings.EqualFold(detected, declared) {
					*patches = append(*patches, imageMIMEPatch{
						path:  joinOJSONPath(path, escapeOJSONPathKey(key)),
						value: detected,
					})
				}
			}
		}
		res.ForEach(func(k, v ojson.Result) bool {
			key := k.Str
			if key == "data" && v.Type == ojson.String && !hasDataURLPrefix(v.Str) {
				return true
			}
			collectImageMIMEPatches(v, joinOJSONPath(path, escapeOJSONPathKey(key)), patches)
			return true
		})
		return
	}
	if res.IsArray() {
		idx := 0
		res.ForEach(func(_, v ojson.Result) bool {
			collectImageMIMEPatches(v, joinOJSONPath(path, strconv.Itoa(idx)), patches)
			idx++
			return true
		})
		return
	}
	if res.Type == ojson.String && hasDataURLPrefix(res.Str) {
		if fixed, changed := normalizeImageDataURL(res.Str); changed {
			*patches = append(*patches, imageMIMEPatch{
				path:  path,
				value: fixed,
			})
		}
	}
}

func isDeclaredImageMIME(mimeType string) bool {
	return len(mimeType) > len("image/") && strings.EqualFold(mimeType[:len("image/")], "image/")
}

func hasDataURLPrefix(value string) bool {
	return len(value) >= 5 && strings.EqualFold(value[:5], "data:")
}

func normalizeImageDataURL(value string) (string, bool) {
	if !hasDataURLPrefix(value) {
		return value, false
	}
	rest := value[5:]
	comma := strings.IndexByte(rest, ',')
	if comma <= 0 || comma == len(rest)-1 {
		return value, false
	}
	meta := rest[:comma]
	payload := rest[comma+1:]
	parts := strings.Split(meta, ";")
	declared := strings.TrimSpace(parts[0])
	if !isDeclaredImageMIME(declared) {
		return value, false
	}
	hasBase64 := false
	for _, p := range parts[1:] {
		if strings.EqualFold(strings.TrimSpace(p), "base64") {
			hasBase64 = true
			break
		}
	}
	if !hasBase64 {
		return value, false
	}
	detected := detectImageMIMEFromBase64(payload)
	if detected == "" || strings.EqualFold(detected, declared) {
		return value, false
	}
	parts[0] = detected
	return value[:5] + strings.Join(parts, ";") + "," + payload, true
}

func detectImageMIMEFromBase64(b64 string) string {
	b64 = strings.TrimSpace(b64)
	if b64 == "" {
		return ""
	}
	if hasDataURLPrefix(b64) {
		if idx := strings.IndexByte(b64, ','); idx != -1 {
			b64 = strings.TrimSpace(b64[idx+1:])
		}
	}
	// 512 raw bytes need at most 684 base64 characters; strip any line breaks in the prefix.
	var buf [684]byte
	n := 0
	for i := 0; i < len(b64) && n < len(buf); i++ {
		c := b64[i]
		if c == '\r' || c == '\n' || c == ' ' || c == '\t' {
			continue
		}
		buf[n] = c
		n++
	}
	if n < 4 {
		return ""
	}
	sampleLen := n - (n % 4)
	sample := string(buf[:sampleLen])
	raw, err := base64.StdEncoding.DecodeString(sample)
	if err != nil {
		trimmed := strings.TrimRight(sample, "=")
		raw, err = base64.RawStdEncoding.DecodeString(trimmed)
		if err != nil {
			raw, err = base64.RawURLEncoding.DecodeString(trimmed)
			if err != nil {
				return ""
			}
		}
	}
	if len(raw) == 0 {
		return ""
	}
	detected := http.DetectContentType(raw)
	if isDeclaredImageMIME(detected) {
		return detected
	}
	return ""
}

func joinOJSONPath(prefix, segment string) string {
	if prefix == "" {
		return segment
	}
	return prefix + "." + segment
}

func escapeOJSONPathKey(key string) string {
	if !strings.ContainsAny(key, `\.*?`) {
		return key
	}
	var b strings.Builder
	b.Grow(len(key) + 4)
	for i := 0; i < len(key); i++ {
		switch key[i] {
		case '\\', '.', '*', '?':
			b.WriteByte('\\')
		}
		b.WriteByte(key[i])
	}
	return b.String()
}
