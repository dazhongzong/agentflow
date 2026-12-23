package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestTools(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer af_delegate_test" || r.URL.Path != "/api/v1/admin/routes/get_route" {
			t.Error("unexpected request")
		}
		w.Write([]byte(`{"Target":1}`))
	}))
	defer backend.Close()
	s := server(strings.TrimPrefix(backend.URL, "http://"), "af_delegate_test")
	ct, st := mcp.NewInMemoryTransports()
	ss, err := s.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "demo", Version: "1"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	tools, err := cs.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 7 {
		t.Fatal("wrong tool surface")
	}
	for _, tool := range tools.Tools {
		if tool.Annotations == nil || tool.Annotations.ReadOnlyHint != (tool.Name != "submit_proposal") {
			t.Fatal("incorrect read-only hint", tool.Name)
		}
		if tool.Name == "approve" || tool.Name == "apply" {
			t.Fatal("human tool exposed")
		}
	}
	out, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "get_route", Arguments: map[string]any{}})
	if err != nil || out.IsError || out.StructuredContent == nil {
		t.Fatalf("MCP read %v %+v", err, out)
	}
}
