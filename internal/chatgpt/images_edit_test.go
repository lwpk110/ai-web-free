package chatgpt

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"ai-web-free/httpclient"
	"ai-web-free/internal/accounts"
)

type routeMockHTTPClient struct {
	handler func(method httpclient.HttpMethod, reqURL string, body string) (*http.Response, error)
}

func (m *routeMockHTTPClient) Request(method httpclient.HttpMethod, reqURL string, _ httpclient.Headers, _ []*http.Cookie, body io.Reader) (*http.Response, error) {
	bodyStr := ""
	if body != nil {
		b, _ := io.ReadAll(body)
		bodyStr = string(b)
	}
	return m.handler(method, reqURL, bodyStr)
}

func (m *routeMockHTTPClient) SetProxy(_ string) error                  { return nil }
func (m *routeMockHTTPClient) SetCookies(_ string, _ []*http.Cookie)  {}
func (m *routeMockHTTPClient) GetCookies(_ string) []*http.Cookie       { return nil }

func TestCollectImageResultsExcludesUserReferenceEchoForEditFlow(t *testing.T) {
	const (
		refFileID = "file-ref-source-1"
		genFileID = "file-gen-output-2"
	)

	mockClient := &routeMockHTTPClient{
		handler: func(_ httpclient.HttpMethod, reqURL string, _ string) (*http.Response, error) {
			if strings.Contains(reqURL, "/files/"+refFileID+"/download") {
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"status":"success","download_url":"https://cdn.example.com/original-ref.png"}`)),
				}, nil
			}
			if strings.Contains(reqURL, "/files/"+genFileID+"/download") {
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"status":"success","download_url":"https://cdn.example.com/generated-edit.png"}`)),
				}, nil
			}
			return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
		},
	}

	sseBody := strings.Join([]string{
		// User input_message & user message echoing uploaded reference image first
		`data: {"conversation_id":"conv-edit-1","input_message":{"id":"msg-u1","author":{"role":"user"},"content":{"content_type":"multimodal_text","parts":[{"content_type":"image_asset_pointer","asset_pointer":"file-service://` + refFileID + `"},"change jacket to crimson"]},"metadata":{"attachments":[{"id":"` + refFileID + `","name":"ref.png"}]}}}`,
		`data: {"conversation_id":"conv-edit-1","message":{"id":"msg-u1","author":{"role":"user"},"recipient":"all","content":{"content_type":"multimodal_text","parts":[{"content_type":"image_asset_pointer","asset_pointer":"file-service://` + refFileID + `"},"change jacket"]}}}`,
		// Assistant/tool message that even references the input file_id in metadata, alongside the newly generated asset_pointer
		`data: {"conversation_id":"conv-edit-1","message":{"id":"msg-a1","author":{"role":"assistant"},"recipient":"all","metadata":{"source_file_id":"` + refFileID + `"},"content":{"content_type":"multimodal_text","parts":[{"content_type":"image_asset_pointer","asset_pointer":"sediment://` + genFileID + `"}]}}}`,
		`data: [DONE]`,
		``,
	}, "\n")

	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(sseBody)),
	}
	acct := &accounts.Account{ID: "acc-1", Token: "tok-1"}
	excluded := buildExcludedImageRefs([]ImageEditReference{{FileID: refFileID}})

	results, convID, _, err := CollectImageResultsWithExcluded(resp, mockClient, acct, excluded)
	if err != nil {
		t.Fatalf("CollectImageResultsWithExcluded failed: %v", err)
	}
	if convID != "conv-edit-1" {
		t.Fatalf("convID = %q, want conv-edit-1", convID)
	}
	if len(results) != 1 {
		t.Fatalf("expected exactly 1 generated image result, got %d: %+v", len(results), results)
	}
	if results[0].URL != "https://cdn.example.com/generated-edit.png" {
		t.Fatalf("expected generated edit URL, got %q (echoed original reference!)", results[0].URL)
	}
}

func TestGeneratePictureConversationImagesWithReferencesDoesNotEchoSourceWhenN1(t *testing.T) {
	const (
		refFileID = "file-source-input-99"
		genFileID = "file-edited-result-88"
	)

	mockClient := &routeMockHTTPClient{
		handler: func(method httpclient.HttpMethod, reqURL string, _ string) (*http.Response, error) {
			switch {
			case strings.Contains(reqURL, "/f/conversation/prepare"):
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"conduit_token":"cond-123"}`)),
				}, nil
			case strings.HasSuffix(reqURL, "/f/conversation"):
				// SSE only carries user echo and conversation_id, forcing PollImageResultsWithExcluded
				sse := strings.Join([]string{
					`data: {"conversation_id":"conv-poll-1","message":{"id":"u1","author":{"role":"user"},"recipient":"all","content":{"content_type":"multimodal_text","parts":[{"content_type":"image_asset_pointer","asset_pointer":"file-service://` + refFileID + `"}]}}}`,
					`data: [DONE]`,
					``,
				}, "\n")
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(sse)),
				}, nil
			case strings.Contains(reqURL, "/conversation/conv-poll-1"):
				convJSON := `{
					"mapping": {
						"node-user": {
							"message": {
								"id": "u1",
								"author": {"role": "user"},
								"content": {"content_type": "multimodal_text", "parts": [{"asset_pointer": "file-service://` + refFileID + `"}]},
								"metadata": {"attachments": [{"id": "` + refFileID + `"}]}
							}
						},
						"node-tool": {
							"message": {
								"id": "t1",
								"author": {"role": "tool"},
								"content": {"content_type": "multimodal_text", "parts": [{"asset_pointer": "file-service://` + genFileID + `"}]},
								"metadata": {"input_attachment_id": "` + refFileID + `"}
							}
						}
					}
				}`
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(convJSON)),
				}, nil
			case strings.Contains(reqURL, "/files/"+refFileID+"/download"):
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"status":"success","download_url":"https://cdn.example.com/source-original.png"}`)),
				}, nil
			case strings.Contains(reqURL, "/files/"+genFileID+"/download"):
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"status":"success","download_url":"https://cdn.example.com/redrawn-result.png"}`)),
				}, nil
			default:
				return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
			}
		},
	}

	acct := &accounts.Account{ID: "acc-edit", Token: "tok-edit"}
	refs := []ImageEditReference{{FileID: refFileID, Width: 1024, Height: 1024, MimeType: "image/png", Filename: "src.png"}}

	results, _, err := GeneratePictureConversationImagesWithReferences(mockClient, acct, &TurnStile{}, "make hair silver", "gpt-image-1", "", refs)
	if err != nil {
		t.Fatalf("GeneratePictureConversationImagesWithReferences failed: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("expected 1 image result, got %d: %+v", len(results), results)
	}
	if results[0].URL != "https://cdn.example.com/redrawn-result.png" {
		t.Fatalf("got %q, want https://cdn.example.com/redrawn-result.png", results[0].URL)
	}
}
