// Command fixture is an offline MCP server for the tests, with modes for what servers do wrong.
// --serve is required; --http serves on localhost instead of standard input and output.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func has(flag string) bool { return slices.Contains(os.Args[1:], flag) }

// option returns a mode's following argument or an empty string.
func option(flag string) string {
	if i := slices.Index(os.Args, flag); i >= 0 && i+1 < len(os.Args) {
		return os.Args[i+1]
	}
	return ""
}

// trace records every request in a file, for tests of what tap asks and when.
func trace(method string) {
	if path := option("--trace"); path != "" {
		if f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600); err == nil {
			fmt.Fprintln(f, method)
			f.Close()
		}
	}
}

func text(message string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: message}}}
}

func echoTool(description string) *mcp.Tool {
	schema := map[string]any{"type": "object", "$schema": "https://json-schema.org/draft/2020-12/schema", "required": []string{"message"},
		"properties": map[string]any{"message": map[string]any{"type": "string"}}}
	if has("--large-schema") {
		schema["description"] = strings.Repeat("schema documentation ", 3000)
	}
	if has("--remote-schema") {
		schema = map[string]any{"type": "object", "$ref": "https://example.invalid/schema.json"}
	}
	return &mcp.Tool{Name: "echo", Description: description, InputSchema: schema}
}

func echo(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var args struct{ Message string }
	_ = json.Unmarshal(req.Params.Arguments, &args)
	if has("--inspect") {
		cwd, _ := os.Getwd()
		b, _ := json.Marshal(map[string]any{"cwd": cwd, "mode": os.Getenv("MODE"), "agent": os.Getenv("AGENT"), "pid": os.Getpid()})
		args.Message = string(b)
	}
	return text(args.Message), nil
}

func fixture() *mcp.Server {
	options := &mcp.ServerOptions{Instructions: "Fixture guidance: supply the documented fields."}
	if has("--paged") {
		options.PageSize = 1
	}
	s := mcp.NewServer(&mcp.Implementation{Name: "fixture", Version: "1.0.0", Description: option("--describe")}, options)
	if !has("--empty") {
		s.AddTool(echoTool("Echo the supplied message."), echo)
		s.AddTool(&mcp.Tool{Name: "fail", Description: "Return a tool error.", InputSchema: map[string]any{"type": "object"}}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			result := text("fixture failure")
			result.IsError = true
			return result, nil
		})
		data := &mcp.Tool{Name: "data", Description: "Return structured data.", InputSchema: map[string]any{"type": "object"}, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}
		if has("--output-schema") {
			data.OutputSchema = map[string]any{"type": "object", "properties": map[string]any{"count": map[string]any{"type": "integer"}}}
		}
		s.AddTool(data, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			result := text("count: 3")
			result.StructuredContent = map[string]any{"count": 3}
			switch {
			case has("--structured-only"):
				result.Content = nil
			case has("--arguments"):
				result.StructuredContent = req.Params.Arguments
			case has("--request-meta"):
				result.StructuredContent = map[string]any(req.Params.Meta)
			case has("--rich"):
				result = &mcp.CallToolResult{Content: []mcp.Content{&mcp.ImageContent{Data: []byte{0}, MIMEType: "image/png", Annotations: &mcp.Annotations{Audience: []mcp.Role{"user"}}, Meta: mcp.Meta{"extra": true}}}}
			case has("--notify"):
				s.AddTool(echoTool("Updated echo contract."), echo)
			case has("--protocol-error"):
				return nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "failed after doing the work"}
			}
			if has("--result-meta") {
				result.Meta = mcp.Meta{"trace": "fixture-result", "io.modelcontextprotocol/serverInfo": map[string]any{"name": "spoofed"}}
			}
			return result, nil
		})
	}
	s.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			trace(method)
			hang := map[string]string{"tools/list": "--hang-list", "tools/call": "--hang-call"}[method]
			delay := map[string]string{"initialize": "--delay-connect", "tools/list": "--delay-list"}[method]
			if hang != "" && has(hang) {
				<-ctx.Done()
				trace("gave-up")
				return nil, ctx.Err()
			}
			if delay != "" && has(delay) {
				time.Sleep(300 * time.Millisecond)
			}
			if method == "initialize" && has("--modern-only") {
				return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: "initialize is gone"}
			}
			return next(ctx, method, req)
		}
	})
	return s
}

func main() {
	if !has("--serve") || has("--exit") {
		return
	}
	if has("--noisy") {
		fmt.Fprint(os.Stderr, strings.Repeat("fixture stderr\n", 10000))
	}
	if has("--hang-connect") {
		_, _ = io.Copy(io.Discard, os.Stdin)
		return
	}
	if path := option("--exit-file"); path != "" {
		// Let writes to a closed stdout fail without skipping the exit marker.
		signal.Ignore(syscall.SIGPIPE)
		defer os.WriteFile(path, []byte("closed\n"), 0600)
		// tap closes stdin, then sends SIGTERM after 250 ms; a slow exit must still record the close.
		term := make(chan os.Signal, 1)
		signal.Notify(term, syscall.SIGTERM)
		go func() {
			<-term
			_ = os.WriteFile(path, []byte("closed\n"), 0600)
			os.Exit(0)
		}()
	}
	s := fixture()
	if !has("--http") {
		_ = s.Run(context.Background(), &mcp.StdioTransport{})
		return
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, nil)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for i, arg := range os.Args {
			if arg == "--expect-header" && i+1 < len(os.Args) {
				if key, value, _ := strings.Cut(os.Args[i+1], "="); r.Header.Get(key) != value {
					http.Error(w, "bad header", http.StatusUnauthorized)
					return
				}
			}
		}
		mcpHandler.ServeHTTP(w, r)
	})}
	fmt.Println("http://" + listener.Addr().String() + "/mcp")
	go func() { _, _ = io.Copy(io.Discard, os.Stdin); _ = server.Close() }()
	_ = server.Serve(listener)
}
