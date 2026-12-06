package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"ai-web-free/httpclient"

	"github.com/google/uuid"
)

type flowAuthSession struct {
	AccessToken string
	Expires     string
	UserEmail   string
	UserName    string
}

type GeminiVideoResult struct {
	AccountID    string
	AccountEmail string
	Proxy        string
	Model        string
	VideoURL     string
	VideoBytes   []byte
	DurationSec  float64
}

func (p *GeminiProvider) fetchFlowSession(ctx context.Context, acct *geminiAccount) (flowAuthSession, error) {
	reqURL := strings.TrimRight(p.flowBaseURL, "/") + "/api/auth/session"
	ua := geminiUserAgentForProfile(acct.TLSProfile)
	resp, _, err := p.doRequestWithStickyProxy(ctx, acct, func() (httpclient.HttpMethod, string, httpclient.Headers, []*http.Cookie, []byte, error) {
		headers := httpclient.Headers{
			"User-Agent": ua,
			"Accept":     "application/json",
			"Referer":    strings.TrimRight(p.flowBaseURL, "/") + "/tools/flow",
			"Cookie":     acct.Cookie,
		}
		return http.MethodGet, reqURL, headers, nil, nil, nil
	})
	if err != nil {
		return flowAuthSession{}, err
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode >= 400 {
		return flowAuthSession{}, fmt.Errorf("Flow session HTTP %d", resp.StatusCode)
	}

	var parsed struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
		Expires     string `json:"expires"`
		User        struct {
			Email string `json:"email"`
			Name  string `json:"name"`
		} `json:"user"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return flowAuthSession{}, fmt.Errorf("解析 Flow 会话失败: %w", err)
	}
	if parsed.Error != "" {
		return flowAuthSession{}, fmt.Errorf("Flow 会话异常: %s", parsed.Error)
	}
	if strings.TrimSpace(parsed.AccessToken) == "" {
		return flowAuthSession{}, errors.New("Flow 会话未返回 access_token（可能需要重新登录或该账号暂无 Flow 权限）")
	}
	return flowAuthSession{
		AccessToken: strings.TrimSpace(parsed.AccessToken),
		Expires:     strings.TrimSpace(parsed.Expires),
		UserEmail:   strings.TrimSpace(parsed.User.Email),
		UserName:    strings.TrimSpace(parsed.User.Name),
	}, nil
}

func (p *GeminiProvider) resolveFlowRecaptchaToken(ctx context.Context, acct *geminiAccount, action string) (string, error) {
	p.mu.RLock()
	fn := p.flowRecaptchaFn
	flowURL := strings.TrimRight(p.flowBaseURL, "/") + "/tools/flow"
	p.mu.RUnlock()

	if fn != nil {
		return fn(ctx, acct, flowURL, "", action)
	}
	unlock := p.acquireBrowserLock(acct.ID)
	defer unlock()
	return acquireFlowRecaptchaViaCDP(ctx, acct, flowURL, "", action)
}

func resolveFlowAspectRatio(opts VideoSubmitOptions) string {
	switch NormalizeVideoAspectRatio(opts.AspectRatio) {
	case "9:16":
		return "VIDEO_ASPECT_RATIO_PORTRAIT"
	case "1:1":
		return "VIDEO_ASPECT_RATIO_SQUARE"
	default:
		return "VIDEO_ASPECT_RATIO_LANDSCAPE"
	}
}

func resolveFlowVideoModelKey(model string, hasImage bool) string {
	m := strings.ToLower(strings.TrimSpace(model))
	if hasImage {
		switch {
		case strings.Contains(m, "veo-2"):
			return "veo_2_1_fast_d_15_i2v"
		case strings.Contains(m, "fast"):
			return "veo_3_i2v_s_fast"
		default:
			return "veo_3_i2v_s"
		}
	}
	switch {
	case strings.Contains(m, "veo-2"):
		return "veo_2_1_fast_d_15_t2v"
	case strings.Contains(m, "fast"):
		return "veo_3_t2v_fast"
	default:
		return "veo_3_t2v"
	}
}

func (p *GeminiProvider) uploadFlowImage(ctx context.Context, acct *geminiAccount, accessToken, imageURL, aspectRatio string) (string, error) {
	b64Data, mimeType, err := p.resolveImageInputToBase64(ctx, acct, imageURL)
	if err != nil {
		return "", err
	}
	if mimeType == "" {
		mimeType = "image/png"
	}
	payload := map[string]interface{}{
		"imageInput": map[string]interface{}{
			"rawImageBytes": b64Data,
			"mimeType":      mimeType,
			"isUserUploaded": true,
			"aspectRatio":   strings.ReplaceAll(aspectRatio, "VIDEO_ASPECT_RATIO_", "IMAGE_ASPECT_RATIO_"),
		},
		"clientContext": map[string]interface{}{
			"sessionId": ";" + fmt.Sprintf("%d", time.Now().UnixMilli()),
			"tool":      "PINHOLE",
		},
	}
	bodyBytes, _ := json.Marshal(payload)
	reqURL := strings.TrimRight(p.flowAPIBaseURL, "/") + "/v1:uploadUserImage"
	ua := geminiUserAgentForProfile(acct.TLSProfile)

	resp, _, err := p.doRequestWithStickyProxy(ctx, acct, func() (httpclient.HttpMethod, string, httpclient.Headers, []*http.Cookie, []byte, error) {
		headers := httpclient.Headers{
			"User-Agent":    ua,
			"Authorization": "Bearer " + accessToken,
			"Content-Type":  "application/json",
			"Origin":        "https://labs.google",
		}
		return http.MethodPost, reqURL, headers, nil, bodyBytes, nil
	})
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("Flow 参考图上传失败 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}

	var parsed struct {
		MediaGenerationID struct {
			MediaGenerationID string `json:"mediaGenerationId"`
		} `json:"mediaGenerationId"`
	}
	if json.Unmarshal(raw, &parsed) == nil && parsed.MediaGenerationID.MediaGenerationID != "" {
		return parsed.MediaGenerationID.MediaGenerationID, nil
	}
	return "", errors.New("Flow 上传参考图未返回 mediaGenerationId")
}

func (p *GeminiProvider) resolveImageInputToBase64(ctx context.Context, acct *geminiAccount, imageURL string) (string, string, error) {
	trimmed := strings.TrimSpace(imageURL)
	if strings.HasPrefix(trimmed, "data:") {
		idx := strings.Index(trimmed, ",")
		if idx <= 5 {
			return "", "", errors.New("invalid image data URI")
		}
		mimeType := strings.SplitN(trimmed[5:idx], ";", 2)[0]
		return trimmed[idx+1:], mimeType, nil
	}
	if strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://") {
		raw, mimeType, err := p.downloadAccountMediaBytes(ctx, acct, trimmed)
		if err != nil {
			return "", "", err
		}
		return base64.StdEncoding.EncodeToString(raw), mimeType, nil
	}
	return "", "", fmt.Errorf("unsupported image_url for Veo I2V: %s", trimmed)
}

func (p *GeminiProvider) generateWhiskImages(ctx context.Context, acct *geminiAccount, prompt, model, size string, count int) ([]GeminiGeneratedImage, error) {
	sess, err := p.fetchFlowSession(ctx, acct)
	if err != nil {
		return nil, err
	}
	recaptchaTok, rcErr := p.resolveFlowRecaptchaToken(ctx, acct, "IMAGE_GENERATION")
	if rcErr != nil {
		return nil, rcErr
	}

	aspect := "IMAGE_ASPECT_RATIO_SQUARE"
	switch strings.TrimSpace(size) {
	case "1792x1024", "16:9":
		aspect = "IMAGE_ASPECT_RATIO_LANDSCAPE"
	case "1024x1792", "9:16":
		aspect = "IMAGE_ASPECT_RATIO_PORTRAIT"
	}

	payload := map[string]interface{}{
		"clientContext": map[string]interface{}{
			"sessionId": ";" + fmt.Sprintf("%d", time.Now().UnixMilli()),
			"tool":      "BACKBONE",
			"recaptchaContext": map[string]interface{}{
				"token": recaptchaTok,
			},
		},
		"imageModelSettings": map[string]interface{}{
			"imageModel":  "IMAGEN_3_5",
			"aspectRatio": aspect,
		},
		"prompt": prompt,
		"count":  count,
	}
	bodyBytes, _ := json.Marshal(payload)
	reqURL := strings.TrimRight(p.flowAPIBaseURL, "/") + "/v1:runImageFx"
	ua := geminiUserAgentForProfile(acct.TLSProfile)

	resp, _, err := p.doRequestWithStickyProxy(ctx, acct, func() (httpclient.HttpMethod, string, httpclient.Headers, []*http.Cookie, []byte, error) {
		headers := httpclient.Headers{
			"User-Agent":    ua,
			"Authorization": "Bearer " + sess.AccessToken,
			"Content-Type":  "application/json",
			"Origin":        "https://labs.google",
		}
		return http.MethodPost, reqURL, headers, nil, bodyBytes, nil
	})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("Whisk/ImageFX HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}

	var parsed struct {
		ImagePanels []struct {
			GeneratedImages []struct {
				EncodedImage string `json:"encodedImage"`
				URL          string `json:"url"`
			} `json:"generatedImages"`
		} `json:"imagePanels"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}

	var out []GeminiGeneratedImage
	for _, panel := range parsed.ImagePanels {
		for _, img := range panel.GeneratedImages {
			if len(out) >= count {
				break
			}
			if img.EncodedImage != "" {
				out = append(out, GeminiGeneratedImage{
					B64JSON:       img.EncodedImage,
					MimeType:      "image/jpeg",
					RevisedPrompt: prompt,
				})
			} else if img.URL != "" {
				out = append(out, GeminiGeneratedImage{
					URL:           img.URL,
					MimeType:      "image/jpeg",
					RevisedPrompt: prompt,
				})
			}
		}
	}
	if len(out) == 0 {
		return nil, errors.New("Whisk/ImageFX 未返回生成图像")
	}
	return out, nil
}

// GenerateVideoWithOptions 通过 Google Flow (Veo 2/3) 或 AI Pro/Ultra Gemini Web 生成真实视频并回传 MP4 字节流。
func (p *GeminiProvider) GenerateVideoWithOptions(
	ctx context.Context,
	taskID, model, prompt, imageURL string,
	duration int,
	opts VideoSubmitOptions,
	progressCb func(progress int, note string),
) (GeminiVideoResult, error) {
	flowOnly := strings.HasSuffix(strings.ToLower(strings.TrimSpace(model)), "-flow")
	excluded := make(map[string]bool)
	var lastErr error

	for attempt := 1; attempt <= 3; attempt++ {
		acct, err := p.leaseAccount(excluded, false, true)
		if err != nil {
			if lastErr == nil {
				lastErr = err
			}
			break
		}
		excluded[acct.ID] = true

		if progressCb != nil {
			progressCb(20, fmt.Sprintf("正在使用账号 %s 初始化 Flow/Veo 会话", acct.Email))
		}

		res, flowErr := p.executeFlowVideoOnAccount(ctx, acct, model, prompt, imageURL, opts, progressCb)
		if flowErr == nil {
			p.reportAccountOutcome(acct.ID, true, http.StatusOK, false, "")
			return res, nil
		}

		// 若非显式 -flow 模型且账号为 Pro/Ultra，尝试 Gemini Web Veo 兜底
		if !flowOnly && (acct.Tier == "pro" || acct.Tier == "ultra") {
			webRes, webErr := p.executeGeminiWebVideoOnAccount(ctx, acct, model, prompt, imageURL, opts, progressCb)
			if webErr == nil {
				p.reportAccountOutcome(acct.ID, true, http.StatusOK, false, "")
				return webRes, nil
			}
			flowErr = fmt.Errorf("Flow 失败 (%v); Gemini Web Veo 失败 (%v)", flowErr, webErr)
		}

		status := http.StatusBadGateway
		lowerErr := strings.ToLower(flowErr.Error())
		if strings.Contains(lowerErr, "401") || strings.Contains(lowerErr, "403") || strings.Contains(lowerErr, "access_token") {
			status = http.StatusUnauthorized
		} else if strings.Contains(lowerErr, "429") || strings.Contains(lowerErr, "quota") || strings.Contains(lowerErr, "credits") {
			status = http.StatusTooManyRequests
		}
		p.reportAccountOutcome(acct.ID, false, status, false, flowErr.Error())
		lastErr = flowErr
	}

	if lastErr == nil {
		lastErr = ErrNoGeminiAccountAvailable
	}
	return GeminiVideoResult{}, lastErr
}

func (p *GeminiProvider) executeFlowVideoOnAccount(
	ctx context.Context,
	acct *geminiAccount,
	model, prompt, imageURL string,
	opts VideoSubmitOptions,
	progressCb func(progress int, note string),
) (GeminiVideoResult, error) {
	sess, err := p.fetchFlowSession(ctx, acct)
	if err != nil {
		return GeminiVideoResult{}, err
	}

	recaptchaTok, err := p.resolveFlowRecaptchaToken(ctx, acct, "VIDEO_GENERATION")
	if err != nil {
		return GeminiVideoResult{}, err
	}

	aspect := resolveFlowAspectRatio(opts)
	hasImage := strings.TrimSpace(imageURL) != ""
	modelKey := resolveFlowVideoModelKey(model, hasImage)
	sceneID := uuid.NewString()
	sessionID := ";" + fmt.Sprintf("%d", time.Now().UnixMilli())

	var endpoint string
	var requestItem map[string]interface{}
	if hasImage {
		mediaID, upErr := p.uploadFlowImage(ctx, acct, sess.AccessToken, imageURL, aspect)
		if upErr != nil {
			return GeminiVideoResult{}, upErr
		}
		endpoint = "/v1/video:batchAsyncGenerateVideoStartImage"
		requestItem = map[string]interface{}{
			"aspectRatio": aspect,
			"seed":        12345,
			"textInput": map[string]interface{}{
				"prompt": prompt,
			},
			"videoModelKey": modelKey,
			"startImage": map[string]interface{}{
				"mediaId": mediaID,
			},
			"metadata": map[string]interface{}{
				"sceneId": sceneID,
			},
		}
	} else {
		endpoint = "/v1/video:batchAsyncGenerateVideoText"
		requestItem = map[string]interface{}{
			"aspectRatio": aspect,
			"seed":        12345,
			"textInput": map[string]interface{}{
				"prompt": prompt,
			},
			"videoModelKey": modelKey,
			"metadata": map[string]interface{}{
				"sceneId": sceneID,
			},
		}
	}

	payload := map[string]interface{}{
		"clientContext": map[string]interface{}{
			"sessionId": sessionID,
			"tool":      "PINHOLE",
			"recaptchaContext": map[string]interface{}{
				"token": recaptchaTok,
			},
		},
		"requests": []interface{}{requestItem},
	}
	bodyBytes, _ := json.Marshal(payload)
	submitURL := strings.TrimRight(p.flowAPIBaseURL, "/") + endpoint
	ua := geminiUserAgentForProfile(acct.TLSProfile)

	resp, _, err := p.doRequestWithStickyProxy(ctx, acct, func() (httpclient.HttpMethod, string, httpclient.Headers, []*http.Cookie, []byte, error) {
		headers := httpclient.Headers{
			"User-Agent":    ua,
			"Authorization": "Bearer " + sess.AccessToken,
			"Content-Type":  "application/json",
			"Origin":        "https://labs.google",
		}
		return http.MethodPost, submitURL, headers, nil, bodyBytes, nil
	})
	if err != nil {
		return GeminiVideoResult{}, err
	}
	defer resp.Body.Close()

	rawSubmit, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 400 {
		return GeminiVideoResult{}, fmt.Errorf("Flow Veo 提交失败 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(rawSubmit)))
	}

	var submitParsed struct {
		Operations []struct {
			Operation struct {
				Name string `json:"name"`
			} `json:"operation"`
			SceneID string `json:"sceneId"`
			Status  string `json:"status"`
		} `json:"operations"`
	}
	if err := json.Unmarshal(rawSubmit, &submitParsed); err != nil || len(submitParsed.Operations) == 0 || submitParsed.Operations[0].Operation.Name == "" {
		return GeminiVideoResult{}, fmt.Errorf("Flow Veo 未返回有效 operation 句柄: %s", truncateString(string(rawSubmit), 200))
	}

	opName := submitParsed.Operations[0].Operation.Name
	if submitParsed.Operations[0].SceneID != "" {
		sceneID = submitParsed.Operations[0].SceneID
	}

	if progressCb != nil {
		progressCb(40, "Flow Veo 任务已提交，等待视频渲染")
	}

	pollURL := strings.TrimRight(p.flowAPIBaseURL, "/") + "/v1/video:batchCheckAsyncVideoGenerationStatus"
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()

	progress := 45
	for {
		select {
		case <-ctx.Done():
			return GeminiVideoResult{}, ctx.Err()
		case <-ticker.C:
			pollPayload, _ := json.Marshal(map[string]interface{}{
				"operations": []map[string]interface{}{
					{
						"operation": map[string]interface{}{"name": opName},
						"sceneId":   sceneID,
					},
				},
			})
			pResp, _, pErr := p.doRequestWithStickyProxy(ctx, acct, func() (httpclient.HttpMethod, string, httpclient.Headers, []*http.Cookie, []byte, error) {
				headers := httpclient.Headers{
					"User-Agent":    ua,
					"Authorization": "Bearer " + sess.AccessToken,
					"Content-Type":  "application/json",
					"Origin":        "https://labs.google",
				}
				return http.MethodPost, pollURL, headers, nil, pollPayload, nil
			})
			if pErr != nil {
				return GeminiVideoResult{}, pErr
			}
			rawPoll, _ := io.ReadAll(io.LimitReader(pResp.Body, 4<<20))
			_ = pResp.Body.Close()

			if pResp.StatusCode >= 400 {
				return GeminiVideoResult{}, fmt.Errorf("Flow Veo 轮询失败 HTTP %d: %s", pResp.StatusCode, strings.TrimSpace(string(rawPoll)))
			}

			var pollParsed struct {
				Operations []struct {
					Status    string `json:"status"`
					Operation struct {
						Error *struct {
							Message string `json:"message"`
							Code    int    `json:"code"`
						} `json:"error"`
						Metadata *struct {
							Video *struct {
								FifeURL string `json:"fifeUrl"`
							} `json:"video"`
						} `json:"metadata"`
					} `json:"operation"`
				} `json:"operations"`
			}
			if err := json.Unmarshal(rawPoll, &pollParsed); err != nil || len(pollParsed.Operations) == 0 {
				continue
			}

			op := pollParsed.Operations[0]
			switch op.Status {
			case "MEDIA_GENERATION_STATUS_FAILED":
				errMsg := "Flow Veo 生成失败"
				if op.Operation.Error != nil && op.Operation.Error.Message != "" {
					errMsg = op.Operation.Error.Message
				}
				return GeminiVideoResult{}, errors.New(errMsg)
			case "MEDIA_GENERATION_STATUS_SUCCESSFUL":
				videoURL := ""
				if op.Operation.Metadata != nil && op.Operation.Metadata.Video != nil {
					videoURL = strings.TrimSpace(op.Operation.Metadata.Video.FifeURL)
				}
				if videoURL == "" {
					return GeminiVideoResult{}, errors.New("Flow Veo 状态成功但未返回 fifeUrl")
				}
				if progressCb != nil {
					progressCb(90, "Flow Veo 渲染完成，正在通过粘性代理拉取成片")
				}
				vidBytes, _, dlErr := p.downloadAccountMediaBytes(ctx, acct, videoURL)
				if dlErr != nil {
					return GeminiVideoResult{}, fmt.Errorf("下载 Flow Veo 视频失败: %w", dlErr)
				}
				return GeminiVideoResult{
					AccountID:    acct.ID,
					AccountEmail: acct.Email,
					Proxy:        acct.Proxy,
					Model:        model,
					VideoURL:     videoURL,
					VideoBytes:   vidBytes,
				}, nil
			default:
				if progress < 88 {
					progress += 5
				}
				if progressCb != nil {
					progressCb(progress, "Flow Veo 视频渲染中")
				}
			}
		}
	}
}

func (p *GeminiProvider) executeGeminiWebVideoOnAccount(
	ctx context.Context,
	acct *geminiAccount,
	model, prompt, imageURL string,
	opts VideoSubmitOptions,
	progressCb func(progress int, note string),
) (GeminiVideoResult, error) {
	pg, _, err := p.fetchGeminiPageContext(ctx, acct)
	if err != nil {
		return GeminiVideoResult{}, err
	}
	var uploadedRefs []string
	if strings.TrimSpace(imageURL) != "" {
		b64, mimeType, imgErr := p.resolveImageInputToBase64(ctx, acct, imageURL)
		if imgErr == nil {
			if raw, decErr := base64.StdEncoding.DecodeString(b64); decErr == nil && len(raw) > 0 {
				if refID, upErr := p.uploadGeminiImage(ctx, acct, GeminiImageInput{
					Data:        raw,
					Filename:    "start_frame.png",
					ContentType: mimeType,
				}); upErr == nil {
					uploadedRefs = append(uploadedRefs, refID)
				}
			}
		}
	}

	if progressCb != nil {
		progressCb(45, "正在通过 Gemini Web (AI Pro/Ultra) 请求 Veo 视频生成")
	}
	vidPrompt := "Generate a video with Veo: " + strings.TrimSpace(prompt)
	if ar := NormalizeVideoAspectRatio(opts.AspectRatio); ar != "" {
		vidPrompt += " (aspect ratio " + ar + ")"
	}
	parsed, _, genErr := p.executeGeminiStreamGenerate(ctx, acct, pg, vidPrompt, model, uploadedRefs)
	if genErr != nil {
		return GeminiVideoResult{}, genErr
	}
	if len(parsed.Videos) == 0 {
		return GeminiVideoResult{}, errors.New("Gemini Web 未返回 Veo 视频产物")
	}
	vidURL := parsed.Videos[0]
	vidBytes, _, dlErr := p.downloadAccountMediaBytes(ctx, acct, vidURL)
	if dlErr != nil {
		return GeminiVideoResult{}, dlErr
	}
	return GeminiVideoResult{
		AccountID:    acct.ID,
		AccountEmail: acct.Email,
		Proxy:        acct.Proxy,
		Model:        model,
		VideoURL:     vidURL,
		VideoBytes:   vidBytes,
	}, nil
}
