package main

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestMCPCatalogNotificationRefresh(t *testing.T) {
	for _, name := range []string{"unchanged", "schema changed", "tool removed", "refresh failed", "notification during refresh"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			live := &mcpLiveConnection{}
			notified := make(chan struct{}, 4)
			client := mcp.NewClient(&mcp.Implementation{Name: "catalog-test", Version: "1"}, &mcp.ClientOptions{
				ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) {
					live.catalogDirty.Store(true)
					notified <- struct{}{}
				},
			})
			server := mcp.NewServer(&mcp.Implementation{Name: "browser-fixture", Version: "1"}, nil)
			var calls atomic.Int32
			tool := &mcp.Tool{Name: "browser_tabs", InputSchema: map[string]any{"type": "object"}}
			handler := func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				calls.Add(1)
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "about:blank"}}}, nil
			}
			server.AddTool(tool, handler)
			var notifyDuringRefresh atomic.Bool
			server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
				return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
					if method == "tools/list" && notifyDuringRefresh.Load() {
						live.catalogDirty.Store(true)
					}
					return next(ctx, method, req)
				}
			})
			st, ct := mcp.NewInMemoryTransports()
			ss, err := server.Connect(ctx, st, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer ss.Close()
			live.session, err = client.Connect(ctx, ct, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer live.session.Close()
			// A redundant notification during initial capture must also be harmless.
			live.catalogDirty.Store(true)
			catalog, err := live.captureCatalog(ctx)
			if err != nil {
				t.Fatal(err)
			}
			result, err := live.session.CallTool(ctx, &mcp.CallToolParams{Name: tool.Name, Arguments: map[string]any{}})
			if err != nil {
				t.Fatal(err)
			}
			switch name {
			case "schema changed":
				server.AddTool(&mcp.Tool{Name: tool.Name, InputSchema: map[string]any{"type": "object", "required": []string{"url"}, "properties": map[string]any{"url": map[string]any{"type": "string"}}}}, handler)
			case "tool removed":
				server.RemoveTools(tool.Name)
			default:
				server.AddTool(tool, handler)
			}
			select {
			case <-notified:
			case <-ctx.Done():
				t.Fatal("catalog notification was not received")
			}
			if name == "refresh failed" {
				_ = live.session.Close()
			}
			notifyDuringRefresh.Store(name == "notification during refresh")
			err = live.checkCatalog(ctx)
			if (err != nil) != (name != "unchanged") {
				t.Fatalf("unexpected catalog validation result: %v", err)
			}
			if live.catalogRevision != catalog.Revision || calls.Load() != 1 || result.IsError || result.Content[0].(*mcp.TextContent).Text != "about:blank" {
				t.Fatal("refresh changed the captured catalog, replayed the tool, or modified its response")
			}
			if name == "unchanged" {
				if live.catalogDirty.Load() || live.checkCatalog(ctx) != nil {
					t.Fatal("redundant notification still blocks subsequent calls")
				}
			} else if name == "schema changed" || name == "tool removed" {
				// Even if the server reverts, a confirmed change stays blocked for this turn.
				server.AddTool(tool, handler)
				if err := live.checkCatalog(ctx); err == nil || !strings.Contains(err.Error(), "MCP catalog changed") {
					t.Fatalf("confirmed change no longer blocks calls: %v", err)
				}
			} else if !live.catalogDirty.Load() {
				t.Fatal("failed or unstable refresh cleared the pending notification")
			}
		})
	}
}
