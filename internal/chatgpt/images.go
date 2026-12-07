package chatgpt

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"ai-web-free/httpclient"
	"ai-web-free/internal/accounts"
	chatgpt_types "ai-web-free/typings/chatgpt"
)

// ImageGenerationResult 表示一次图片生成的结果。
type ImageGenerationResult struct {
	URL     string
	B64JSON string
}

// ImageEditReference 表示已上传到 ChatGPT 文件服务的一张源图。
type ImageEditReference struct {
	FileID   string
	Width    int
	Height   int
	Size     int
	MimeType string
	Filename string
}

type fileInfo struct {
	DownloadURL string `json:"download_url"`
	Status      string `json:"status"`
	URL         string `json:"url"`
}

// GetImageSource 并发获取图片的 Markdown 链接。
func GetImageSource(client httpclient.HttpClient, wg *sync.WaitGroup, url string, prompt string, account *accounts.Account, idx int, imgSource []string) {
	defer wg.Done()
	header := make(httpclient.Headers)
	if account != nil && account.PUID != "" {
		header.Set("Cookie", "_puid="+account.PUID+";")
	}
	header.Set("User-Agent", defaultUserAgent())
	header.Set("Accept", "*/*")
	if account != nil && account.Token != "" {
		header.Set("Authorization", "Bearer "+account.Token)
	}
	setTeamAccountHeader(header, account)
	response, err := client.Request(http.MethodGet, url, header, nil, nil)
	if err != nil {
		return
	}
	defer response.Body.Close()
	var file_info fileInfo
	err = json.NewDecoder(response.Body).Decode(&file_info)
	if err != nil || file_info.Status != "success" {
		return
	}
	imgSource[idx] = "[![image](" + file_info.DownloadURL + " \"" + prompt + "\")](" + file_info.DownloadURL + ")"
}

// GetImageDownloadURL 获取图片的下载 URL。
func GetImageDownloadURL(client httpclient.HttpClient, url string, account *accounts.Account) (string, error) {
	header := make(httpclient.Headers)
	if account != nil && account.PUID != "" {
		header.Set("Cookie", "_puid="+account.PUID+";")
	}
	header.Set("User-Agent", defaultUserAgent())
	header.Set("Accept", "*/*")
	if account != nil && account.Token != "" {
		header.Set("Authorization", "Bearer "+account.Token)
	}
	setTeamAccountHeader(header, account)
	response, err := client.Request(http.MethodGet, url, header, nil, nil)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	var info fileInfo
	if err := json.NewDecoder(response.Body).Decode(&info); err != nil {
		return "", err
	}
	if info.Status != "" && info.Status != "success" {
		return "", fmt.Errorf("image download url is not ready")
	}
	if info.DownloadURL == "" {
		info.DownloadURL = info.URL
	}
	if info.DownloadURL == "" {
		return "", fmt.Errorf("image download url is missing")
	}
	return info.DownloadURL, nil
}

// DownloadImageBytes 从 URL 下载图片的字节数据。
func DownloadImageBytes(client httpclient.HttpClient, url string, account *accounts.Account) ([]byte, error) {
	header := make(httpclient.Headers)
	if account != nil && account.PUID != "" {
		header.Set("Cookie", "_puid="+account.PUID+";")
	}
	header.Set("User-Agent", defaultUserAgent())
	header.Set("Accept", "image/avif,image/webp,image/apng,image/svg+xml,image/*,*/*;q=0.8")
	if account != nil && account.Token != "" {
		header.Set("Authorization", "Bearer "+account.Token)
	}
	setTeamAccountHeader(header, account)
	response, err := client.Request(http.MethodGet, url, header, nil, nil)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		return nil, NewUpstreamError("image download failed", response.StatusCode, string(body))
	}
	return body, nil
}

func addImageResult(results *[]ImageGenerationResult, seen map[string]bool, result ImageGenerationResult) {
	key := result.URL
	if key == "" {
		key = result.B64JSON
	}
	if key == "" || seen[key] {
		return
	}
	seen[key] = true
	*results = append(*results, result)
}

func stripDataImagePrefix(value string) (string, bool) {
	if !strings.HasPrefix(value, "data:image/") {
		return value, false
	}
	parts := strings.SplitN(value, ",", 2)
	if len(parts) != 2 {
		return value, false
	}
	return parts[1], true
}

func fileDownloadBaseURL() string {
	apiURL := BaseURL + "/files/"
	if FILES_REVERSE_PROXY != "" {
		apiURL = FILES_REVERSE_PROXY
	}
	return strings.TrimRight(apiURL, "/") + "/"
}

func normalizeImageAssetRefID(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if idx := strings.Index(trimmed, "//"); idx >= 0 {
		rest := trimmed[idx+2:]
		if slash := strings.IndexAny(rest, "/?#"); slash >= 0 {
			rest = rest[:slash]
		}
		return strings.TrimSpace(rest)
	}
	return trimmed
}

func buildExcludedImageRefs(references []ImageEditReference) map[string]bool {
	excluded := make(map[string]bool)
	for _, ref := range references {
		if fid := normalizeImageAssetRefID(ref.FileID); fid != "" {
			excluded[fid] = true
		}
	}
	return excluded
}

func cloneExcludedSet(src map[string]bool) map[string]bool {
	out := make(map[string]bool, len(src))
	for k, v := range src {
		if v {
			out[k] = true
		}
	}
	return out
}

func isExcludedFileOrPointer(raw string, excluded map[string]bool) bool {
	if len(excluded) == 0 {
		return false
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	if excluded[trimmed] {
		return true
	}
	if id := normalizeImageAssetRefID(trimmed); id != "" && excluded[id] {
		return true
	}
	return false
}

func isExcludedDownloadURL(rawURL string, excluded map[string]bool) bool {
	if len(excluded) == 0 {
		return false
	}
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return false
	}
	if excluded[trimmed] {
		return true
	}
	for id := range excluded {
		if id == "" {
			continue
		}
		if strings.Contains(trimmed, "/files/"+id) ||
			strings.Contains(trimmed, "/"+id+"/download") ||
			strings.Contains(trimmed, "id="+id) {
			return true
		}
	}
	return false
}

func recordExcludedImageRefs(value interface{}, excluded map[string]bool) {
	if excluded == nil {
		return
	}
	switch item := value.(type) {
	case map[string]interface{}:
		for _, key := range []string{"asset_pointer", "assetPointer"} {
			if ap, ok := item[key].(string); ok {
				if id := normalizeImageAssetRefID(ap); id != "" {
					excluded[id] = true
				}
			}
		}
		for _, key := range []string{"file_id", "fileId", "id"} {
			if fid, ok := item[key].(string); ok && (strings.HasPrefix(fid, "file-") || strings.HasPrefix(fid, "file_")) {
				excluded[fid] = true
			}
		}
		for _, key := range []string{"download_url", "downloadUrl", "url"} {
			if rawURL, ok := item[key].(string); ok && strings.HasPrefix(rawURL, "http") {
				excluded[rawURL] = true
			}
		}
		for _, nested := range item {
			recordExcludedImageRefs(nested, excluded)
		}
	case []interface{}:
		for _, nested := range item {
			recordExcludedImageRefs(nested, excluded)
		}
	}
}

func extractMapAuthorRole(item map[string]interface{}) string {
	author, ok := item["author"].(map[string]interface{})
	if !ok || author == nil {
		return ""
	}
	role, _ := author["role"].(string)
	return strings.ToLower(strings.TrimSpace(role))
}

func preScanExcludedUserRefs(value interface{}, excluded map[string]bool) {
	if excluded == nil {
		return
	}
	switch item := value.(type) {
	case map[string]interface{}:
		role := extractMapAuthorRole(item)
		if role == "user" || role == "system" {
			recordExcludedImageRefs(item, excluded)
			return
		}
		if p, ok := item["p"].(string); ok && strings.HasPrefix(p, "/input_message") {
			recordExcludedImageRefs(item["v"], excluded)
			return
		}
		if inp, ok := item["input_message"]; ok {
			recordExcludedImageRefs(inp, excluded)
		}
		for k, nested := range item {
			if k == "input_message" {
				continue
			}
			preScanExcludedUserRefs(nested, excluded)
		}
	case []interface{}:
		for _, nested := range item {
			preScanExcludedUserRefs(nested, excluded)
		}
	}
}

func appendAssetPointerResult(client httpclient.HttpClient, account *accounts.Account, results *[]ImageGenerationResult, seen map[string]bool, excluded map[string]bool, assetPointer string) {
	if assetPointer == "" || isExcludedFileOrPointer(assetPointer, excluded) {
		return
	}
	assetParts := strings.Split(assetPointer, "//")
	if len(assetParts) != 2 || assetParts[1] == "" {
		return
	}
	if isExcludedFileOrPointer(assetParts[1], excluded) {
		return
	}
	downloadURL, err := GetImageDownloadURL(client, fileDownloadBaseURL()+assetParts[1]+"/download", account)
	if err != nil || isExcludedDownloadURL(downloadURL, excluded) {
		return
	}
	addImageResult(results, seen, ImageGenerationResult{URL: downloadURL})
}

func appendFileIDResult(client httpclient.HttpClient, account *accounts.Account, results *[]ImageGenerationResult, seen map[string]bool, excluded map[string]bool, fileID string) {
	if fileID == "" || isExcludedFileOrPointer(fileID, excluded) {
		return
	}
	downloadURL, err := GetImageDownloadURL(client, fileDownloadBaseURL()+fileID+"/download", account)
	if err != nil || isExcludedDownloadURL(downloadURL, excluded) {
		return
	}
	addImageResult(results, seen, ImageGenerationResult{URL: downloadURL})
}

func collectImageResultsFromValue(client httpclient.HttpClient, account *accounts.Account, value interface{}, results *[]ImageGenerationResult, seen map[string]bool) {
	collectImageResultsFromValueFiltered(client, account, value, results, seen, make(map[string]bool))
}

func collectImageResultsFromValueFiltered(client httpclient.HttpClient, account *accounts.Account, value interface{}, results *[]ImageGenerationResult, seen map[string]bool, excluded map[string]bool) {
	switch item := value.(type) {
	case map[string]interface{}:
		role := extractMapAuthorRole(item)
		if role == "user" || role == "system" {
			recordExcludedImageRefs(item, excluded)
			return
		}
		if p, ok := item["p"].(string); ok && strings.HasPrefix(p, "/input_message") {
			recordExcludedImageRefs(item["v"], excluded)
			return
		}
		if result, ok := item["result"].(string); ok && result != "" {
			if b64, isDataImage := stripDataImagePrefix(result); isDataImage {
				addImageResult(results, seen, ImageGenerationResult{B64JSON: b64})
			}
		}
		for _, key := range []string{"asset_pointer", "assetPointer"} {
			if assetPointer, ok := item[key].(string); ok {
				appendAssetPointerResult(client, account, results, seen, excluded, assetPointer)
			}
		}
		for _, key := range []string{"file_id", "fileId", "id"} {
			if fileID, ok := item[key].(string); ok && (strings.HasPrefix(fileID, "file-") || strings.HasPrefix(fileID, "file_")) {
				appendFileIDResult(client, account, results, seen, excluded, fileID)
			}
		}
		for _, key := range []string{"download_url", "downloadUrl", "url"} {
			if rawURL, ok := item[key].(string); ok && strings.HasPrefix(rawURL, "http") && !isExcludedDownloadURL(rawURL, excluded) {
				addImageResult(results, seen, ImageGenerationResult{URL: rawURL})
			}
		}
		for key, nested := range item {
			if key == "input_message" {
				recordExcludedImageRefs(nested, excluded)
				continue
			}
			collectImageResultsFromValueFiltered(client, account, nested, results, seen, excluded)
		}
	case []interface{}:
		for _, nested := range item {
			collectImageResultsFromValueFiltered(client, account, nested, results, seen, excluded)
		}
	case string:
		if b64, isDataImage := stripDataImagePrefix(item); isDataImage {
			addImageResult(results, seen, ImageGenerationResult{B64JSON: b64})
		}
	}
}

func detectSSEFrameAuthorRole(raw map[string]interface{}) string {
	if raw == nil {
		return ""
	}
	if msg, ok := raw["message"].(map[string]interface{}); ok {
		if r := extractMapAuthorRole(msg); r != "" {
			return r
		}
	}
	if v, ok := raw["v"].(map[string]interface{}); ok {
		if msg, ok := v["message"].(map[string]interface{}); ok {
			if r := extractMapAuthorRole(msg); r != "" {
				return r
			}
		}
	}
	return ""
}

// CollectImageResults 从 SSE 响应中收集图片生成结果。
func CollectImageResults(response *http.Response, client httpclient.HttpClient, account *accounts.Account) ([]ImageGenerationResult, string, string, error) {
	return CollectImageResultsWithExcluded(response, client, account, nil)
}

// CollectImageResultsWithExcluded 从 SSE 响应中收集图片生成结果，显式排除输入参考图与用户附件。
func CollectImageResultsWithExcluded(response *http.Response, client httpclient.HttpClient, account *accounts.Account, excludedRefs map[string]bool) ([]ImageGenerationResult, string, string, error) {
	reader := bufio.NewReader(response.Body)
	var convID string
	var results []ImageGenerationResult
	seen := make(map[string]bool)
	excluded := cloneExcludedSet(excludedRefs)
	var textParts []string
	currentAuthorRole := ""

	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			if err == io.EOF {
				break
			}
			return results, convID, strings.Join(textParts, ""), err
		}
		if len(line) < 6 {
			continue
		}
		line = line[6:]
		if strings.HasPrefix(line, "[DONE]") {
			break
		}
		var raw map[string]interface{}
		if err := json.Unmarshal([]byte(line), &raw); err == nil {
			preScanExcludedUserRefs(raw, excluded)
			if frameRole := detectSSEFrameAuthorRole(raw); frameRole != "" {
				currentAuthorRole = frameRole
			}
			isUserPatch := currentAuthorRole == "user" || currentAuthorRole == "system"
			if isUserPatch {
				// 仅当此帧本身不包含 assistant/tool 消息时跳过，防止把 user 增量补丁里的附件当成结果
				if detectSSEFrameAuthorRole(raw) == "" {
					recordExcludedImageRefs(raw, excluded)
					continue
				}
			}
			collectImageResultsFromValueFiltered(client, account, raw, &results, seen, excluded)
		}
		var originalResponse chatgpt_types.ChatGPTResponse
		if err := json.Unmarshal([]byte(line), &originalResponse); err != nil {
			continue
		}
		if originalResponse.Error != nil {
			errMsg := fmt.Sprintf("%v", originalResponse.Error)
			if LooksLikeImageLimit(http.StatusTooManyRequests, errMsg) {
				return results, convID, strings.Join(textParts, ""), NewUpstreamError("image generation error", http.StatusTooManyRequests, errMsg)
			}
			return results, convID, strings.Join(textParts, ""), fmt.Errorf("image generation error: %s", errMsg)
		}
		if originalResponse.ConversationID != "" && originalResponse.ConversationID != convID {
			if convID == "" {
				convID = originalResponse.ConversationID
			} else {
				continue
			}
		}
		msgRole := strings.ToLower(strings.TrimSpace(originalResponse.Message.Author.Role))
		if msgRole == "user" || msgRole == "system" {
			continue
		}
		if originalResponse.Message.Recipient != "all" {
			continue
		}
		if originalResponse.Message.Content.ContentType == "text" && len(originalResponse.Message.Content.Parts) > 0 {
			if text, ok := originalResponse.Message.Content.Parts[0].(string); ok && text != "" {
				textParts = append(textParts, text)
			}
			continue
		}
		if originalResponse.Message.Content.ContentType != "multimodal_text" {
			continue
		}
		for _, part := range originalResponse.Message.Content.Parts {
			jsonItem, _ := json.Marshal(part)
			var dalleContent chatgpt_types.DalleContent
			if err := json.Unmarshal(jsonItem, &dalleContent); err != nil || dalleContent.AssetPointer == "" {
				continue
			}
			appendAssetPointerResult(client, account, &results, seen, excluded, dalleContent.AssetPointer)
		}
	}
	return results, convID, strings.Join(textParts, ""), nil
}

func getConversation(client httpclient.HttpClient, account *accounts.Account, conversationID string) (map[string]interface{}, error) {
	if conversationID == "" {
		return nil, fmt.Errorf("missing conversation id")
	}
	reqURL := BaseURL + "/conversation/" + conversationID
	response, err := client.Request(http.MethodGet, reqURL, conversationFetchHeaders(account), nil, nil)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		return nil, NewUpstreamError("get conversation failed", response.StatusCode, string(body))
	}
	var result map[string]interface{}
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, err
	}
	return result, nil
}

func collectImageResultsFromConversation(client httpclient.HttpClient, account *accounts.Account, conversation map[string]interface{}) []ImageGenerationResult {
	return collectImageResultsFromConversationWithExcluded(client, account, conversation, nil)
}

func collectImageResultsFromConversationWithExcluded(client httpclient.HttpClient, account *accounts.Account, conversation map[string]interface{}, excludedRefs map[string]bool) []ImageGenerationResult {
	var results []ImageGenerationResult
	seen := make(map[string]bool)
	excluded := cloneExcludedSet(excludedRefs)
	preScanExcludedUserRefs(conversation, excluded)
	collectImageResultsFromValueFiltered(client, account, conversation, &results, seen, excluded)
	return results
}

func findImageGenerationError(value interface{}) string {
	switch item := value.(type) {
	case map[string]interface{}:
		if itemType, ok := item["type"].(string); ok {
			switch itemType {
			case "content_policy_violation", "content_policy_error":
				if message, ok := item["message"].(string); ok && message != "" {
					return message
				}
				return "Image generation was rejected by the upstream content policy."
			}
		}
		if code, ok := item["code"].(string); ok && strings.Contains(strings.ToLower(code), "content_policy") {
			if message, ok := item["message"].(string); ok && message != "" {
				return message
			}
			return "Image generation was rejected by the upstream content policy."
		}
		for _, nested := range item {
			if message := findImageGenerationError(nested); message != "" {
				return message
			}
		}
	case []interface{}:
		for _, nested := range item {
			if message := findImageGenerationError(nested); message != "" {
				return message
			}
		}
	}
	return ""
}

// PollImageResults 轮询对话直到图片生成完成。
func PollImageResults(client httpclient.HttpClient, account *accounts.Account, conversationID string, initial []ImageGenerationResult) ([]ImageGenerationResult, error) {
	return PollImageResultsWithExcluded(client, account, conversationID, initial, nil)
}

// PollImageResultsWithExcluded 轮询对话直到图片生成完成，并排除输入参考图引用。
func PollImageResultsWithExcluded(client httpclient.HttpClient, account *accounts.Account, conversationID string, initial []ImageGenerationResult, excludedRefs map[string]bool) ([]ImageGenerationResult, error) {
	if len(initial) > 0 || conversationID == "" {
		return initial, nil
	}
	var lastErr error
	for i := 0; i < 45; i++ {
		if i > 0 {
			time.Sleep(2 * time.Second)
		}
		conversation, err := getConversation(client, account, conversationID)
		if err != nil {
			lastErr = err
			continue
		}
		if message := findImageGenerationError(conversation); message != "" {
			if LooksLikeImageLimit(http.StatusTooManyRequests, message) {
				return nil, NewUpstreamError("image generation limit", http.StatusTooManyRequests, message)
			}
			return nil, errors.New(message)
		}
		results := collectImageResultsFromConversationWithExcluded(client, account, conversation, excludedRefs)
		if len(results) > 0 {
			return results, nil
		}
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, nil
}

func imageModelSlug(model string) string {
	lower := strings.ToLower(strings.TrimSpace(model))
	if lower == "" || strings.HasPrefix(lower, "dall-e") || strings.HasPrefix(lower, "image-") {
		lower = "gpt-image-2.5"
	}
	if lower == "gpt-image-2" || strings.HasPrefix(lower, "gpt-image") {
		return "auto"
	}
	return model
}

func imageThinkingEffort(model string) string {
	lower := strings.ToLower(strings.TrimSpace(model))
	if strings.Contains(lower, "sunburst") {
		return "extended"
	}
	return "standard"
}

// DecorateImagePrompt 根据模型档位 (gpt-image-2.5-sunburst / flare / 2.6)、尺寸与画质增强生成约束
func DecorateImagePrompt(prompt, model, size, quality string) string {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return prompt
	}
	var directives []string
	lowerModel := strings.ToLower(strings.TrimSpace(model))
	lowerQuality := strings.ToLower(strings.TrimSpace(quality))

	switch strings.TrimSpace(size) {
	case "1792x1024", "1536x1024":
		directives = append(directives, "aspect ratio: wide landscape (16:9 / 1792x1024)")
	case "1024x1792", "1024x1536":
		directives = append(directives, "aspect ratio: vertical portrait (9:16 / 1024x1792)")
	}

	if strings.Contains(lowerModel, "sunburst") || lowerQuality == "hd" || lowerQuality == "high" {
		directives = append(directives, "tier: sunburst high-detail precision composition, studio lighting, rich texture fidelity")
	} else if strings.Contains(lowerModel, "flare") {
		directives = append(directives, "tier: flare fast clean generation")
	}

	if len(directives) == 0 {
		return prompt
	}
	return prompt + "\n\n[Image Spec: " + strings.Join(directives, "; ") + "]"
}

func imageSystemHints() []string {
	return []string{"picture_v2"}
}

func prepareImageConversation(client httpclient.HttpClient, account *accounts.Account, turnStile *TurnStile, prompt, model string, state *ChatClientState) (string, error) {
	parentMessageID := "client-created-root"
	if state != nil && state.ParentMessageID != "" {
		parentMessageID = state.ParentMessageID
	}
	payload := map[string]interface{}{
		"action":                  "next",
		"fork_from_shared_post":   false,
		"parent_message_id":       parentMessageID,
		"model":                   imageModelSlug(model),
		"client_prepare_state":    "success",
		"client_prepare_dispatch": "debounced",
		"client_prepare_source":   "composer_editor_state",
		"timezone_offset_min":     420,
		"timezone":                "America/Los_Angeles",
		"conversation_mode":       map[string]string{"kind": "primary_assistant"},
		"system_hints":            imageSystemHints(),
		"partial_query": map[string]interface{}{
			"id":      uuid.NewString(),
			"author":  map[string]string{"role": "user"},
			"content": map[string]interface{}{"content_type": "text", "parts": []string{prompt}},
		},
		"supports_buffering":     true,
		"supported_encodings":    []string{"v1"},
		"client_contextual_info": state.ClientContextualInfo(),
		"local_function_names":   []string{"local.continue_in_work"},
	}
	bodyJSON, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	response, err := client.Request(http.MethodPost, BaseURL+"/f/conversation/prepare", imageConversationHeadersWithState(account, turnStile, "", "*/*", state), nil, bytes.NewReader(bodyJSON))
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return "", err
	}
	if response.StatusCode != http.StatusOK {
		return "", NewUpstreamError("prepare image conversation failed", response.StatusCode, string(body))
	}
	var result struct {
		ConduitToken string `json:"conduit_token"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return "", err
	}
	if result.ConduitToken == "" {
		return "", fmt.Errorf("missing conduit_token: %s", string(body))
	}
	return result.ConduitToken, nil
}

// GeneratePictureConversationImages 通过图片对话 API 生成图片。
func GeneratePictureConversationImages(client httpclient.HttpClient, account *accounts.Account, turnStile *TurnStile, prompt, model, proxy string) ([]ImageGenerationResult, string, error) {
	if proxy != "" {
		client.SetProxy(proxy)
	}
	state := NewChatClientState()
	conduitToken, err := prepareImageConversation(client, account, turnStile, prompt, model, state)
	if err != nil {
		return nil, "", err
	}
	payload := map[string]interface{}{
		"action": "next",
		"messages": []map[string]interface{}{
			{
				"id":          uuid.NewString(),
				"author":      map[string]string{"role": "user"},
				"create_time": time.Now().Unix(),
				"content":     map[string]interface{}{"content_type": "text", "parts": []string{prompt}},
				"metadata": map[string]interface{}{
					"developer_mode_connector_ids": []interface{}{},
					"selected_github_repos":        []interface{}{},
					"selected_all_github_repos":    false,
					"system_hints":                 imageSystemHints(),
					"serialization_metadata":       map[string]interface{}{"custom_symbol_offsets": []interface{}{}},
				},
			},
		},
		"parent_message_id":                    state.ParentMessageID,
		"model":                                imageModelSlug(model),
		"client_prepare_state":                 "sent",
		"timezone_offset_min":                  420,
		"timezone":                             "America/Los_Angeles",
		"conversation_mode":                    map[string]string{"kind": "primary_assistant"},
		"enable_message_followups":             true,
		"system_hints":                         imageSystemHints(),
		"supports_buffering":                   true,
		"supported_encodings":                  []string{"v1"},
		"client_contextual_info":               state.ClientContextualInfo(),
		"paragen_cot_summary_display_override": "allow",
		"force_parallel_switch":                "auto",
		"thinking_effort":                      imageThinkingEffort(model),
	}
	bodyJSON, err := json.Marshal(payload)
	if err != nil {
		return nil, "", err
	}

	response, err := client.Request(http.MethodPost, BaseURL+"/f/conversation", imageConversationHeadersWithState(account, turnStile, conduitToken, "text/event-stream", state), nil, bytes.NewReader(bodyJSON))
	if err != nil {
		return nil, "", err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(response.Body)
		return nil, "", NewUpstreamError("image conversation failed", response.StatusCode, string(body))
	}
	results, conversationID, upstreamText, err := CollectImageResults(response, client, account)
	if err != nil {
		return results, upstreamText, err
	}
	results, err = PollImageResults(client, account, conversationID, results)
	if err != nil {
		return results, upstreamText, err
	}
	return results, upstreamText, nil
}

// GeneratePictureConversationImagesWithReferences 携带源图引用生成图片（用于 edits/variations）。
func GeneratePictureConversationImagesWithReferences(client httpclient.HttpClient, account *accounts.Account, turnStile *TurnStile, prompt, model, proxy string, references []ImageEditReference) ([]ImageGenerationResult, string, error) {
	if proxy != "" {
		client.SetProxy(proxy)
	}
	state := NewChatClientState()
	conduitToken, err := prepareImageConversation(client, account, turnStile, prompt, model, state)
	if err != nil {
		return nil, "", err
	}

	// 组装 message.parts:每个 reference -> image_asset_pointer,然后追加 prompt 文本
	parts := make([]interface{}, 0, len(references)+1)
	attachments := make([]map[string]interface{}, 0, len(references))
	for _, ref := range references {
		if ref.FileID == "" {
			continue
		}
		part := map[string]interface{}{
			"content_type":  "image_asset_pointer",
			"asset_pointer": "file-service://" + ref.FileID,
		}
		if ref.Width > 0 {
			part["width"] = ref.Width
		}
		if ref.Height > 0 {
			part["height"] = ref.Height
		}
		if ref.Size > 0 {
			part["size_bytes"] = ref.Size
		}
		parts = append(parts, part)

		attachment := map[string]interface{}{
			"id":       ref.FileID,
			"size":     ref.Size,
			"name":     ref.Filename,
			"mime":     ref.MimeType,
			"mimeType": ref.MimeType,
			"source":   "library",
		}
		if ref.Width > 0 {
			attachment["width"] = ref.Width
		}
		if ref.Height > 0 {
			attachment["height"] = ref.Height
		}
		attachments = append(attachments, attachment)
	}
	if prompt != "" {
		parts = append(parts, prompt)
	}

	var content map[string]interface{}
	if len(parts) == 0 {
		content = map[string]interface{}{"content_type": "text", "parts": []string{prompt}}
	} else {
		content = map[string]interface{}{"content_type": "multimodal_text", "parts": parts}
	}

	metadata := map[string]interface{}{
		"developer_mode_connector_ids": []interface{}{},
		"selected_github_repos":        []interface{}{},
		"selected_all_github_repos":    false,
		"system_hints":                 imageSystemHints(),
		"serialization_metadata":       map[string]interface{}{"custom_symbol_offsets": []interface{}{}},
	}
	if len(attachments) > 0 {
		metadata["attachments"] = attachments
	}

	payload := map[string]interface{}{
		"action": "next",
		"messages": []map[string]interface{}{
			{
				"id":          uuid.NewString(),
				"author":      map[string]string{"role": "user"},
				"create_time": time.Now().Unix(),
				"content":     content,
				"metadata":    metadata,
			},
		},
		"parent_message_id":                    state.ParentMessageID,
		"model":                                imageModelSlug(model),
		"client_prepare_state":                 "sent",
		"timezone_offset_min":                  420,
		"timezone":                             "America/Los_Angeles",
		"conversation_mode":                    map[string]string{"kind": "primary_assistant"},
		"enable_message_followups":             true,
		"system_hints":                         imageSystemHints(),
		"supports_buffering":                   true,
		"supported_encodings":                  []string{"v1"},
		"client_contextual_info":               state.ClientContextualInfo(),
		"paragen_cot_summary_display_override": "allow",
		"force_parallel_switch":                "auto",
		"thinking_effort":                      imageThinkingEffort(model),
	}
	bodyJSON, err := json.Marshal(payload)
	if err != nil {
		return nil, "", err
	}

	response, err := client.Request(http.MethodPost, BaseURL+"/f/conversation", imageConversationHeadersWithState(account, turnStile, conduitToken, "text/event-stream", state), nil, bytes.NewReader(bodyJSON))
	if err != nil {
		return nil, "", err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(response.Body)
		return nil, "", NewUpstreamError("image conversation failed", response.StatusCode, string(body))
	}
	excludedRefs := buildExcludedImageRefs(references)
	results, conversationID, upstreamText, err := CollectImageResultsWithExcluded(response, client, account, excludedRefs)
	if err != nil {
		return results, upstreamText, err
	}
	results, err = PollImageResultsWithExcluded(client, account, conversationID, results, excludedRefs)
	if err != nil {
		return results, upstreamText, err
	}
	return results, upstreamText, nil
}
