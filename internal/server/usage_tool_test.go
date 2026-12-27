package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMCPHandlerServesUsageTool(t *testing.T) {
	handler := testServer(t).mcpHandler()
	call := func(body string, out any) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:1"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			t.Fatalf("%d %s: %v", rec.Code, rec.Body, err)
		}
	}
	var list struct {
		Result struct {
			Tools []struct {
				Name        string `json:"name"`
				InputSchema struct {
					Properties map[string]any `json:"properties"`
				} `json:"inputSchema"`
				Annotations struct {
					ReadOnly bool `json:"readOnlyHint"`
				} `json:"annotations"`
			} `json:"tools"`
		} `json:"result"`
	}
	call(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, &list)
	found := 0
	for _, tool := range list.Result.Tools {
		if tool.Name == "usage" {
			found++
			if tool.InputSchema.Properties["intent"] == nil || !tool.Annotations.ReadOnly {
				t.Errorf("usage = %+v", tool)
			}
		}
	}
	if found != 1 {
		t.Fatalf("usage listed %d times", found)
	}
	var help struct {
		Result struct {
			IsError bool                    `json:"isError"`
			Content []struct{ Text string } `json:"content"`
		} `json:"result"`
	}
	call(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"usage","arguments":{"action":"help","intent":"Learn the inputs"}}}`, &help)
	if help.Result.IsError || len(help.Result.Content) != 1 || !strings.Contains(help.Result.Content[0].Text, "quota_known") {
		t.Fatalf("help = %+v", help)
	}
}
