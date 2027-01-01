// Package inputaudit captures only explicit text from the current user turn.
// It never serializes a request, response, tool call, or attachment.
package inputaudit

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

const MaxBytes = 64 << 10

type Text struct {
	Value     string
	Truncated bool
}

type builder struct {
	strings.Builder
	clipped bool
}

func (b *builder) add(raw any) {
	s, _ := raw.(string)
	if s == "" || b.clipped {
		return
	}
	if b.Len() != 0 && b.Len() < MaxBytes {
		b.WriteByte('\n')
	}
	if n := MaxBytes - b.Len(); len(s) > n {
		b.clipped = true
		for n > 0 && !utf8.RuneStart(s[n]) {
			n--
		}
		s = s[:n]
	}
	b.WriteString(s)
}

func object(v any) map[string]any { m, _ := v.(map[string]any); return m }
func list(v any) []any            { a, _ := v.([]any); return a }

// Only the final item can be new. Never search backwards through tool
// continuations, old user messages, or attachment-only submissions.
func (b *builder) message(v any, gemini bool) {
	m := object(v)
	role, _ := m["role"].(string)
	if role != "user" && !(gemini && m["role"] == nil) {
		return
	}
	if kind := m["type"]; kind != nil && kind != "message" {
		return
	}
	content := m["content"]
	if gemini {
		content = m["parts"]
	} else {
		b.add(content)
	}
	for _, v := range list(content) {
		if b.clipped {
			break
		}
		p := object(v)
		if gemini {
			if p["thought"] != nil || p["functionResponse"] != nil || p["inlineData"] != nil || p["fileData"] != nil || p["functionCall"] != nil {
				continue
			}
		} else if p["type"] != "text" && p["type"] != "input_text" {
			continue
		}
		b.add(p["text"])
	}
}

func Capture(req map[string]any, kind string) Text {
	if !Enabled() {
		return Text{}
	}
	return extract(req, kind)
}

func extract(req map[string]any, kind string) Text {
	var b builder
	switch kind {
	case "image", "video":
		b.add(req["prompt"])
	case "audio":
		b.add(req["input"])
	case "music":
		b.add(req["prompt"])
		b.add(req["gpt_description_prompt"])
	case "search":
		for _, item := range list(object(req["commands"])["search_query"]) {
			b.add(object(item)["q"])
			if b.clipped {
				break
			}
		}
		if b.Len() == 0 {
			b.add(req["input"])
		}
	case "responses":
		b.add(req["input"])
		if a := list(req["input"]); len(a) > 0 {
			b.message(a[len(a)-1], false)
		}
	case "gemini":
		if a := list(req["contents"]); len(a) > 0 {
			b.message(a[len(a)-1], true)
		} else {
			b.message(req["contents"], true)
		}
	case "openai", "claude":
		if a := list(req["messages"]); len(a) > 0 {
			b.message(a[len(a)-1], false)
		}
	}
	return Text{b.String(), b.clipped}
}

var masks = []*regexp.Regexp{
	regexp.MustCompile(`(?is)-----BEGIN [^-\r\n]*PRIVATE KEY-----.*?(?:-----END [^-\r\n]*PRIVATE KEY-----|$)`),
	regexp.MustCompile(`(?i)data:[^,\s]*;base64,[A-Za-z0-9+/_=\r\n-]*`),
	regexp.MustCompile(`(?im)\b(?:set-cookie|cookie|authorization)\s*:\s*[^\r\n]*`),
	regexp.MustCompile(`(?i)\b(?:bearer\s+|sk-|gh[pousr]_|github_pat_|AIza)[A-Za-z0-9._~+/=-]+`),
	regexp.MustCompile(`(?i)(?:api[_-]?key|authorization|password|passwd|token|access[_-]?token|refresh[_-]?token|secret|cookie|密码|密钥)["']?\s*[:=：]\s*(?:"[^"\n]*"?|'[^'\n]*'?|[^\s,;]+)`),
	regexp.MustCompile(`[A-Za-z0-9+/_-]{128,}={0,2}`),
}

func (t Text) clean() Text {
	s := strings.ToValidUTF8(strings.ReplaceAll(t.Value, "\x00", ""), "")
	for _, mask := range masks {
		s = mask.ReplaceAllString(s, "[redacted]")
	}
	s = strings.TrimSpace(s)
	if len(s) > MaxBytes {
		n := MaxBytes
		for !utf8.RuneStart(s[n]) {
			n--
		}
		s = s[:n]
		t.Truncated = true
	}
	t.Value = s
	return t
}
