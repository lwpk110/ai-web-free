package provider

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ai-web-free/internal/accounts"
	"ai-web-free/internal/proxy"
)

func TestParseGrokCardAttachmentJSON(t *testing.T) {
	// 1. Standard cardAttachment.jsonData format
	raw1 := `{"image_chunk":{"imageUrl":"users/ad6002bb-9233-4f95-bdc7-be6fc073fa8e/generated/068ec53d-2dc4-4d89-9db8-02450fc21da4/image.jpg","imageUuid":"068ec53d-2dc4-4d89-9db8-02450fc21da4"}}`
	u1 := parseGrokCardAttachmentJSON(raw1)
	if u1 != "users/ad6002bb-9233-4f95-bdc7-be6fc073fa8e/generated/068ec53d-2dc4-4d89-9db8-02450fc21da4/image.jpg" {
		t.Fatalf("expected imageUrl extracted from image_chunk, got: %s", u1)
	}

	// 2. Direct imageUrl format
	raw2 := `{"imageUrl":"users/test/image.jpg"}`
	u2 := parseGrokCardAttachmentJSON(raw2)
	if u2 != "users/test/image.jpg" {
		t.Fatalf("expected imageUrl extracted, got: %s", u2)
	}

	// 3. Fallback regex extraction
	raw3 := `{"some_nested_data": {"imageUrl":"users/nested/image.jpg"}}`
	u3 := parseGrokCardAttachmentJSON(raw3)
	if u3 != "users/nested/image.jpg" {
		t.Fatalf("expected nested imageUrl extracted, got: %s", u3)
	}
}

func TestParseGrokImageStream(t *testing.T) {
	streamData := strings.Join([]string{
		`{"result":{"response":{"token":"Thinking..."}}}`,
		`{"result":{"response":{"cardAttachment":{"jsonData":"{\"image_chunk\":{\"imageUrl\":\"users/ad6002bb/generated/1234/image.jpg\",\"imageUuid\":\"1234\"}}","type":"IMAGE"}}}}`,
		`{"result":{"response":{"token":"Image generated successfully"}}}`,
	}, "\n")

	foundURL, err := parseGrokImageStream(strings.NewReader(streamData))
	if err != nil {
		t.Fatalf("unexpected error parsing grok stream: %v", err)
	}
	expected := "users/ad6002bb/generated/1234/image.jpg"
	if foundURL != expected {
		t.Fatalf("expected %s, got %s", expected, foundURL)
	}
}

func TestResolveGrokAssetURL(t *testing.T) {
	// Relative path
	u1 := resolveGrokAssetURL("https://assets.grok.com", "users/123/img.jpg")
	if u1 != "https://assets.grok.com/users/123/img.jpg" {
		t.Fatalf("expected joined url, got: %s", u1)
	}

	// Leading slash
	u2 := resolveGrokAssetURL("https://assets.grok.com/", "/users/123/img.jpg")
	if u2 != "https://assets.grok.com/users/123/img.jpg" {
		t.Fatalf("expected trimmed slash url, got: %s", u2)
	}

	// Absolute path
	u3 := resolveGrokAssetURL("https://assets.grok.com", "https://cdn.grok.com/custom/img.jpg")
	if u3 != "https://cdn.grok.com/custom/img.jpg" {
		t.Fatalf("expected preserved absolute url, got: %s", u3)
	}
}

func TestGrokGenerateImageAssetSuccessAndFailover(t *testing.T) {
	fakeImageBytes := []byte("FAKE_JPEG_IMAGE_BINARY_DATA_FOR_GROK_TEST")
	expectedB64 := base64.StdEncoding.EncodeToString(fakeImageBytes)

	// Mock Grok Upstream Server
	account1Hit := false
	account2Hit := false
	assetServerHit := false

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rest/app-chat/conversations/new":
			cookie := r.Header.Get("Cookie")
			if strings.Contains(cookie, "token-bad") {
				account1Hit = true
				// Return 401 Unauthorized for expired account
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":{"code":16,"message":"Invalid credentials"}}`))
				return
			}
			if strings.Contains(cookie, "token-good") {
				account2Hit = true
				// Return 200 with cardAttachment stream
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				payload := `data: {"result":{"response":{"cardAttachment":{"jsonData":"{\"image_chunk\":{\"imageUrl\":\"users/test-uuid/generated/img-001/image.jpg\",\"imageUuid\":\"img-001\"}}","type":"IMAGE"}}}}`
				_, _ = w.Write([]byte(payload + "\n\n"))
				return
			}
			w.WriteHeader(http.StatusBadRequest)
		case "/users/test-uuid/generated/img-001/image.jpg":
			assetServerHit = true
			// Validate that cookie and referer were sent
			if !strings.Contains(r.Header.Get("Cookie"), "token-good") {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte("Forbidden: missing cookie"))
				return
			}
			w.Header().Set("Content-Type", "image/jpeg")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(fakeImageBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()

	p := NewGrokProvider(nil, ts.URL, "", accounts.PoolPolicy{})
	p.SetAssetBaseURL(ts.URL)

	// Inject 2 accounts: account 1 (bad token) and account 2 (good token)
	added := p.AddAccounts([]string{
		"sso=token-bad; sso-rw=token-bad",
		"sso=token-good; sso-rw=token-good",
	}, false)
	if added != 2 {
		t.Fatalf("expected 2 accounts added, got %d", added)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	res, err := p.GenerateImageAsset(ctx, "a futuristic cyber city", "grok-2-image", "1024x1024", 1)
	if err != nil {
		t.Fatalf("GenerateImageAsset failed: %v", err)
	}

	if !account1Hit {
		t.Fatalf("expected account 1 to be attempted first")
	}
	if !account2Hit {
		t.Fatalf("expected account 2 to be hit on failover")
	}
	if !assetServerHit {
		t.Fatalf("expected image asset server to be called to download bytes")
	}

	if len(res.Images) == 0 {
		t.Fatalf("expected at least 1 image returned")
	}
	if res.Images[0].B64JSON != expectedB64 {
		t.Fatalf("expected base64 matches fakeImageBytes")
	}
	if !strings.Contains(res.Trace, "401") || !strings.Contains(res.Trace, "200:ok") {
		t.Fatalf("expected failover trace showing 401 then 200, got: %s", res.Trace)
	}
	if res.Attempts != 2 {
		t.Fatalf("expected 2 attempts, got: %d", res.Attempts)
	}

	// Verify account 1 was marked expired
	p.mu.RLock()
	var acct1 *grokAccount
	for _, a := range p.accounts {
		if a.Cookie == "token-bad" || a.Cookie == "sso=token-bad; sso-rw=token-bad" {
			acct1 = a
			break
		}
	}
	p.mu.RUnlock()

	if acct1 == nil {
		t.Fatalf("account 1 not found in pool")
	}
	if acct1.Status != accounts.StatusExpired {
		t.Fatalf("expected account 1 marked StatusExpired, got: %s", acct1.Status)
	}
}

func TestGrokGenerateImageAssetRateLimit429(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"code":8,"message":"Rate limited"}}`))
	}))
	defer ts.Close()

	p := NewGrokProvider(nil, ts.URL, "", accounts.PoolPolicy{})
	added := p.AddAccounts([]string{
		"sso=token-429; sso-rw=token-429",
	}, false)
	if added != 1 {
		t.Fatalf("expected 1 account added")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	_, err := p.GenerateImageAsset(ctx, "a prompt", "grok-2-image", "1024x1024", 1)
	if err == nil {
		t.Fatalf("expected error on 429 rate limit")
	}

	p.mu.RLock()
	acct := p.accounts[0]
	p.mu.RUnlock()

	if acct.Status != accounts.StatusRateLimited {
		t.Fatalf("expected account marked StatusRateLimited, got: %s", acct.Status)
	}
	if !acct.IsInCooldown(time.Now()) {
		t.Fatalf("expected account in cooldown")
	}
}

func TestGrokGenerateImageAssetDeadProxyFallback(t *testing.T) {
	// Bind and immediately close an ephemeral listener to obtain a guaranteed refused local port.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	deadProxy := "http://" + ln.Addr().String()
	_ = ln.Close()

	fakeImageBytes := []byte("GROK_DIRECT_FALLBACK_JPEG")
	expectedB64 := base64.StdEncoding.EncodeToString(fakeImageBytes)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rest/app-chat/conversations/new":
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`data: {"result":{"response":{"cardAttachment":{"jsonData":"{\"image_chunk\":{\"imageUrl\":\"users/test/generated/fallback-1/image.jpg\"}}"}}}}` + "\n\n"))
		case "/users/test/generated/fallback-1/image.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(fakeImageBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()

	pxPool := proxy.NewPool([]string{deadProxy})
	p := NewGrokProvider(pxPool, ts.URL, "", accounts.PoolPolicy{})
	p.SetAssetBaseURL(ts.URL)
	p.AddAccounts([]string{"sso=token-fallback; sso-rw=token-fallback"}, false)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	res, err := p.GenerateImageAsset(ctx, "fallback cat", "grok-2-image", "1024x1024", 1)
	if err != nil {
		t.Fatalf("expected direct fallback to succeed, got: %v", err)
	}
	if len(res.Images) != 1 || res.Images[0].B64JSON != expectedB64 {
		t.Fatalf("unexpected image result: %+v", res.Images)
	}
	snaps := pxPool.Snapshots(nil)
	if len(snaps) != 1 || snaps[0].TotalFailures == 0 {
		t.Fatalf("expected dead proxy failure recorded in proxy pool, got: %+v", snaps)
	}
}

func TestParseGrokCardAttachmentJSONRejectsSearchAndInvalidCards(t *testing.T) {
	// 1. Search / citation / external cards must be rejected
	rejectedCards := []struct {
		name string
		raw  string
	}{
		{
			name: "render_searched_image",
			raw:  `{"cardType":"image_card","type":"render_searched_image","imageUrl":"https://images.unsplash.com/photo-123.jpg","url":"https://unsplash.com/photos/123"}`,
		},
		{
			name: "render_inline_citation",
			raw:  `{"type":"render_inline_citation","url":"https://en.wikipedia.org/wiki/Lighthouse"}`,
		},
		{
			name: "external_domain_even_if_generated_card_type",
			raw:  `{"cardType":"generated_image_card","type":"render_generated_image","image_chunk":{"imageUrl":"https://images.unsplash.com/photo-stock.jpg","progress":100}}`,
		},
		{
			name: "partial_part_url",
			raw:  `{"cardType":"generated_image_card","type":"render_generated_image","image_chunk":{"imageUrl":"users/u1/generated/g1-part-0/image.jpg","progress":100}}`,
		},
		{
			name: "incomplete_progress",
			raw:  `{"cardType":"generated_image_card","type":"render_generated_image","image_chunk":{"imageUrl":"users/u1/generated/g1/image.jpg","progress":50}}`,
		},
		{
			name: "moderated_chunk",
			raw:  `{"cardType":"generated_image_card","type":"render_generated_image","image_chunk":{"imageUrl":"users/u1/generated/g1/image.jpg","moderated":true}}`,
		},
		{
			name: "system_err_code",
			raw:  `{"cardType":"generated_image_card","type":"render_generated_image","image_chunk":{"imageUrl":"users/u1/generated/g1/image.jpg","systemErrCode":429}}`,
		},
		{
			name: "generic_url_field_only",
			raw:  `{"url":"users/test/generated/should-not-accept-card-url/image.jpg"}`,
		},
	}

	for _, tc := range rejectedCards {
		if got := parseGrokCardAttachmentJSON(tc.raw); got != "" {
			t.Fatalf("%s: expected rejection (empty url), got %q", tc.name, got)
		}
	}

	// 2. Valid generated_image_card passes
	validRaw := `{"cardType":"generated_image_card","type":"render_generated_image","image_chunk":{"imageUrl":"users/u1/generated/g1/image.jpg","progress":100,"moderated":false}}`
	if got := parseGrokCardAttachmentJSON(validRaw); got != "users/u1/generated/g1/image.jpg" {
		t.Fatalf("expected valid generated card url, got %q", got)
	}
}

func TestParseGrokImageStreamRejectsSearchAndDetectsRateLimit(t *testing.T) {
	// 1. Stream with only search card + external modelOutput URLs must fail
	searchOnlyStream := strings.Join([]string{
		`data: {"result":{"response":{"cardAttachment":{"cardType":"image_card","type":"render_searched_image","jsonData":"{\"cardType\":\"image_card\",\"type\":\"render_searched_image\",\"image\":{\"link\":\"https://example.com/maple.jpg\"},\"url\":\"https://example.com/maple\"}"}}}}`,
		`data: {"result":{"response":{"modelOutput":{"imageUrls":["https://images.unsplash.com/photo-maple.jpg"]}}}}`,
		`data: [DONE]`,
	}, "\n")
	if u, rateLimited, err := parseGrokImageStreamWithBase(strings.NewReader(searchOnlyStream), "https://assets.grok.com"); err == nil || u != "" || rateLimited {
		t.Fatalf("expected search-only stream to fail without rateLimited, got url=%q rateLimited=%v err=%v", u, rateLimited, err)
	}

	// 2. Partial progress (-part-0) skipped in favor of final 100% URL
	progressiveStream := strings.Join([]string{
		`data: {"result":{"response":{"streamingImageGenerationResponse":{"imageUrl":"users/u2/generated/g2-part-0/image.jpg","progress":40,"moderated":false}}}}`,
		`data: {"result":{"response":{"streamingImageGenerationResponse":{"imageUrl":"users/u2/generated/g2/image.jpg","progress":100,"moderated":false}}}}`,
	}, "\n")
	u, rateLimited, err := parseGrokImageStreamWithBase(strings.NewReader(progressiveStream), "https://assets.grok.com")
	if err != nil || rateLimited || u != "users/u2/generated/g2/image.jpg" {
		t.Fatalf("expected final progress=100 url, got url=%q rateLimited=%v err=%v", u, rateLimited, err)
	}

	// 3. renderToolRateLimited (IMAGINE_USAGE_REASON_NOT_IN_PLAN) detected as rateLimited
	rateLimitStream := `data: {"error":{"code":8,"message":"Rate limited","renderToolRateLimited":{"reason":"IMAGINE_USAGE_REASON_NOT_IN_PLAN"}}}`
	if _, rateLimited, err := parseGrokImageStreamWithBase(strings.NewReader(rateLimitStream), "https://assets.grok.com"); err == nil || !rateLimited {
		t.Fatalf("expected rateLimited=true on renderToolRateLimited, got rateLimited=%v err=%v", rateLimited, err)
	}

	// 4. Streaming image moderated after intermediate progress fails
	moderatedStream := strings.Join([]string{
		`data: {"result":{"response":{"streamingImageGenerationResponse":{"imageUrl":"users/u2/generated/g2/image.jpg","progress":100,"moderated":false}}}}`,
		`data: {"result":{"response":{"streamingImageGenerationResponse":{"imageUrl":"users/u2/generated/g2/image.jpg","progress":100,"moderated":true}}}}`,
	}, "\n")
	if _, _, err := parseGrokImageStreamWithBase(strings.NewReader(moderatedStream), "https://assets.grok.com"); err == nil {
		t.Fatalf("expected error when image is moderated")
	}
}

func TestGrokGenerateImageAssetSearchCardRotatesToValidAccount(t *testing.T) {
	validBytes := []byte("VALID_GROK_GENERATED_IMAGE_BYTES")
	expectedB64 := base64.StdEncoding.EncodeToString(validBytes)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rest/app-chat/conversations/new":
			cookie := r.Header.Get("Cookie")
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			if strings.Contains(cookie, "token-search-only") {
				_, _ = w.Write([]byte(`data: {"result":{"response":{"cardAttachment":{"type":"render_searched_image","cardType":"image_card","jsonData":"{\"cardType\":\"image_card\",\"type\":\"render_searched_image\",\"url\":\"https://example.com/lighthouse.jpg\"}"}}}}` + "\n\n"))
				return
			}
			_, _ = w.Write([]byte(`data: {"result":{"response":{"cardAttachment":{"jsonData":"{\"cardType\":\"generated_image_card\",\"type\":\"render_generated_image\",\"image_chunk\":{\"imageUrl\":\"users/u2/generated/ok-1/image.jpg\",\"progress\":100}}"}}}}` + "\n\n"))
		case "/users/u2/generated/ok-1/image.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(validBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()

	p := NewGrokProvider(nil, ts.URL, "", accounts.PoolPolicy{})
	p.SetAssetBaseURL(ts.URL)
	p.AddAccounts([]string{
		"sso=token-search-only; sso-rw=token-search-only",
		"sso=token-gen-ok; sso-rw=token-gen-ok",
	}, false)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	res, err := p.GenerateImageAsset(ctx, "a cyberpunk cat", "grok-2-image", "1024x1024", 1)
	if err != nil {
		t.Fatalf("expected rotation to valid account to succeed, got: %v", err)
	}
	if res.Attempts != 2 || res.AccountID == "" {
		t.Fatalf("expected 2 attempts after search-card rejection, got attempts=%d trace=%s", res.Attempts, res.Trace)
	}
	if !strings.Contains(res.Trace, "200:parse_err") || !strings.Contains(res.Trace, "200:ok") {
		t.Fatalf("unexpected failover trace: %s", res.Trace)
	}
	if len(res.Images) != 1 || res.Images[0].B64JSON != expectedB64 {
		t.Fatalf("unexpected returned images: %+v", res.Images)
	}
}

func buildSyntheticJPEGForDHash(width, height int, targetHash uint64) []byte {
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for row := 0; row < 8; row++ {
		var lum [9]uint8
		var base [9]int
		for col := 0; col < 8; col++ {
			bitIdx := uint(63 - (row*8 + col))
			if ((targetHash >> bitIdx) & 1) == 1 {
				base[col+1] = base[col] - 25
			} else {
				base[col+1] = base[col] + 25
			}
		}
		minV := base[0]
		for _, v := range base {
			if v < minV {
				minV = v
			}
		}
		for col := 0; col < 9; col++ {
			lum[col] = uint8(16 + (base[col] - minV))
		}
		y0, y1 := row*height/8, (row+1)*height/8
		for col := 0; col < 9; col++ {
			x0, x1 := col*width/9, (col+1)*width/9
			c := color.RGBA{R: lum[col], G: lum[col], B: lum[col], A: 255}
			for py := y0; py < y1; py++ {
				for px := x0; px < x1; px++ {
					img.SetRGBA(px, py, c)
				}
			}
		}
	}
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95})
	return buf.Bytes()
}

func TestGrokGenerateImageAssetDecoyAndInvalidContentType(t *testing.T) {
	decoyBytes := buildSyntheticJPEGForDHash(832, 1248, grokPlaceholderDecoys[0].Hash)
	validBytes := buildSyntheticJPEGForDHash(512, 512, 0x0f00f00ff00ff00f)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rest/app-chat/conversations/new":
			cookie := r.Header.Get("Cookie")
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			switch {
			case strings.Contains(cookie, "token-decoy"):
				_, _ = w.Write([]byte(`data: {"result":{"response":{"cardAttachment":{"jsonData":"{\"cardType\":\"generated_image_card\",\"type\":\"render_generated_image\",\"image_chunk\":{\"imageUrl\":\"users/u1/generated/decoy/image.jpg\",\"progress\":100}}"}}}}` + "\n\n"))
			case strings.Contains(cookie, "token-html"):
				_, _ = w.Write([]byte(`data: {"result":{"response":{"cardAttachment":{"jsonData":"{\"cardType\":\"generated_image_card\",\"type\":\"render_generated_image\",\"image_chunk\":{\"imageUrl\":\"users/u2/generated/html/image.jpg\",\"progress\":100}}"}}}}` + "\n\n"))
			default:
				_, _ = w.Write([]byte(`data: {"result":{"response":{"cardAttachment":{"jsonData":"{\"cardType\":\"generated_image_card\",\"type\":\"render_generated_image\",\"image_chunk\":{\"imageUrl\":\"users/u3/generated/real/image.jpg\",\"progress\":100}}"}}}}` + "\n\n"))
			}
		case "/users/u1/generated/decoy/image.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(decoyBytes)
		case "/users/u2/generated/html/image.jpg":
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("<html><body>Blocked</body></html>"))
		case "/users/u3/generated/real/image.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(validBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()

	p := NewGrokProvider(nil, ts.URL, "", accounts.PoolPolicy{})
	p.SetAssetBaseURL(ts.URL)
	p.AddAccounts([]string{
		"sso=token-decoy; sso-rw=token-decoy",
		"sso=token-html; sso-rw=token-html",
		"sso=token-real; sso-rw=token-real",
	}, false)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	res, err := p.GenerateImageAsset(ctx, "a neon dragon", "grok-2-image", "1024x1024", 1)
	if err != nil {
		t.Fatalf("expected decoy & html accounts to rotate to real account, got err=%v (trace=%s)", err, res.Trace)
	}
	if res.Attempts != 3 {
		t.Fatalf("expected 3 attempts across decoy, html, and real accounts, got %d (trace=%s)", res.Attempts, res.Trace)
	}
	if !strings.Contains(res.Trace, "200:decoy_err") || !strings.Contains(res.Trace, "200:dl_err") || !strings.Contains(res.Trace, "200:ok") {
		t.Fatalf("unexpected decoy/html trace: %s", res.Trace)
	}
	if len(res.Images) != 1 || res.Images[0].B64JSON != base64.StdEncoding.EncodeToString(validBytes) {
		t.Fatalf("expected valid image bytes from third account")
	}
}
