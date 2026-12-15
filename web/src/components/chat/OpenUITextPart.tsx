import React, { useCallback, useLayoutEffect, useMemo, useRef } from "react";
import { replyChunks, type ReplyChunks } from "../../lib/chat/replyChunks";
import { useAui, type TextMessagePartProps } from "@assistant-ui/react";
import { MarkdownContent, splitHybridSegments } from "../MarkdownContent";
import { BranchCardStateContext, useDeriveBranchCardState } from "./useBranchCardState";

const OpenUICard = React.lazy(() => import("./OpenUICard"));

class StreamSyntaxBoundary extends React.Component<
  { rawText: string; children: React.ReactNode },
  { hasError: boolean }
> {
  state = { hasError: false };

  static getDerivedStateFromError() {
    return { hasError: true };
  }

  componentDidUpdate(prevProps: { rawText: string }) {
    if (prevProps.rawText !== this.props.rawText && this.state.hasError) {
      this.setState({ hasError: false });
    }
  }

  render() {
    if (this.state.hasError) {
      return <MarkdownContent content={this.props.rawText} />;
    }
    return this.props.children;
  }
}

export interface OpenUITextPartProps extends TextMessagePartProps {
  themeMode: "light" | "dark";
  showSource?: boolean;
}

export const OpenUITextPart = React.memo(function OpenUITextPart({
  text,
  themeMode,
  showSource = false,
}: OpenUITextPartProps): React.ReactElement {
  const aui = useAui();
  const branchState = useDeriveBranchCardState();
  const committed = useRef<ReplyChunks | undefined>(undefined);
  const chunks = useMemo(() => replyChunks(text, committed.current), [text]);
  useLayoutEffect(() => {
    committed.current = chunks;
  }, [chunks]);

  const handleOpenUIAction = useCallback(
    (evt: unknown) => {
      const actionMsg = (evt as { humanFriendlyMessage?: string })?.humanFriendlyMessage;
      if (actionMsg && !branchState.isActionLocked) {
        aui.thread().append({
          role: "user",
          content: [{ type: "text", text: actionMsg }],
        });
      }
    },
    [aui, branchState.isActionLocked],
  );

  return (
    <BranchCardStateContext.Provider value={branchState}>
      {chunks.blocks.map((block, index) => (
        <ReplyBlock
          key={index}
          text={block}
          themeMode={themeMode}
          showSource={showSource}
          running={branchState.isRunning}
          onAction={handleOpenUIAction}
        />
      ))}
    </BranchCardStateContext.Provider>
  );
});

const Markdown = React.memo(MarkdownContent);

const ReplyBlock = React.memo(function ReplyBlock({
  text,
  themeMode,
  showSource,
  running,
  onAction,
}: {
  text: string;
  themeMode: "light" | "dark";
  showSource: boolean;
  running: boolean;
  onAction: (event: unknown) => void;
}) {
  const segments = useMemo(() => splitHybridSegments(text), [text]);
  if (!segments.some((s) => s.type === "openui")) {
    return (
      <div className="leading-relaxed">
        <Markdown content={text} />
      </div>
    );
  }

  return (
    <div className="space-y-3 w-full">
      {segments.map((seg, idx) => {
        if (seg.type === "markdown") {
          return (
            <div key={`md-${idx}`} className="leading-relaxed">
              <Markdown content={seg.text} />
            </div>
          );
        }

        return (
          <div key={`oui-${idx}`} data-chat-persist={/\b(?:Query|Mutation)\s*\(/.test(seg.code) || undefined}>
            {showSource && (
              <pre className="w-full p-code-box font-mono-num text-xs p-3 rounded-xl overflow-x-auto border z-border">
                <code>{seg.code}</code>
              </pre>
            )}
            <div hidden={showSource}>
              <StreamSyntaxBoundary rawText={`\`\`\`openui\n${seg.code}\n\`\`\``}>
                <React.Suspense fallback={<span role="status">正在加载交互卡片…</span>}>
                  <OpenUICard themeMode={themeMode} code={seg.code} running={running} onAction={onAction} />
                </React.Suspense>
              </StreamSyntaxBoundary>
            </div>
          </div>
        );
      })}
    </div>
  );
});
