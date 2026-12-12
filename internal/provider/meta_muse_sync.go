package provider

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"ai-web-free/internal/config"
	"ai-web-free/internal/db"
	"ai-web-free/internal/storage"
)

const maxMuseSyncAssetBytes int64 = 64 << 20

// MuseVaultAssetInput 描述待按需同步至 Muse Workspace 的资产库素材或路径引用。
type MuseVaultAssetInput struct {
	VaultAssetID string `json:"vault_asset_id,omitempty"`
	Kind         string `json:"kind,omitempty"` // char | scene | prop | audio | image | video | ref
	EntityID     string `json:"entity_id,omitempty"`
	Name         string `json:"name,omitempty"`
	Note         string `json:"note,omitempty"`
	URL          string `json:"url,omitempty"`
	TargetPath   string `json:"target_path,omitempty"`
}

// MuseVaultAssetPayload 表示从统一资产库 v2 解析出的二进制内容与元数据。
type MuseVaultAssetPayload struct {
	VaultAssetID string
	Kind         string
	Name         string
	Note         string
	ContentHash  string
	MimeType     string
	Ext          string
	Data         []byte
	SourceURL    string
}

// MuseVaultAssetReader 允许上层（如 AssetVaultHandler）注入自定义资产读取器，支持内存态与分层存储。
type MuseVaultAssetReader func(ctx context.Context, assetID string) (*MuseVaultAssetPayload, error)

// MuseFallbackUpload 描述 L3（Noise fs.write 不可用）时需随首条消息通过 DOM 上传的本地兜底文件。
type MuseFallbackUpload struct {
	WorkspacePath string `json:"workspace_path"`
	SandboxURI    string `json:"sandbox_uri"`
	VaultAssetID  string `json:"vault_asset_id,omitempty"`
	ContentHash   string `json:"content_hash"`
	MimeType      string `json:"mime_type,omitempty"`
	Size          int64  `json:"size"`
	LocalTempPath string `json:"local_temp_path,omitempty"`
	FallbackNote  string `json:"fallback_note,omitempty"`
	Data          []byte `json:"-"`
}

// MuseSyncRequest 描述向指定 Muse 账号 Workspace 按需懒同步资产与 manifest.md 的请求。
type MuseSyncRequest struct {
	ScopeType       string                `json:"scope_type,omitempty"`
	ScopeKey        string                `json:"scope_key,omitempty"`
	SeriesID        string                `json:"series_id,omitempty"`
	ProjectID       string                `json:"project_id,omitempty"`
	ProjectTitle    string                `json:"project_title,omitempty"`
	EpisodeID       string                `json:"episode_id,omitempty"`
	EpisodeNumber   int                   `json:"episode_number,omitempty"`
	BatchID         string                `json:"batch_id,omitempty"`
	RootTaskID      string                `json:"root_task_id,omitempty"`
	WorkspaceDir    string                `json:"workspace_dir,omitempty"`
	CollectionID    string                `json:"collection_id,omitempty"`
	VaultAssetIDs   []string              `json:"vault_asset_ids,omitempty"`
	WorkspaceRefs   []string              `json:"workspace_refs,omitempty"`
	Assets          []MuseVaultAssetInput `json:"assets,omitempty"`
	ManifestData    *MuseManifestData     `json:"manifest_data,omitempty"`
	IncludeManifest *bool                 `json:"include_manifest,omitempty"`
	VerifyUpstream  bool                  `json:"verify_upstream,omitempty"`
}

// MuseSyncResult 描述一次按需懒同步的结果（包含新增同步、缓存命中跳过与 L3 DOM 上传兜底清单）。
type MuseSyncResult struct {
	AccountID       string               `json:"account_id"`
	ScopeKey        string               `json:"scope_key"`
	WorkspaceDir    string               `json:"workspace_dir"`
	ManifestPath    string               `json:"manifest_path,omitempty"`
	ManifestVersion int                  `json:"manifest_version,omitempty"`
	Synced          []MuseWorkspaceFile  `json:"synced"`
	Skipped         []MuseWorkspaceFile  `json:"skipped"`
	FallbackUploads []MuseFallbackUpload `json:"fallback_uploads"`
	ResolvedRefs    []string             `json:"resolved_refs"`
	Errors          []string             `json:"errors,omitempty"`
}

type syncFlightCall struct {
	wg  sync.WaitGroup
	res *MuseWorkspaceWriteResult
	err error
}

// MuseWorkspaceSyncer 负责 ADR-0028 §7 统一资产库 v2 到 Muse 账号沙箱 Workspace 的跨账号按需懒同步。
type MuseWorkspaceSyncer struct {
	provider *MetaMuseProvider
	sfMu     sync.Mutex
	sfCalls  map[string]*syncFlightCall
}

// NewMuseWorkspaceSyncer 创建绑定到 MetaMuseProvider 的按需懒同步协调器。
func NewMuseWorkspaceSyncer(p *MetaMuseProvider) *MuseWorkspaceSyncer {
	return &MuseWorkspaceSyncer{
		provider: p,
		sfCalls:  make(map[string]*syncFlightCall),
	}
}

// SetVaultAssetReader 注入统一资产库 v2 读取回调（避免 internal/provider 与 internal/handler 循环依赖）。
func (p *MetaMuseProvider) SetVaultAssetReader(reader MuseVaultAssetReader) {
	if p == nil {
		return
	}
	p.videoResolverMu.Lock()
	p.vaultAssetReader = reader
	p.videoResolverMu.Unlock()
}

// GetSyncer 返回（并惰性初始化）挂在 MetaMuseProvider 上的 MuseWorkspaceSyncer。
func (p *MetaMuseProvider) GetSyncer() *MuseWorkspaceSyncer {
	if p == nil {
		return nil
	}
	p.syncerMu.Lock()
	defer p.syncerMu.Unlock()
	if p.workspaceSyncer == nil {
		p.workspaceSyncer = NewMuseWorkspaceSyncer(p)
	}
	return p.workspaceSyncer
}

// SyncMuseWorkspaceAssets 显式同步指定资产与 manifest.md 至目标 Muse 账号 Workspace。
func (p *MetaMuseProvider) SyncMuseWorkspaceAssets(ctx context.Context, accountID string, req MuseSyncRequest) (*MuseSyncResult, error) {
	sess, _, err := p.findActiveMuseAccount(accountID)
	if err != nil {
		return nil, err
	}
	return p.GetSyncer().SyncAssetsToAccount(ctx, sess, req)
}

func (p *MetaMuseProvider) findOptionalAccountSession(accountHint string) *metaMuseSession {
	if p == nil {
		return nil
	}
	hint := strings.TrimSpace(accountHint)
	if hint == "" {
		return nil
	}
	p.loadFromDatabase()
	p.mu.RLock()
	defer p.mu.RUnlock()
	for _, s := range p.sessions {
		if s == nil || s.Status != "active" || s.Cookie == "" {
			continue
		}
		if s.SessionID == hint || strings.EqualFold(strings.TrimSpace(s.Email), hint) {
			return s
		}
	}
	return nil
}

// RefreshScopeManifest 在不强制要求账号已在线的情况下刷新作用域的 manifest.md 本地真源，并在主聊账号可用时同步至远端 Workspace。
func (p *MetaMuseProvider) RefreshScopeManifest(
	ctx context.Context,
	scopeInput MuseScopeInput,
	accountHint string,
	snapshot MuseManifestData,
) (*db.MuseWorkspaceManifestRecord, error) {
	if p == nil || p.GetLifecycleManager() == nil {
		return nil, errors.New("muse lifecycle manager unavailable")
	}
	scope := ResolveMuseScope(scopeInput)
	var acct *metaMuseSession
	if strings.TrimSpace(accountHint) != "" {
		acct = p.findOptionalAccountSession(accountHint)
	}
	if acct == nil {
		if store := p.getMuseStore(); store != nil {
			if master, err := store.FindLatestActiveMasterByScope(scope.ScopeKey); err == nil && master != nil {
				acct = p.findOptionalAccountSession(master.AccountID)
			}
		}
	}
	rec, _, err := p.GetLifecycleManager().EnsureManifestPersistedAndSynced(ctx, scope, acct, func(data *MuseManifestData) {
		if t := strings.TrimSpace(snapshot.Title); t != "" {
			data.Title = t
		}
		if ar := strings.TrimSpace(snapshot.AspectRatio); ar != "" {
			data.AspectRatio = ar
		}
		if st := strings.TrimSpace(snapshot.StyleSnapshot); st != "" {
			data.StyleSnapshot = st
		}
		if lk := strings.TrimSpace(snapshot.ContinuityLocks); lk != "" {
			data.ContinuityLocks = lk
		}
		for _, r := range snapshot.Refs {
			UpsertManifestRef(data, r)
		}
		for _, f := range snapshot.Finals {
			UpsertManifestFinal(data, f)
		}
	})
	return rec, err
}

// ConfirmMuseWorkspaceFinal 完成任务/分镜定稿回写至 finals/ 与 manifest.md（并可选自动归档旁聊）。
func (p *MetaMuseProvider) ConfirmMuseWorkspaceFinal(
	ctx context.Context,
	accountHint string,
	req MuseConfirmBindingRequest,
) (*MuseConfirmBindingResult, error) {
	if p == nil || p.GetLifecycleManager() == nil {
		return nil, errors.New("muse lifecycle manager unavailable")
	}
	hint := strings.TrimSpace(accountHint)
	if hint == "" && strings.TrimSpace(req.BindingID) != "" {
		if store := p.getMuseStore(); store != nil {
			if b, err := store.GetBindingByID(req.BindingID); err == nil && b != nil {
				hint = b.AccountID
			}
		}
	}
	acct := p.findOptionalAccountSession(hint)
	return p.GetLifecycleManager().ConfirmAndArchiveSideChat(ctx, acct, req)
}

type resolvedSyncItem struct {
	payload     *MuseVaultAssetPayload
	targetPath  string
	manifestRef MuseManifestRef
}

// SyncAssetsToAccount 按需将缺失或内容变化（SHA-256 不一致）的资产同步到目标 Muse 账号 Workspace。
func (s *MuseWorkspaceSyncer) SyncAssetsToAccount(
	ctx context.Context,
	acct *metaMuseSession,
	req MuseSyncRequest,
) (*MuseSyncResult, error) {
	if s == nil || s.provider == nil {
		return nil, errors.New("muse workspace syncer unavailable")
	}
	if acct == nil {
		return nil, errors.New("nil meta muse account")
	}

	scope := ResolveMuseScope(MuseScopeInput{
		ScopeType:     req.ScopeType,
		ScopeKey:      req.ScopeKey,
		SeriesID:      req.SeriesID,
		ProjectID:     req.ProjectID,
		ProjectTitle:  req.ProjectTitle,
		EpisodeID:     req.EpisodeID,
		EpisodeNumber: req.EpisodeNumber,
		BatchID:       req.BatchID,
		RootTaskID:    req.RootTaskID,
		WorkspaceDir:  req.WorkspaceDir,
	})
	store := s.provider.getMuseStore()

	result := &MuseSyncResult{
		AccountID:       acct.SessionID,
		ScopeKey:        scope.ScopeKey,
		WorkspaceDir:    scope.WorkspaceDir,
		ManifestPath:    scope.SandboxManifestURI(),
		Synced:          []MuseWorkspaceFile{},
		Skipped:         []MuseWorkspaceFile{},
		FallbackUploads: []MuseFallbackUpload{},
		ResolvedRefs:    []string{},
	}

	// 1. 收集待同步资产输入（Assets + VaultAssetIDs + 可选 CollectionID + vault:<id> / 跨账号 WorkspaceRefs）
	inputs := make([]MuseVaultAssetInput, 0, len(req.Assets)+len(req.VaultAssetIDs)+len(req.WorkspaceRefs))
	seenAssetKey := make(map[string]bool)
	addInput := func(in MuseVaultAssetInput) {
		vid := strings.TrimSpace(in.VaultAssetID)
		tp := normalizeMuseWorkspacePath(in.TargetPath, "")
		if vid == "" && tp == "" && strings.TrimSpace(in.URL) == "" {
			return
		}
		key := strings.ToLower(vid + "|" + tp + "|" + strings.TrimSpace(in.URL))
		if seenAssetKey[key] {
			return
		}
		seenAssetKey[key] = true
		in.VaultAssetID = vid
		in.TargetPath = tp
		inputs = append(inputs, in)
	}

	for _, a := range req.Assets {
		addInput(a)
	}
	for _, vid := range req.VaultAssetIDs {
		if clean := strings.TrimSpace(vid); clean != "" {
			addInput(MuseVaultAssetInput{VaultAssetID: clean})
		}
	}
	if cid := strings.TrimSpace(req.CollectionID); cid != "" {
		if gormDB := db.GetDB(); gormDB != nil {
			var colAssets []db.UserAsset
			if err := gormDB.Omit("blob_data").Where("collection_id = ?", cid).Find(&colAssets).Error; err == nil {
				for _, a := range colAssets {
					addInput(MuseVaultAssetInput{
						VaultAssetID: a.ID,
						Kind:         a.Type,
						Name:         a.Title,
						Note:         a.Description,
					})
				}
			}
		}
	}

	// 解析 manifest 中记录的 refs，用于处理仅传 sandbox://workspace/.../refs/... 时的跨账号按需反查
	manifestRefByPath := make(map[string]MuseManifestRef)
	if store != nil && scope.ScopeKey != "" {
		if mRec, mErr := store.GetManifest(scope.ScopeKey); mErr == nil && mRec != nil && strings.TrimSpace(mRec.StructuredJSON) != "" {
			var md MuseManifestData
			if json.Unmarshal([]byte(mRec.StructuredJSON), &md) == nil {
				for _, r := range md.Refs {
					np := normalizeMuseWorkspacePath(r.WorkspaceURI, "")
					if np != "" {
						manifestRefByPath[strings.ToLower(np)] = r
					}
				}
			}
		}
	}

	// 处理 WorkspaceRefs：将 vault:<id> 解析并替换为目标 sandbox:// URI；对已有路径反查对应资产并纳入差量同步
	rawRefs := append([]string(nil), req.WorkspaceRefs...)
	resolvedRefs := make([]string, 0, len(rawRefs))
	resolvedRefSeen := make(map[string]bool)
	addResolvedRef := func(ref string) {
		trimmed := strings.TrimSpace(ref)
		if trimmed == "" {
			return
		}
		if strings.HasPrefix(trimmed, "/workspace/") || strings.HasPrefix(trimmed, "sandbox://") || strings.HasPrefix(trimmed, "workspace/") {
			trimmed = ToSandboxWorkspaceURI(trimmed)
		}
		lk := strings.ToLower(trimmed)
		if resolvedRefSeen[lk] {
			return
		}
		resolvedRefSeen[lk] = true
		resolvedRefs = append(resolvedRefs, trimmed)
	}

	vaultRefIdx := make(map[string]int) // vault_asset_id -> placeholder index in resolvedRefs
	for _, r := range rawRefs {
		trimmed := strings.TrimSpace(r)
		if trimmed == "" {
			continue
		}
		if len(trimmed) > 6 && strings.EqualFold(trimmed[:6], "vault:") {
			vid := strings.TrimSpace(trimmed[6:])
			if vid != "" {
				addInput(MuseVaultAssetInput{VaultAssetID: vid})
				if _, exists := vaultRefIdx[vid]; !exists {
					vaultRefIdx[vid] = len(resolvedRefs)
					resolvedRefs = append(resolvedRefs, trimmed)
				}
			}
			continue
		}
		addResolvedRef(trimmed)
		normPath := normalizeMuseWorkspacePath(trimmed, "")
		if normPath == "" || strings.EqualFold(normPath, scope.ManifestPath) {
			continue
		}
		// 仅对 refs/ 等可从 Vault 反查的路径执行按需懒同步（finals/shots 若属于其他账号但有缓存也可反查）
		if mr, ok := manifestRefByPath[strings.ToLower(normPath)]; ok && strings.TrimSpace(mr.VaultAssetID) != "" {
			addInput(MuseVaultAssetInput{
				VaultAssetID: mr.VaultAssetID,
				Kind:         mr.Kind,
				EntityID:     mr.ID,
				Name:         mr.Name,
				Note:         mr.Note,
				TargetPath:   normPath,
			})
			continue
		}
		if store != nil {
			if sc, scErr := store.FindLatestSyncCacheByPath(normPath); scErr == nil && sc != nil {
				vid := firstNonEmptyStr(sc.VaultAssetID, sc.SourceRefID)
				if vid != "" && (sc.SourceRefType == "vault_asset" || sc.VaultAssetID != "") {
					addInput(MuseVaultAssetInput{
						VaultAssetID: vid,
						TargetPath:   normPath,
					})
				}
			}
		}
	}

	// 2. 解析每个输入资产的二进制字节、SHA-256 与目标 Workspace 路径
	resolvedItems := make([]resolvedSyncItem, 0, len(inputs))
	targetPaths := make([]string, 0, len(inputs))
	seenTargetPaths := make(map[string]bool)

	for _, in := range inputs {
		payload, pErr := s.resolveAssetPayload(ctx, in)
		if pErr != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("resolve asset %q: %v", firstNonEmptyStr(in.VaultAssetID, in.URL, in.TargetPath), pErr))
			continue
		}
		if payload == nil || len(payload.Data) == 0 {
			continue
		}
		kind := firstNonEmptyStr(in.Kind, payload.Kind, "ref")
		entityID := firstNonEmptyStr(in.EntityID, payload.VaultAssetID, "asset")
		targetPath := normalizeMuseWorkspacePath(in.TargetPath, "")
		if targetPath == "" {
			targetPath = MuseWorkspaceRefPath(scope, kind, entityID, payload.ContentHash, payload.Ext)
		}
		pathKey := strings.ToLower(targetPath)
		if seenTargetPaths[pathKey] {
			continue
		}
		seenTargetPaths[pathKey] = true
		targetPaths = append(targetPaths, targetPath)

		sandboxURI := ToSandboxWorkspaceURI(targetPath)
		if idx, ok := vaultRefIdx[in.VaultAssetID]; ok && idx >= 0 && idx < len(resolvedRefs) {
			resolvedRefs[idx] = sandboxURI
			resolvedRefSeen[strings.ToLower(sandboxURI)] = true
		} else {
			addResolvedRef(sandboxURI)
		}

		resolvedItems = append(resolvedItems, resolvedSyncItem{
			payload:    payload,
			targetPath: targetPath,
			manifestRef: MuseManifestRef{
				Kind:         normalizeManifestRefKind(kind),
				Name:         firstNonEmptyStr(in.Name, payload.Name, entityID),
				ID:           firstNonEmptyStr(in.EntityID, payload.VaultAssetID),
				WorkspaceURI: sandboxURI,
				VaultAssetID: payload.VaultAssetID,
				Note:         truncateRunes(cleanMuseSingleLine(firstNonEmptyStr(in.Note, payload.Note)), 48),
			},
		})
	}

	// 3. 批量查询目标账号的 muse_workspace_sync_cache，实现 SHA-256 差量跳过
	cacheByPath := make(map[string]db.MuseWorkspaceSyncCacheRecord)
	if store != nil && len(targetPaths) > 0 {
		if cached, cErr := store.ListSyncCacheByAccountAndPaths(acct.SessionID, targetPaths); cErr == nil {
			for _, rec := range cached {
				cacheByPath[strings.ToLower(normalizeMuseWorkspacePath(rec.WorkspacePath, ""))] = rec
			}
		}
	}

	transport := s.provider.getChatTransport()
	newManifestRefs := make([]MuseManifestRef, 0, len(resolvedItems))

	for _, item := range resolvedItems {
		newManifestRefs = append(newManifestRefs, item.manifestRef)
		pathKey := strings.ToLower(item.targetPath)
		cached, hasCache := cacheByPath[pathKey]

		cacheHit := hasCache &&
			cached.Status == "synced" &&
			strings.EqualFold(strings.TrimSpace(cached.ContentHash), strings.TrimSpace(item.payload.ContentHash))

		// 若要求校验远端真实存在性（或检测沙箱过期重置），发现缺失则标 stale 并触发一次重传
		if cacheHit && req.VerifyUpstream && transport != nil {
			if _, statErr := transport.StatWorkspaceFile(ctx, acct, item.targetPath); statErr != nil {
				if errors.Is(statErr, os.ErrNotExist) {
					if store != nil {
						_ = store.MarkSyncCacheStale(acct.SessionID, item.targetPath, "upstream_missing")
					}
					cacheHit = false
				}
			}
		}

		if cacheHit {
			result.Skipped = append(result.Skipped, MuseWorkspaceFile{
				Path:         item.targetPath,
				SandboxURI:   ToSandboxWorkspaceURI(item.targetPath),
				Name:         path.Base(item.targetPath),
				Group:        ClassifyMuseWorkspaceGroup(scope.WorkspaceDir, item.targetPath),
				Size:         int64(len(item.payload.Data)),
				Synced:       true,
				VaultAssetID: item.payload.VaultAssetID,
				Source:       "sync_cache",
			})
			continue
		}

		// 4. 并发 singleflight 合并同账号同路径写入（支持 L1 Noise fs.write 与 L3 DOM 上传降级）
		writeRes, wErr := s.writeWithSingleflight(ctx, acct, scope, item)
		if wErr != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("sync %s: %v", item.targetPath, wErr))
			continue
		}
		if writeRes.NeedsDOMUpload {
			tempPath := writeTempMuseFallbackFile(item.payload.Data, item.payload.Ext)
			if store != nil {
				_ = store.UpsertSyncCache(&db.MuseWorkspaceSyncCacheRecord{
					AccountID:     acct.SessionID,
					WorkspacePath: item.targetPath,
					ScopeKey:      scope.ScopeKey,
					VaultAssetID:  item.payload.VaultAssetID,
					SourceRefType: "vault_asset",
					SourceRefID:   item.payload.VaultAssetID,
					ContentHash:   item.payload.ContentHash,
					FileSize:      int64(len(item.payload.Data)),
					MimeType:      item.payload.MimeType,
					SyncMethod:    MuseSyncMethodDOMUploadFallback,
					Status:        "pending",
					LastError:     writeRes.FallbackNote,
				})
			}
			result.FallbackUploads = append(result.FallbackUploads, MuseFallbackUpload{
				WorkspacePath: item.targetPath,
				SandboxURI:    ToSandboxWorkspaceURI(item.targetPath),
				VaultAssetID:  item.payload.VaultAssetID,
				ContentHash:   item.payload.ContentHash,
				MimeType:      item.payload.MimeType,
				Size:          int64(len(item.payload.Data)),
				LocalTempPath: tempPath,
				FallbackNote:  writeRes.FallbackNote,
				Data:          item.payload.Data,
			})
			continue
		}

		result.Synced = append(result.Synced, MuseWorkspaceFile{
			Path:         item.targetPath,
			SandboxURI:   ToSandboxWorkspaceURI(item.targetPath),
			Name:         path.Base(item.targetPath),
			Group:        ClassifyMuseWorkspaceGroup(scope.WorkspaceDir, item.targetPath),
			Size:         writeRes.BytesWritten,
			Synced:       true,
			VaultAssetID: item.payload.VaultAssetID,
			Source:       MuseWorkspaceSourceNoiseFS,
		})
	}

	// 5. 自动维护并按需同步 manifest.md 到目标账号 Workspace
	includeManifest := true
	if req.IncludeManifest != nil {
		includeManifest = *req.IncludeManifest
	}
	if includeManifest && scope.ScopeKey != "" && s.provider.GetLifecycleManager() != nil {
		var mutateFn func(data *MuseManifestData)
		if req.ManifestData != nil || len(newManifestRefs) > 0 {
			mutateFn = func(data *MuseManifestData) {
				if req.ManifestData != nil {
					if t := strings.TrimSpace(req.ManifestData.Title); t != "" {
						data.Title = t
					}
					if ar := strings.TrimSpace(req.ManifestData.AspectRatio); ar != "" {
						data.AspectRatio = ar
					}
					if st := strings.TrimSpace(req.ManifestData.StyleSnapshot); st != "" {
						data.StyleSnapshot = st
					}
					if lk := strings.TrimSpace(req.ManifestData.ContinuityLocks); lk != "" {
						data.ContinuityLocks = lk
					}
					for _, r := range req.ManifestData.Refs {
						UpsertManifestRef(data, r)
					}
					for _, fin := range req.ManifestData.Finals {
						UpsertManifestFinal(data, fin)
					}
				}
				for _, r := range newManifestRefs {
					UpsertManifestRef(data, r)
				}
			}
		}
		if manifest, mWriteRes, mErr := s.provider.GetLifecycleManager().EnsureManifestPersistedAndSynced(ctx, scope, acct, mutateFn); mErr == nil && manifest != nil {
			result.ManifestVersion = manifest.Version
			if mWriteRes != nil && !mWriteRes.NeedsDOMUpload {
				result.Synced = append(result.Synced, MuseWorkspaceFile{
					Path:       scope.ManifestPath,
					SandboxURI: ToSandboxWorkspaceURI(scope.ManifestPath),
					Name:       "manifest.md",
					Group:      "manifest",
					Size:       int64(len(manifest.ContentMD)),
					Synced:     true,
					Source:     MuseWorkspaceSourceNoiseFS,
				})
			}
		}
	}

	result.ResolvedRefs = resolvedRefs
	return result, nil
}

func (s *MuseWorkspaceSyncer) writeWithSingleflight(
	ctx context.Context,
	acct *metaMuseSession,
	scope MuseScope,
	item resolvedSyncItem,
) (*MuseWorkspaceWriteResult, error) {
	return s.WriteBytesWithSingleflight(
		ctx,
		acct,
		item.targetPath,
		item.payload.Data,
		item.payload.MimeType,
		scope.ScopeKey,
		"vault_asset",
		item.payload.VaultAssetID,
		item.payload.ContentHash,
	)
}

// WriteBytesWithSingleflight 通过 singleflight 合并同账号同路径的并发写请求，并在 leader 内二次校验 sync_cache 避免重复写入。
func (s *MuseWorkspaceSyncer) WriteBytesWithSingleflight(
	ctx context.Context,
	acct *metaMuseSession,
	workspacePath string,
	data []byte,
	mimeType string,
	scopeKey string,
	sourceRefType string,
	sourceRefID string,
	expectedHash string,
) (*MuseWorkspaceWriteResult, error) {
	normPath := normalizeMuseWorkspacePath(workspacePath, "")
	if normPath == "" {
		return nil, errors.New("empty workspace path")
	}
	if strings.TrimSpace(expectedHash) == "" {
		sum := sha256.Sum256(data)
		expectedHash = hex.EncodeToString(sum[:])
	}

	key := acct.SessionID + "|" + strings.ToLower(normPath)
	s.sfMu.Lock()
	if s.sfCalls == nil {
		s.sfCalls = make(map[string]*syncFlightCall)
	}
	if existing, ok := s.sfCalls[key]; ok {
		s.sfMu.Unlock()
		existing.wg.Wait()
		return existing.res, existing.err
	}
	call := &syncFlightCall{}
	call.wg.Add(1)
	s.sfCalls[key] = call
	s.sfMu.Unlock()

	defer func() {
		call.wg.Done()
		s.sfMu.Lock()
		delete(s.sfCalls, key)
		s.sfMu.Unlock()
	}()

	if store := s.provider.getMuseStore(); store != nil {
		if cached, cErr := store.ListSyncCacheByAccountAndPaths(acct.SessionID, []string{normPath}); cErr == nil && len(cached) > 0 {
			if cached[0].Status == "synced" && strings.EqualFold(cached[0].ContentHash, expectedHash) {
				res := &MuseWorkspaceWriteResult{
					WorkspacePath: normPath,
					SandboxURI:    ToSandboxWorkspaceURI(normPath),
					SyncMethod:    cached[0].SyncMethod,
					ContentHash:   expectedHash,
					BytesWritten:  int64(len(data)),
				}
				call.res = res
				return res, nil
			}
		}
	}

	res, err := s.provider.WriteWorkspaceFileWithFallback(
		ctx,
		acct,
		normPath,
		data,
		mimeType,
		scopeKey,
		sourceRefType,
		sourceRefID,
	)
	call.res = res
	call.err = err
	return res, err
}

// MarkFallbackUploadsSynced 在 L3 DOM 文件上传成功后将缓存条目标记为已同步（dom_upload_fallback）。
func (s *MuseWorkspaceSyncer) MarkFallbackUploadsSynced(accountID, scopeKey string, uploads []MuseFallbackUpload) {
	if s == nil || s.provider == nil || len(uploads) == 0 {
		return
	}
	store := s.provider.getMuseStore()
	if store == nil {
		return
	}
	now := time.Now().UTC()
	for _, u := range uploads {
		if strings.TrimSpace(u.WorkspacePath) == "" {
			continue
		}
		_ = store.UpsertSyncCache(&db.MuseWorkspaceSyncCacheRecord{
			AccountID:     accountID,
			WorkspacePath: normalizeMuseWorkspacePath(u.WorkspacePath, ""),
			ScopeKey:      scopeKey,
			VaultAssetID:  u.VaultAssetID,
			SourceRefType: "vault_asset",
			SourceRefID:   u.VaultAssetID,
			ContentHash:   u.ContentHash,
			FileSize:      u.Size,
			MimeType:      u.MimeType,
			SyncMethod:    MuseSyncMethodDOMUploadFallback,
			Status:        "synced",
			SyncedAt:      &now,
		})
	}
}

// CleanupMuseFallbackUploads 清理 L3 DOM 上传兜底生成的临时文件。
func CleanupMuseFallbackUploads(uploads []MuseFallbackUpload) {
	for _, u := range uploads {
		if strings.TrimSpace(u.LocalTempPath) != "" {
			_ = os.Remove(u.LocalTempPath)
		}
	}
}

func (s *MuseWorkspaceSyncer) resolveAssetPayload(ctx context.Context, in MuseVaultAssetInput) (*MuseVaultAssetPayload, error) {
	vid := strings.TrimSpace(in.VaultAssetID)
	if vid != "" {
		s.provider.videoResolverMu.RLock()
		reader := s.provider.vaultAssetReader
		engine := s.provider.storageEngine
		s.provider.videoResolverMu.RUnlock()

		if reader != nil {
			if payload, err := reader(ctx, vid); err == nil && payload != nil && len(payload.Data) > 0 {
				finalizeMuseAssetPayload(payload)
				return payload, nil
			}
		}

		if gormDB := db.GetDB(); gormDB != nil {
			var asset db.UserAsset
			if err := gormDB.First(&asset, "id = ?", vid).Error; err == nil {
				data, mt, err := readUserAssetBinary(ctx, &asset, engine)
				if err != nil {
					return nil, err
				}
				payload := &MuseVaultAssetPayload{
					VaultAssetID: asset.ID,
					Kind:         asset.Type,
					Name:         asset.Title,
					Note:         firstNonEmptyStr(asset.Description, asset.Content),
					ContentHash:  asset.ContentHash,
					MimeType:     firstNonEmptyStr(mt, asset.MimeType),
					Data:         data,
					SourceURL:    firstNonEmptyStr(asset.URL, asset.CoverURL),
				}
				finalizeMuseAssetPayload(payload)
				return payload, nil
			}
		}
	}

	rawURL := strings.TrimSpace(in.URL)
	if rawURL != "" {
		s.provider.videoResolverMu.RLock()
		engine := s.provider.storageEngine
		s.provider.videoResolverMu.RUnlock()
		data, mt, err := readBinaryFromMediaRef(ctx, rawURL, engine)
		if err != nil {
			return nil, err
		}
		payload := &MuseVaultAssetPayload{
			VaultAssetID: vid,
			Kind:         firstNonEmptyStr(in.Kind, "ref"),
			Name:         firstNonEmptyStr(in.Name, "ref"),
			Note:         in.Note,
			MimeType:     mt,
			Data:         data,
			SourceURL:    rawURL,
		}
		finalizeMuseAssetPayload(payload)
		return payload, nil
	}

	if vid != "" {
		return nil, fmt.Errorf("vault asset %s not found", vid)
	}
	return nil, errors.New("empty vault asset input")
}

func finalizeMuseAssetPayload(p *MuseVaultAssetPayload) {
	if p == nil {
		return
	}
	if p.MimeType == "" && len(p.Data) > 0 {
		p.MimeType = http.DetectContentType(p.Data)
	}
	sum := sha256.Sum256(p.Data)
	if strings.TrimSpace(p.ContentHash) == "" {
		p.ContentHash = hex.EncodeToString(sum[:])
	}
	p.Ext = inferMuseFileExt(p.MimeType, p.SourceURL, p.Kind)
}

func readUserAssetBinary(ctx context.Context, asset *db.UserAsset, engine storage.StorageEngine) ([]byte, string, error) {
	if asset == nil {
		return nil, "", errors.New("nil user asset")
	}
	if len(asset.BlobData) > 0 {
		mt := firstNonEmptyStr(asset.MimeType, http.DetectContentType(asset.BlobData))
		return asset.BlobData, mt, nil
	}
	if fp := strings.TrimSpace(asset.FilePath); fp != "" {
		if lpr, ok := engine.(storage.LocalPathResolver); ok && lpr != nil {
			if localPath, exists := lpr.LocalFilePath(fp); exists {
				if data, err := os.ReadFile(localPath); err == nil && len(data) > 0 {
					return data, firstNonEmptyStr(asset.MimeType, detectMimeFromPathAndData(localPath, data)), nil
				}
			}
		}
		if mse, ok := engine.(storage.MediaStorageEngine); ok && mse != nil {
			if data, err := mse.Read(ctx, fp); err == nil && len(data) > 0 {
				return data, firstNonEmptyStr(asset.MimeType, detectMimeFromPathAndData(fp, data)), nil
			}
		}
		cand := config.ActiveRuntimePaths().ResolvePath(filepath.Join("data", "storage", filepath.FromSlash(strings.TrimLeft(fp, "/"))))
		if data, err := os.ReadFile(cand); err == nil && len(data) > 0 {
			return data, firstNonEmptyStr(asset.MimeType, detectMimeFromPathAndData(cand, data)), nil
		}
	}
	for _, candURL := range []string{asset.URL, asset.CoverURL} {
		if strings.TrimSpace(candURL) != "" {
			if data, mt, err := readBinaryFromMediaRef(ctx, candURL, engine); err == nil && len(data) > 0 {
				return data, firstNonEmptyStr(mt, asset.MimeType), nil
			}
		}
	}
	if strings.TrimSpace(asset.Content) != "" {
		return []byte(asset.Content), firstNonEmptyStr(asset.MimeType, "text/plain; charset=utf-8"), nil
	}
	return nil, "", fmt.Errorf("vault asset %s has no readable binary or content", asset.ID)
}

func readBinaryFromMediaRef(ctx context.Context, rawURL string, engine storage.StorageEngine) ([]byte, string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil, "", errors.New("empty media url")
	}
	if strings.HasPrefix(trimmed, "/storage/") {
		pathPart := trimmed
		if q := strings.IndexAny(pathPart, "?#"); q >= 0 {
			pathPart = pathPart[:q]
		}
		rel := strings.TrimPrefix(pathPart, "/storage/")
		rel = strings.ReplaceAll(strings.TrimLeft(rel, "/"), "\\", "/")
		if rel == "" || strings.Contains(rel, "..") {
			return nil, "", errors.New("invalid local storage path")
		}
		if lpr, ok := engine.(storage.LocalPathResolver); ok && lpr != nil {
			if localPath, exists := lpr.LocalFilePath(rel); exists {
				if data, err := os.ReadFile(localPath); err == nil && len(data) > 0 {
					return data, detectMimeFromPathAndData(localPath, data), nil
				}
			}
		}
		if mse, ok := engine.(storage.MediaStorageEngine); ok && mse != nil {
			if data, err := mse.Read(ctx, rel); err == nil && len(data) > 0 {
				return data, detectMimeFromPathAndData(rel, data), nil
			}
		}
		cand := config.ActiveRuntimePaths().ResolvePath(filepath.Join("data", "storage", filepath.FromSlash(rel)))
		if data, err := os.ReadFile(cand); err == nil && len(data) > 0 {
			return data, detectMimeFromPathAndData(cand, data), nil
		}
		return nil, "", fmt.Errorf("storage asset not found: %s", rel)
	}
	if strings.HasPrefix(trimmed, "/v1/videos/files/") {
		pathPart := trimmed
		if q := strings.IndexAny(pathPart, "?#"); q >= 0 {
			pathPart = pathPart[:q]
		}
		cleanID := strings.TrimSuffix(strings.TrimPrefix(pathPart, "/v1/videos/files/"), ".mp4")
		if cleanID == "" || strings.Contains(cleanID, "..") || strings.ContainsAny(cleanID, "/\\") {
			return nil, "", errors.New("invalid local video path")
		}
		if lpr, ok := engine.(storage.LocalPathResolver); ok && lpr != nil {
			if localPath, exists := lpr.LocalFilePath("videos/" + cleanID + ".mp4"); exists {
				if data, err := os.ReadFile(localPath); err == nil && len(data) > 0 {
					return data, "video/mp4", nil
				}
			}
		}
		if mse, ok := engine.(storage.MediaStorageEngine); ok && mse != nil {
			if data, err := mse.Read(ctx, "videos/"+cleanID+".mp4"); err == nil && len(data) > 0 {
				return data, "video/mp4", nil
			}
		}
		for _, cand := range []string{
			config.ActiveRuntimePaths().ResolvePath(filepath.Join("data", "storage", "videos", cleanID+".mp4")),
			config.ActiveRuntimePaths().ResolvePath(filepath.Join("data", "videos", cleanID+".mp4")),
		} {
			if data, err := os.ReadFile(cand); err == nil && len(data) > 0 {
				return data, "video/mp4", nil
			}
		}
		return nil, "", fmt.Errorf("local video not found: %s", cleanID)
	}
	if strings.HasPrefix(trimmed, "data:") {
		comma := strings.Index(trimmed, ",")
		if comma <= 0 {
			return nil, "", errors.New("invalid data url")
		}
		meta := trimmed[5:comma]
		mt := strings.Split(meta, ";")[0]
		decoded, err := base64.StdEncoding.DecodeString(trimmed[comma+1:])
		if err != nil {
			return nil, "", err
		}
		if mt == "" {
			mt = http.DetectContentType(decoded)
		}
		return decoded, mt, nil
	}
	if strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://") {
		dlCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(dlCtx, http.MethodGet, trimmed, nil)
		if err != nil {
			return nil, "", err
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, "", err
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, "", fmt.Errorf("download media HTTP %d", resp.StatusCode)
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxMuseSyncAssetBytes))
		if err != nil {
			return nil, "", err
		}
		mt := strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0])
		if mt == "" {
			mt = detectMimeFromPathAndData(trimmed, data)
		}
		return data, mt, nil
	}
	return nil, "", fmt.Errorf("unsupported media ref scheme: %s", trimmed)
}

func detectMimeFromPathAndData(filePath string, data []byte) string {
	if ext := filepath.Ext(strings.Split(filePath, "?")[0]); ext != "" {
		if mt := mime.TypeByExtension(ext); mt != "" {
			return mt
		}
	}
	if len(data) > 0 {
		return http.DetectContentType(data)
	}
	return "application/octet-stream"
}

func inferMuseFileExt(mimeType, sourceURL, kind string) string {
	mt := strings.ToLower(strings.TrimSpace(mimeType))
	switch {
	case strings.Contains(mt, "image/png"):
		return ".png"
	case strings.Contains(mt, "image/jpeg"), strings.Contains(mt, "image/jpg"):
		return ".jpg"
	case strings.Contains(mt, "image/webp"):
		return ".webp"
	case strings.Contains(mt, "image/gif"):
		return ".gif"
	case strings.Contains(mt, "video/mp4"):
		return ".mp4"
	case strings.Contains(mt, "video/webm"):
		return ".webm"
	case strings.Contains(mt, "audio/mpeg"), strings.Contains(mt, "audio/mp3"):
		return ".mp3"
	case strings.Contains(mt, "audio/wav"), strings.Contains(mt, "audio/x-wav"):
		return ".wav"
	case strings.Contains(mt, "audio/ogg"):
		return ".ogg"
	case strings.Contains(mt, "text/markdown"):
		return ".md"
	case strings.Contains(mt, "text/plain"):
		return ".txt"
	}
	if clean := strings.Split(strings.TrimSpace(sourceURL), "?")[0]; clean != "" {
		if ext := strings.ToLower(path.Ext(clean)); ext != "" && len(ext) <= 8 {
			return ext
		}
	}
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "character", "char", "scene", "prop", "image":
		return ".png"
	case "audio":
		return ".mp3"
	case "video":
		return ".mp4"
	case "prompt", "text":
		return ".txt"
	default:
		return ".bin"
	}
}

func normalizeManifestRefKind(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "character", "char":
		return "char"
	case "scene":
		return "scene"
	case "prop":
		return "prop"
	case "audio", "tts":
		return "audio"
	default:
		return "ref"
	}
}

func writeTempMuseFallbackFile(data []byte, ext string) string {
	if len(data) == 0 {
		return ""
	}
	if ext == "" {
		ext = ".bin"
	}
	f, err := os.CreateTemp("", "muse-sync-*"+ext)
	if err != nil {
		return ""
	}
	p := f.Name()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(p)
		return ""
	}
	_ = f.Close()
	return p
}
