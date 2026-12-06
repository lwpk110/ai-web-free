export const MAX_IMAGE_REFERENCE_FILES = 4;

export type ImageStudioMode = "generations" | "edits";

export interface ImageStudioNotice {
  type: "info" | "success";
  text: string;
}

export interface ClipboardItemLike {
  kind: string;
  type: string;
  getAsFile: () => File | null;
}

export interface ClipboardDataLike {
  items?: ArrayLike<ClipboardItemLike> | null;
  files?: ArrayLike<File> | null;
}

export interface ReferenceMergeResult {
  nextFiles: File[];
  validCount: number;
  addedCount: number;
  droppedCount: number;
  reachedLimitBeforeAdd: boolean;
}

export type PasteReferenceOutcome =
  | { handled: false }
  | {
      handled: true;
      nextFiles: File[];
      nextMode: ImageStudioMode;
      notice: ImageStudioNotice;
    };

export function supportsImageReferenceEdits(providerId: string): boolean {
  return providerId === "chatgpt" || providerId === "gemini";
}

function mimeTypeToImageExt(mimeType: string): string {
  const lower = mimeType.toLowerCase();
  if (lower.includes("jpeg") || lower.includes("jpg")) return "jpg";
  if (lower.includes("webp")) return "webp";
  if (lower.includes("gif")) return "gif";
  if (lower.includes("bmp")) return "bmp";
  return "png";
}

/**
 * Ensures clipboard image blobs (often unnamed or lacking extensions) have a
 * valid File name and image/* MIME type for preview URLs and multipart uploads.
 */
export function normalizePastedImageFile(
  file: File,
  index = 0,
  now = Date.now()
): File {
  const mimeType =
    file.type && file.type.startsWith("image/") ? file.type : "image/png";
  const ext = mimeTypeToImageExt(mimeType);
  const rawName = (file.name || "").trim();
  const hasExt = /\.[a-z0-9]{2,5}$/i.test(rawName);
  const safeName =
    rawName && rawName.toLowerCase() !== "blob"
      ? hasExt
        ? rawName
        : `${rawName}.${ext}`
      : `pasted-reference-${now}-${index + 1}.${ext}`;

  if (safeName === file.name && file.type === mimeType) {
    return file;
  }

  return new File([file], safeName, {
    type: mimeType,
    lastModified: file.lastModified || now,
  });
}

/**
 * Extracts image files from clipboardData without touching non-image text/URL pastes.
 */
export function extractClipboardImageFiles(
  clipboardData: ClipboardDataLike | null | undefined,
  now = Date.now()
): File[] {
  if (!clipboardData) return [];

  const rawFiles: File[] = [];
  const items = clipboardData.items;
  if (items && items.length > 0) {
    for (let i = 0; i < items.length; i++) {
      const item = items[i];
      if (item && item.kind === "file" && item.type.startsWith("image/")) {
        const file = item.getAsFile();
        if (file) rawFiles.push(file);
      }
    }
  }

  if (rawFiles.length === 0 && clipboardData.files && clipboardData.files.length > 0) {
    for (let i = 0; i < clipboardData.files.length; i++) {
      const file = clipboardData.files[i];
      if (file && file.type.startsWith("image/")) {
        rawFiles.push(file);
      }
    }
  }

  return rawFiles.map((file, index) => normalizePastedImageFile(file, index, now));
}

export function isModalContextActive(opts: {
  cloudKeyModalOpen: boolean;
  vaultPickerOpen: boolean;
  hasLightboxItem: boolean;
  target: EventTarget | null;
  hasDialogInDom?: boolean;
}): boolean {
  if (
    opts.cloudKeyModalOpen ||
    opts.vaultPickerOpen ||
    opts.hasLightboxItem ||
    opts.hasDialogInDom
  ) {
    return true;
  }

  const target = opts.target as {
    closest?: (selector: string) => unknown;
  } | null;
  if (target && typeof target.closest === "function") {
    return Boolean(target.closest('[role="dialog"], [aria-modal="true"]'));
  }

  return false;
}

export function mergeReferenceFiles(
  currentFiles: File[],
  incomingFiles: FileList | File[],
  maxCount = MAX_IMAGE_REFERENCE_FILES
): ReferenceMergeResult {
  const valid = Array.from(incomingFiles).filter((file) =>
    file.type.startsWith("image/")
  );
  const remainingSlots = Math.max(0, maxCount - currentFiles.length);
  const accepted = valid.slice(0, remainingSlots);
  const droppedCount = valid.length - accepted.length;

  return {
    nextFiles: accepted.length > 0 ? [...currentFiles, ...accepted] : currentFiles,
    validCount: valid.length,
    addedCount: accepted.length,
    droppedCount,
    reachedLimitBeforeAdd: remainingSlots === 0,
  };
}

export function resolveReferenceUploadNotice(
  result: ReferenceMergeResult,
  source: "upload" | "paste",
  switchedToEdits = false
): ImageStudioNotice | null {
  if (result.validCount === 0) return null;

  const maxCount = MAX_IMAGE_REFERENCE_FILES;
  const switchPrefix = switchedToEdits ? "已切换至「参考图编辑」" : "";

  if (result.reachedLimitBeforeAdd || result.addedCount === 0) {
    const actionLabel = source === "paste" ? "粘贴" : "添加";
    const limitText = `参考图已达上限（最多 ${maxCount} 张），请先移除部分图片后再${actionLabel}`;
    return {
      type: "info",
      text: switchPrefix ? `${switchPrefix}；${limitText}` : limitText,
    };
  }

  if (result.droppedCount > 0) {
    const importText =
      source === "paste"
        ? `粘贴导入 ${result.addedCount} 张参考图`
        : `导入 ${result.addedCount} 张参考图`;
    const prefix = switchPrefix
      ? `${switchPrefix}并${importText}`
      : `已${importText}`;
    return {
      type: "info",
      text: `${prefix}；已达 ${maxCount} 张上限，其余 ${result.droppedCount} 张未导入`,
    };
  }

  const importText =
    source === "paste"
      ? `粘贴导入 ${result.addedCount} 张参考图`
      : `导入 ${result.addedCount} 张参考图`;
  return {
    type: "success",
    text: switchPrefix ? `${switchPrefix}并${importText}` : `已${importText}`,
  };
}

export function resolvePasteReferenceOutcome(params: {
  currentFiles: File[];
  pastedImages: File[];
  imageProviderId: string;
  mode: ImageStudioMode;
  maxCount?: number;
}): PasteReferenceOutcome {
  if (params.pastedImages.length === 0) {
    return { handled: false };
  }

  if (!supportsImageReferenceEdits(params.imageProviderId)) {
    return {
      handled: true,
      nextFiles: params.currentFiles,
      nextMode: params.mode,
      notice: {
        type: "info",
        text: "当前生图渠道暂不支持参考图编辑，可切换至 ChatGPT 或 Gemini 渠道后再粘贴参考图。",
      },
    };
  }

  const mergeResult = mergeReferenceFiles(
    params.currentFiles,
    params.pastedImages,
    params.maxCount ?? MAX_IMAGE_REFERENCE_FILES
  );
  const switchedToEdits = params.mode !== "edits";
  const notice = resolveReferenceUploadNotice(
    mergeResult,
    "paste",
    switchedToEdits
  ) || {
    type: "info",
    text: `参考图已达上限（最多 ${params.maxCount ?? MAX_IMAGE_REFERENCE_FILES} 张），请先移除部分图片后再粘贴`,
  };

  return {
    handled: true,
    nextFiles: mergeResult.nextFiles,
    nextMode: "edits",
    notice,
  };
}
