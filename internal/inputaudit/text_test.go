package inputaudit

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCurrentUserOnly(t *testing.T) {
	for _, tc := range []struct{ kind, body, want string }{
		{"openai", `{"messages":[{"role":"user","content":"old"},{"role":"assistant","content":"answer"},{"role":"user","content":[{"type":"text","text":"hi"},{"type":"image_url","text":"image"},{"type":"file","file_id":"x"},{"type":"text","text":"test"}]}]}`, "hi\ntest"},
		{"openai", `{"messages":[{"role":"user","content":"old"},{"role":"tool","content":"tool"}]}`, ""},
		{"claude", `{"system":"ignore","messages":[{"role":"user","content":[{"type":"tool_result","content":"private"},{"type":"document","text":"private"},{"type":"text","text":"ask"}]}]}`, "ask"},
		{"claude", `{"messages":[{"role":"user","content":"a"},{"role":"user","content":[{"type":"tool_result","text":"private"}]}]}`, ""},
		{"responses", `{"instructions":"hidden","input":"question"}`, "question"},
		{"responses", `{"input":[{"role":"developer","content":"hidden"},{"type":"message","role":"user","content":[{"type":"input_text","text":"new"},{"type":"input_file","text":"ignore"}]}]}`, "new"},
		{"responses", `{"input":[{"role":"user","content":"old"},{"type":"function_call_output","output":"private"}]}`, ""},
		{"responses", `{"input":[{"role":"user","content":"old"},{"role":"user","content":[{"type":"input_image","image_url":"url"}]}]}`, ""},
		{"gemini", `{"contents":[{"role":"model","parts":[{"text":"no"}]},{"role":"user","parts":[{"inlineData":{"data":"file"}},{"thought":true,"text":"no"},{"text":"问"}]}]}`, "问"},
		{"image", `{"prompt":"draw","image":"data","refer_images":["file"]}`, "draw"},
		{"video", `{"prompt":"video","refer_videos":["file"]}`, "video"},
		{"audio", `{"input":"say","voice":"ignore"}`, "say"},
		{"music", `{"prompt":"hello","gpt_description_prompt":"verse","tags":"ignore"}`, "hello\nverse"},
		{"search", `{"commands":{"search_query":[{"q":"query"}],"open":[{"url":"no"}]}}`, "query"},
	} {
		var req map[string]any
		if err := json.Unmarshal([]byte(tc.body), &req); err != nil {
			t.Fatal(err)
		}
		if got := extract(req, tc.kind); got.Value != tc.want || got.Truncated {
			t.Errorf("%s: got %#v want %q", tc.kind, got, tc.want)
		}
	}
}

func TestBoundedRedaction(t *testing.T) {
	raw := "test\x00 bearer abc123 password='red flag' api_key=secret42 sk-123 data:image/png;base64,abcd== " + strings.Repeat("7", 180) + "\n-----BEGIN RSA PRIVATE KEY-----\npeeled"
	got := Text{Value: raw}.clean().Value
	for _, bad := range []string{"\x00", "abc123", "red flag", "secret42", "sk-123", "abcd", "7777", "peeled"} {
		if strings.Contains(got, bad) {
			t.Errorf("redaction failed for %q", bad)
		}
	}
	msg := strings.Repeat("中", 30000)
	bounded := extract(map[string]any{"input": msg}, "responses").clean()
	if !bounded.Truncated || len(bounded.Value) != 65535 || !utf8.ValidString(bounded.Value) {
		t.Fatal("invalid UTF-8 truncation")
	}
}
