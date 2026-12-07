package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// StdioBridgeOptions 配置 `mcp-stdio` 子命令与远端/本机 Streamable HTTP MCP 网关的转发参数。
type StdioBridgeOptions struct {
	URL     string
	Token   string
	Timeout time.Duration
	Client  *http.Client
}

// RunStdioBridge 从 r 读取按行分隔的 JSON-RPC 2.0 消息，转发至 HTTP MCP 端点并将响应写回 w。
func RunStdioBridge(ctx context.Context, r io.Reader, w io.Writer, opts StdioBridgeOptions) error {
	targetURL := strings.TrimSpace(opts.URL)
	if targetURL == "" {
		targetURL = "http://127.0.0.1:18080/admin/api/v1/mcp?scope=studio&mode=full"
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 360 * time.Second
	}
	client := opts.Client
	if client == nil {
		client = &http.Client{Timeout: timeout}
	}

	reader := bufio.NewReader(r)
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line, readErr := reader.ReadBytes('\n')
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			if err := forwardStdioLine(ctx, client, targetURL, opts.Token, timeout, trimmed, w); err != nil {
				return err
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return nil
			}
			return readErr
		}
	}
}

func forwardStdioLine(
	ctx context.Context,
	client *http.Client,
	targetURL string,
	token string,
	timeout time.Duration,
	payload []byte,
	w io.Writer,
) error {
	var rawObj map[string]json.RawMessage
	var reqID interface{}
	hasID := false
	if err := json.Unmarshal(payload, &rawObj); err == nil {
		if idRaw, ok := rawObj["id"]; ok && len(bytes.TrimSpace(idRaw)) > 0 && string(bytes.TrimSpace(idRaw)) != "null" {
			hasID = true
			_ = json.Unmarshal(idRaw, &reqID)
		}
	}

	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, targetURL, bytes.NewReader(payload))
	if err != nil {
		if !hasID {
			return nil
		}
		return writeRPCErrorLine(w, reqID, CodeInternalError, err.Error())
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if tok := strings.TrimSpace(token); tok != "" {
		req.Header.Set("X-Admin-Token", tok)
		req.Header.Set("Authorization", "Bearer "+tok)
	}

	resp, err := client.Do(req)
	if err != nil {
		if !hasID {
			return nil
		}
		return writeRPCErrorLine(w, reqID, CodeToolError, fmt.Sprintf("mcp-stdio upstream request failed: %v", err))
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		if !hasID {
			return nil
		}
		return writeRPCErrorLine(w, reqID, CodeToolError, fmt.Sprintf("mcp-stdio read response failed: %v", err))
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if !hasID {
			return nil
		}
		return writeRPCErrorLine(w, reqID, CodeToolError, fmt.Sprintf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody))))
	}

	if !hasID {
		return nil
	}

	cleanResp := bytes.TrimSpace(respBody)
	if len(cleanResp) == 0 {
		return nil
	}
	// 压缩为单行 JSON 写入 stdout，避免多行缩进破坏按行解析的 stdio 客户端
	var compacted bytes.Buffer
	if json.Compact(&compacted, cleanResp) == nil {
		cleanResp = compacted.Bytes()
	}
	if _, err := w.Write(append(cleanResp, '\n')); err != nil {
		return err
	}
	return nil
}

func writeRPCErrorLine(w io.Writer, id interface{}, code int, msg string) error {
	resp := RPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error: &RPCError{
			Code:    code,
			Message: msg,
		},
	}
	b, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, '\n'))
	return err
}
