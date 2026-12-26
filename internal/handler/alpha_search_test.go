package handler

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"fanapi/internal/model"

	"github.com/gin-gonic/gin"
)

func TestAlphaSearchRejectsInvalidRequestsBeforeRouting(t *testing.T) {
	for _, tc := range []struct {
		url, body string
		key       int64
		want      int
	}{
		{"/alpha/search", `{"model":"route"}`, 0, 401},
		{"/alpha/search?channel_id=42", `{"model":"route"}`, 1, 400},
		{alphaSearchRoute, `{"model":"route","channel_id":42}`, 1, 400},
		{alphaSearchRoute, `{"model":"route","stream":true}`, 1, 400},
		{alphaSearchRoute, `{"model":"route","stream":"true"}`, 1, 400},
		{alphaSearchRoute, `{"model":false}`, 1, 400},
		{alphaSearchRoute, `{"model":"  "}`, 1, 400},
		{alphaSearchRoute, `{"model":"route"}{}`, 1, 400},
		{alphaSearchRoute, `null`, 1, 400},
		{alphaSearchRoute, `[]`, 1, 400},
		{alphaSearchRoute, `{}`, 1, 400},
		{alphaSearchRoute, "", 1, 400},
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, tc.url, strings.NewReader(tc.body))
		c.Set("user_id", int64(100))
		c.Set("api_key_id", tc.key)
		AlphaSearchProxy(c)
		if w.Code != tc.want || w.Header().Get("X-Corr-Id") != "" {
			t.Fatalf("request %s: status=%d %s", tc.body, w.Code, w.Body.String())
		}
	}
}

func TestAlphaSearchRoutingAndWireFormat(t *testing.T) {
	const payload = `{"model":"route","stream":false,"id":"search-session","reasoning":{"effort":"max","context":"all_turns"},"commands":{"search_query":[{"q":"first"},{"q":"second","recency":1}]},"input":[{"type":"message","content":[{"type":"input_text","text":"news"}]}],"settings":{"external_web_access":true},"future_field":{"keep":9007199254740993}}`
	const reply = `{"output":"search result","results":[{"title":"news"}],"encrypted_output":"opaque","unknown":true}`
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/v1/alpha/search" || r.URL.RawQuery != "feature=standalone" {
			t.Errorf("target %s %s", r.Method, r.URL)
		}
		for h, v := range map[string]string{"Accept": "application/json", "Content-Type": "application/json", "User-Agent": "codex/test", "Originator": "codex", "Version": "2", "X-Codex-Turn-Metadata": "{}", "Authorization": "Bearer pool-fixture", "Cookie": "", "X-Api-Key": "", "Session_ID": "", "OpenAI-Beta": ""} {
			if r.Header.Get(h) != v {
				t.Errorf("unexpected header: %s", h)
			}
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		var got map[string]any
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.UseNumber()
		if err = dec.Decode(&got); err != nil {
			t.Error(err)
		}
		want, err := decodeAlphaSearch([]byte(payload))
		if err != nil {
			t.Error(err)
		}
		want["model"] = "resolved"
		expected, _ := json.Marshal(want)
		actual, _ := json.Marshal(got)
		if string(expected) != string(actual) || !strings.Contains(string(raw), "9007199254740993") || strings.Contains(string(raw), `"stream"`) {
			t.Errorf("changed search request: %s", raw)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, reply)
	}))
	defer s.Close()
	previous := http.DefaultTransport
	http.DefaultTransport = s.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = previous })
	t.Setenv("ALPHA_SEARCH_ORIGIN", s.URL)
	for _, suffix := range []string{"", "/", "/v1", "/v1/", "/v1/responses", "/responses", "/alpha/search", "/v1/alpha/search/"} {
		if got := alphaSearchURL(s.URL + suffix); got != s.URL+alphaSearchRoute {
			t.Errorf("%s -> %s", suffix, got)
		}
	}
	for _, wrong := range []string{"https://other.example/v1", s.URL + "/v1/chat/completions", s.URL + "/not-responses", s.URL + "/v1#fragment", "bad url"} {
		if alphaSearchURL(wrong) != "" {
			t.Errorf("accepted %q", wrong)
		}
	}
	original := model.Channel{ID: 1, Type: "llm", Model: "resolved", KeyPoolID: 9, Protocol: protocolResponses, Method: "POST", BaseURL: s.URL + "/v1/responses", BillingType: "token", IsActive: true, PassthroughBody: true, PassthroughHeaders: true, TimeoutMs: 5000, AuthType: "bearer", BillingConfig: model.JSON{"input_price_per_1m_tokens": 123}}
	other := original
	other.ID = 2
	other.BaseURL = "https://other.example/v1"
	chat := original
	chat.ID = 3
	chat.Protocol = protocolOpenAI
	noPool := original
	noPool.ID = 4
	noPool.KeyPoolID = 0
	disabled := original
	disabled.IsActive = false
	all := []model.Channel{other, chat, noPool, disabled, original}
	allowed := alphaSearchChannels(all)
	if len(allowed) != 1 || allowed[0].ID != 1 || allowed[0].BillingType != "count" || allowed[0].PassthroughBody || allowed[0].PassthroughHeaders || all[4].BillingType != "token" || !all[4].PassthroughBody || !all[4].PassthroughHeaders {
		t.Fatal("wrong candidate set or modified original channel")
	}
	if next := selectNextChannel(t.Context(), "route", []int64{1}, allowed, true); next != nil {
		t.Fatal("retry left the search pool")
	}
	ch := &allowed[0]
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/alpha/search?feature=standalone&key=client&api_key=client&model=other", strings.NewReader(payload))
	c.Set("raw_body", []byte(payload))
	c.Set("client_proto", protocolResponses)
	c.Set(llmRouteContextKey, alphaSearchRoute)
	for name, v := range map[string]string{"User-Agent": "codex/test", "Originator": "codex", "Version": "2", "X-Codex-Turn-Metadata": "{}", "Authorization": "Bearer client", "Cookie": "client", "X-Api-Key": "client", "Session_ID": "client", "OpenAI-Beta": "beta"} {
		c.Request.Header.Set(name, v)
	}
	source, err := decodeAlphaSearch([]byte(payload))
	if err != nil {
		t.Fatal(err)
	}
	key := &model.PoolKey{ID: 1, Value: "pool-fixture", BaseURLOverride: other.BaseURL}
	if _, err = prepareLLMUpstreamAttempt(c, ch, key, source, protocolResponses, ch.Model, false, ""); err == nil {
		t.Fatal("foreign key override accepted")
	}
	key.BaseURLOverride = s.URL + "/v1/"
	attempt, err := prepareLLMUpstreamAttempt(c, ch, key, source, protocolResponses, ch.Model, false, "")
	if err != nil || source["model"] != "route" || attempt.Target.URL != s.URL+alphaSearchRoute {
		t.Fatalf("attempt target or request: %s, %v", attempt.Target.URL, err)
	}
	headers, response, err := sendLLMRequest(c, ch, attempt.Request, key, attempt.Protocol, ch.Model, false)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := readAlphaSearchResult(response.Body)
	if err != nil || string(body) != reply || headers["Authorization"] != "" || headers["X-Codex-Turn-Metadata"] != "" {
		t.Errorf("search result or logged headers invalid: %v", err)
	}
	t.Setenv("ALPHA_SEARCH_ORIGIN", "")
	if len(alphaSearchChannels(all)) != 0 {
		t.Fatal("unconfigured origin accepted")
	}
}

func TestAlphaSearchResultRequiresSuccessfulSearch(t *testing.T) {
	for _, bad := range []string{"", "<html>OK</html>", `null`, `{}`, `{"output":"   "}`, `{"status":"failed","output":"none"}`, `{"success":false,"output":"bad"}`, `{"output":[],"usage":{"total_tokens":1}}`, `{"error":{"message":"bad"},"output":"x"}`, `{"output":"partial"`, `data: {"output":"x"}`} {
		if _, err := readAlphaSearchResult(strings.NewReader(bad)); err == nil {
			t.Errorf("would bill invalid response %q", bad)
		}
	}
	for _, good := range []string{`{"output":"no matches"}`, `{"encrypted_output":"opaque"}`, `{"output":"ok","usage":{"total_tokens":9999},"error":null}`} {
		body, err := readAlphaSearchResult(strings.NewReader(good))
		if err != nil || string(body) != good {
			t.Errorf("valid response changed: %s", body)
		}
	}
}
