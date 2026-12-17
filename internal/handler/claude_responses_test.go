package handler

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"fanapi/internal/model"
	"fanapi/internal/protocol"
	"github.com/gin-gonic/gin"
)

func TestClaudeWireBodyAndTarget(t *testing.T) {
	const raw = `{ "model":"demo","messages":[{"role":"user","content":"hi"}],"max_tokens":128 }`
	for _, tc := range []struct{ proto, path string }{
		{protocolResponses, "/v1/responses"}, {protocolOpenAI, "/v1/chat/completions"}, {protocolClaude, "/v1/messages"},
	} {
		t.Run(tc.proto, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				if r.URL.RequestURI() != tc.path+"?keep=1" {
					t.Errorf("path %s", r.URL)
				}
				if tc.proto == protocolClaude && string(b) != raw {
					t.Error("native body rewritten")
				}
				if tc.proto == protocolResponses && (!strings.Contains(string(b), `"input"`) || strings.Contains(string(b), `"messages"`)) {
					t.Errorf("unconverted %s", b)
				}
				w.Write([]byte("{}"))
			}))
			defer srv.Close()
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/messages", nil)
			c.Set("client_proto", protocolClaude)
			c.Set(llmRouteContextKey, "/v1/messages")
			c.Set("raw_body", []byte(raw))
			ch := &model.Channel{Protocol: tc.proto, BaseURL: "https://unused.invalid/v1", PassthroughBody: true, TimeoutMs: 3000}
			pk := &model.PoolKey{BaseURLOverride: srv.URL + "/v1/?keep=1"}
			var req map[string]interface{}
			if err := json.Unmarshal([]byte(raw), &req); err != nil {
				t.Fatal(err)
			}
			a, err := prepareLLMUpstreamAttempt(c, ch, pk, req, protocolClaude, "demo", false, "")
			if err != nil {
				t.Fatal(err)
			}
			if a.Protocol != tc.proto || a.Target.URL != srv.URL+tc.path+"?keep=1" {
				t.Fatal(a.Target)
			}
			_, resp, err := sendLLMRequest(c, ch, a.Request, pk, a.Protocol, "demo", false)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
		})
	}
}

func TestClaudeResponsesToolRoundTrip(t *testing.T) {
	var req map[string]interface{}
	if err := json.Unmarshal([]byte(`{"tools":[{"name":"probe","input_schema":{"type":"object"}}],"tool_choice":{"type":"tool","name":"probe"},"messages":[{"role":"assistant","content":[{"type":"tool_use","id":"callA","name":"probe","input":{"x":1}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"callA","content":"ok"},{"type":"text","text":"continue"}]}]}`), &req); err != nil {
		t.Fatal(err)
	}
	norm, err := protocol.NormalizeClientRequest(req, "claude")
	if err != nil {
		t.Fatal(err)
	}
	body, err := protocol.ConvertRequest(norm, "responses")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(body)
	for _, s := range []string{`"tools":[{`, `"tool_choice":{"name":"probe","type":"function"}`, `"type":"function_call"`, `"type":"function_call_output"`, `"output":"ok"`, `"continue"`} {
		if !strings.Contains(string(b), s) {
			t.Fatalf("missing %s in %s", s, b)
		}
	}
	if strings.Count(string(b), `"call_id":"callA"`) != 2 {
		t.Fatal(string(b))
	}
	const item = `{"type":"function_call","id":"fc_1","call_id":"callA","name":"probe","arguments":"{\"x\":1}"}`
	const res = `{"id":"r1","model":"demo","output":[` + item + `],"usage":{"input_tokens":12,"output_tokens":6}}`
	mid, err := protocol.ConvertSyncResponse([]byte(res), "responses")
	if err != nil {
		t.Fatal(err)
	}
	msg, err := protocol.ConvertResponseToClient(mid, "claude")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{`"id":"callA"`, `"input":{"x":1}`, `"stop_reason":"tool_use"`} {
		if !strings.Contains(string(msg), s) {
			t.Fatal(string(msg))
		}
	}
	c := protocol.NewSSEConverter("responses", "claude")
	var lines []string
	for _, ev := range []string{`{"type":"response.output_item.added","item":{"type":"function_call","name":"probe","call_id":"callA"}}`, `{"type":"response.function_call_arguments.delta","delta":"{\"x\":1}"}`, `{"type":"response.output_item.done","item":` + item + `}`, `{"type":"response.completed","response":` + res + `}`} {
		lines = append(lines, c.Convert("data: "+ev)...)
	}
	out := strings.Join(append(lines, c.Flush()...), "\n")
	for _, s := range []string{`"id":"callA"`, `"partial_json":"{\"x\":1}"`, `"stop_reason":"tool_use"`, "event: message_stop"} {
		if strings.Count(out, s) != 1 {
			t.Fatal(out)
		}
	}
}
