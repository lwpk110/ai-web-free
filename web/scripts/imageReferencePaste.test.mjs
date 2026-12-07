import test from "node:test";
import assert from "node:assert/strict";

import {
  extractClipboardImageFiles,
  isModalContextActive,
  MAX_IMAGE_REFERENCE_FILES,
  mergeReferenceFiles,
  normalizePastedImageFile,
  resolvePasteReferenceOutcome,
  supportsImageReferenceEdits,
} from "../src/lib/imageReferencePaste.ts";

function makeImageFile(name, type = "image/png", content = "img") {
  return new File([content], name, { type });
}

test("extractClipboardImageFiles ignores plain text and URL pastes", () => {
  const textOnly = {
    items: [
      {
        kind: "string",
        type: "text/plain",
        getAsFile: () => null,
      },
    ],
    files: [],
  };
  assert.deepEqual(extractClipboardImageFiles(textOnly), []);

  const urlPaste = {
    items: [
      {
        kind: "string",
        type: "text/uri-list",
        getAsFile: () => null,
      },
    ],
    files: [new File(["https://example.com/a.png"], "url.txt", { type: "text/plain" })],
  };
  assert.deepEqual(extractClipboardImageFiles(urlPaste), []);
});

test("extractClipboardImageFiles extracts images from items and files fallback and normalizes unnamed blobs", () => {
  const unnamedBlob = new File(["png-bytes"], "", { type: "image/webp" });
  const fromItems = extractClipboardImageFiles(
    {
      items: [
        {
          kind: "file",
          type: "image/webp",
          getAsFile: () => unnamedBlob,
        },
        {
          kind: "string",
          type: "text/plain",
          getAsFile: () => null,
        },
      ],
      files: [unnamedBlob],
    },
    1700000000000
  );

  assert.equal(fromItems.length, 1);
  assert.equal(fromItems[0].name, "pasted-reference-1700000000000-1.webp");
  assert.equal(fromItems[0].type, "image/webp");

  const blobNamed = normalizePastedImageFile(
    new File(["jpeg-bytes"], "blob", { type: "image/jpeg" }),
    1,
    1700000000000
  );
  assert.equal(blobNamed.name, "pasted-reference-1700000000000-2.jpg");
  assert.equal(blobNamed.type, "image/jpeg");

  const fromFilesFallback = extractClipboardImageFiles({
    items: [],
    files: [makeImageFile("shot.png", "image/png")],
  });
  assert.equal(fromFilesFallback.length, 1);
  assert.equal(fromFilesFallback[0].name, "shot.png");
});

test("isModalContextActive detects open modals and dialog targets", () => {
  assert.equal(
    isModalContextActive({
      cloudKeyModalOpen: false,
      vaultPickerOpen: false,
      hasLightboxItem: false,
      target: null,
      hasDialogInDom: false,
    }),
    false
  );

  assert.equal(
    isModalContextActive({
      cloudKeyModalOpen: true,
      vaultPickerOpen: false,
      hasLightboxItem: false,
      target: null,
    }),
    true
  );

  assert.equal(
    isModalContextActive({
      cloudKeyModalOpen: false,
      vaultPickerOpen: true,
      hasLightboxItem: false,
      target: null,
    }),
    true
  );

  assert.equal(
    isModalContextActive({
      cloudKeyModalOpen: false,
      vaultPickerOpen: false,
      hasLightboxItem: true,
      target: null,
    }),
    true
  );

  assert.equal(
    isModalContextActive({
      cloudKeyModalOpen: false,
      vaultPickerOpen: false,
      hasLightboxItem: false,
      target: null,
      hasDialogInDom: true,
    }),
    true
  );

  const targetInsideDialog = {
    closest: (selector) =>
      selector.includes('[role="dialog"]') ? { role: "dialog" } : null,
  };
  assert.equal(
    isModalContextActive({
      cloudKeyModalOpen: false,
      vaultPickerOpen: false,
      hasLightboxItem: false,
      target: targetInsideDialog,
    }),
    true
  );
});

test("resolvePasteReferenceOutcome switches to edits on supported channels and warns on unsupported channels", () => {
  assert.equal(supportsImageReferenceEdits("chatgpt"), true);
  assert.equal(supportsImageReferenceEdits("gemini"), true);
  assert.equal(supportsImageReferenceEdits("siliconflow"), false);

  const img1 = makeImageFile("a.png");

  const supportedFromGen = resolvePasteReferenceOutcome({
    currentFiles: [],
    pastedImages: [img1],
    imageProviderId: "chatgpt",
    mode: "generations",
  });
  assert.equal(supportedFromGen.handled, true);
  assert.equal(supportedFromGen.nextMode, "edits");
  assert.equal(supportedFromGen.nextFiles.length, 1);
  assert.equal(supportedFromGen.notice.type, "success");
  assert.match(supportedFromGen.notice.text, /参考图编辑/);

  const unsupported = resolvePasteReferenceOutcome({
    currentFiles: [],
    pastedImages: [img1],
    imageProviderId: "siliconflow",
    mode: "generations",
  });
  assert.equal(unsupported.handled, true);
  assert.equal(unsupported.nextMode, "generations");
  assert.equal(unsupported.nextFiles.length, 0);
  assert.equal(unsupported.notice.type, "info");
  assert.match(unsupported.notice.text, /暂不支持参考图编辑/);
});

test("resolvePasteReferenceOutcome and mergeReferenceFiles enforce 4-image cap with transparent notices", () => {
  const existing3 = [
    makeImageFile("1.png"),
    makeImageFile("2.png"),
    makeImageFile("3.png"),
  ];
  const incoming2 = [makeImageFile("4.png"), makeImageFile("5.png")];

  const merged = mergeReferenceFiles(existing3, incoming2);
  assert.equal(merged.nextFiles.length, MAX_IMAGE_REFERENCE_FILES);
  assert.equal(merged.addedCount, 1);
  assert.equal(merged.droppedCount, 1);
  assert.equal(merged.reachedLimitBeforeAdd, false);

  const partialPaste = resolvePasteReferenceOutcome({
    currentFiles: existing3,
    pastedImages: incoming2,
    imageProviderId: "gemini",
    mode: "edits",
  });
  assert.equal(partialPaste.handled, true);
  assert.equal(partialPaste.nextFiles.length, 4);
  assert.equal(partialPaste.notice.type, "info");
  assert.match(partialPaste.notice.text, /1 张/);
  assert.match(partialPaste.notice.text, /4 张上限/);

  const full4 = [
    makeImageFile("1.png"),
    makeImageFile("2.png"),
    makeImageFile("3.png"),
    makeImageFile("4.png"),
  ];
  const blockedPaste = resolvePasteReferenceOutcome({
    currentFiles: full4,
    pastedImages: [makeImageFile("5.png")],
    imageProviderId: "chatgpt",
    mode: "edits",
  });
  assert.equal(blockedPaste.handled, true);
  assert.equal(blockedPaste.nextFiles.length, 4);
  assert.equal(blockedPaste.notice.type, "info");
  assert.match(blockedPaste.notice.text, /已达上限（最多 4 张）/);
});
